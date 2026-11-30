package com.enjoys.smsrelay

import android.Manifest
import android.annotation.SuppressLint
import android.app.Activity
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.PowerManager
import android.telephony.SmsManager
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import org.json.JSONException
import org.json.JSONObject
import java.util.concurrent.TimeUnit

/**
 * Keeps one WebSocket open to the Go API and sends each "send" job as an SMS
 * from the default SIM, replying with the radio result.
 */
class RelayService : Service() {

    companion object {
        private const val ACTION_STOP = "com.enjoys.smsrelay.STOP"
        private const val ACTION_SENT = "com.enjoys.smsrelay.SENT"
        private const val CHANNEL = "relay"
        private const val NOTIFICATION_ID = 1
        private const val MAX_BACKOFF_MS = 60_000L

        @Volatile
        var status: String = "Stopped"
            private set

        @Volatile
        var onStatus: (() -> Unit)? = null

        fun start(ctx: Context) {
            ctx.startForegroundService(Intent(ctx, RelayService::class.java))
        }

        fun stop(ctx: Context) {
            ctx.startService(Intent(ctx, RelayService::class.java).setAction(ACTION_STOP))
        }
    }

    private val main = Handler(Looper.getMainLooper())
    private val client = OkHttpClient.Builder()
        .pingInterval(30, TimeUnit.SECONDS)
        .readTimeout(0, TimeUnit.MILLISECONDS)
        .build()

    private var socket: WebSocket? = null
    private var backoffMs = 1_000L
    private var stopped = false
    private var wakeLock: PowerManager.WakeLock? = null
    private var requestCode = 0

    // job id -> sent callbacks still outstanding (multipart SMS reports per part)
    private val pendingParts = HashMap<String, Int>()
    private val failures = HashMap<String, Int>()

    private val sentReceiver = object : BroadcastReceiver() {
        override fun onReceive(c: Context, intent: Intent) {
            val id = intent.getStringExtra("id") ?: return
            val left = pendingParts[id] ?: return
            if (resultCode != Activity.RESULT_OK) failures[id] = resultCode
            if (left > 1) {
                pendingParts[id] = left - 1
                return
            }
            pendingParts.remove(id)
            val err = failures.remove(id)
            if (err == null) {
                Prefs(this@RelayService).countSent()
                reply(id, true, "")
                setStatus("Connected")
            } else {
                reply(id, false, "radio error $err")
            }
        }
    }

    override fun onBind(intent: Intent?): IBinder? = null

    // Pre-33 Android has no exported flag for runtime receivers.
    @SuppressLint("UnspecifiedRegisterReceiverFlag")
    override fun onCreate() {
        super.onCreate()
        val nm = getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(
            NotificationChannel(CHANNEL, "SMS relay", NotificationManager.IMPORTANCE_LOW)
        )
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            startForeground(NOTIFICATION_ID, notification("Starting…"),
                ServiceInfo.FOREGROUND_SERVICE_TYPE_REMOTE_MESSAGING)
        } else {
            startForeground(NOTIFICATION_ID, notification("Starting…"))
        }

        val filter = IntentFilter(ACTION_SENT)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            registerReceiver(sentReceiver, filter, RECEIVER_NOT_EXPORTED)
        } else {
            registerReceiver(sentReceiver, filter)
        }

        // The relay phone is meant to sit on a charger; keep the CPU up so jobs
        // aren't delayed by Doze.
        wakeLock = getSystemService(PowerManager::class.java)
            .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "smsrelay:ws")
            .apply { acquire() }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_STOP) {
            Prefs(this).enabled = false
            stopSelf()
            return START_NOT_STICKY
        }
        if (socket == null) connect()
        return START_STICKY
    }

    override fun onDestroy() {
        stopped = true
        main.removeCallbacksAndMessages(null)
        socket?.close(1000, "stopped")
        socket = null
        unregisterReceiver(sentReceiver)
        wakeLock?.release()
        setStatus("Stopped")
        super.onDestroy()
    }

    private fun connect() {
        val p = Prefs(this)
        val request = try {
            Request.Builder().url(p.url).header("Authorization", "Bearer ${p.token}").build()
        } catch (e: IllegalArgumentException) {
            setStatus("Invalid server URL")
            stopSelf()
            return
        }
        setStatus("Connecting…")
        socket = client.newWebSocket(request, Listener())
    }

    private fun scheduleReconnect(reason: String) {
        if (stopped) return
        setStatus("$reason — retrying in ${backoffMs / 1000}s")
        main.postDelayed({ if (!stopped && socket == null) connect() }, backoffMs)
        backoffMs = (backoffMs * 2).coerceAtMost(MAX_BACKOFF_MS)
    }

    private inner class Listener : WebSocketListener() {
        override fun onOpen(webSocket: WebSocket, response: Response) {
            main.post {
                backoffMs = 1_000L
                setStatus("Connected")
            }
        }

        override fun onMessage(webSocket: WebSocket, text: String) {
            main.post { if (webSocket === socket) handle(text) }
        }

        override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
            webSocket.close(1000, null)
        }

        override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
            main.post { dropped(webSocket, if (reason.isBlank()) "Disconnected" else reason) }
        }

        override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
            val why = when (response?.code) {
                401 -> "Token rejected"
                503 -> "Relay disabled on server"
                null -> t.message ?: "Connection failed"
                else -> "HTTP ${response.code}"
            }
            main.post { dropped(webSocket, why) }
        }
    }

    private fun dropped(ws: WebSocket, reason: String) {
        if (ws !== socket) return
        socket = null
        scheduleReconnect(reason)
    }

    private fun handle(text: String) {
        val msg = try {
            JSONObject(text)
        } catch (e: JSONException) {
            return
        }
        if (msg.optString("type") != "send") return
        val id = msg.optString("id")
        val to = msg.optString("to")
        val body = msg.optString("body")
        if (id.isEmpty() || to.isEmpty() || body.isEmpty()) return

        if (checkSelfPermission(Manifest.permission.SEND_SMS) != PackageManager.PERMISSION_GRANTED) {
            reply(id, false, "SEND_SMS permission not granted")
            return
        }
        try {
            val sms = smsManager()
            val chunks = sms.divideMessage(body)
            val intents = ArrayList<PendingIntent>(chunks.size)
            repeat(chunks.size) {
                intents.add(
                    PendingIntent.getBroadcast(
                        this, requestCode++,
                        Intent(ACTION_SENT).setPackage(packageName).putExtra("id", id),
                        PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_ONE_SHOT
                    )
                )
            }
            pendingParts[id] = chunks.size
            setStatus("Sending to $to")
            if (chunks.size == 1) {
                sms.sendTextMessage(to, null, body, intents[0], null)
            } else {
                sms.sendMultipartTextMessage(to, null, chunks, intents, null)
            }
        } catch (e: Exception) {
            pendingParts.remove(id)
            reply(id, false, e.message ?: "send failed")
        }
    }

    private fun reply(id: String, ok: Boolean, error: String) {
        val msg = JSONObject()
            .put("type", "result")
            .put("id", id)
            .put("ok", ok)
            .put("error", error)
        socket?.send(msg.toString())
    }

    @Suppress("DEPRECATION")
    private fun smsManager(): SmsManager =
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            getSystemService(SmsManager::class.java)
        } else {
            SmsManager.getDefault()
        }

    private fun setStatus(s: String) {
        status = s
        if (!stopped) {
            getSystemService(NotificationManager::class.java).notify(NOTIFICATION_ID, notification(s))
        }
        onStatus?.invoke()
    }

    private fun notification(text: String): Notification {
        val open = PendingIntent.getActivity(
            this, 0, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE
        )
        return Notification.Builder(this, CHANNEL)
            .setSmallIcon(android.R.drawable.stat_notify_chat)
            .setContentTitle("SMS relay")
            .setContentText("$text · sent today: ${Prefs(this).sentToday}")
            .setContentIntent(open)
            .setOngoing(true)
            .build()
    }
}
