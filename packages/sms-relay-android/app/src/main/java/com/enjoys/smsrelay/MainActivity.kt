package com.enjoys.smsrelay

import android.Manifest
import android.annotation.SuppressLint
import android.app.Activity
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.PowerManager
import android.provider.Settings
import android.text.InputType
import android.view.View
import android.widget.Button
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast

class MainActivity : Activity() {

    private lateinit var prefs: Prefs
    private lateinit var url: EditText
    private lateinit var token: EditText
    private lateinit var status: TextView
    private lateinit var sent: TextView
    private lateinit var battery: Button

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        prefs = Prefs(this)
        val pad = (16 * resources.displayMetrics.density).toInt()

        url = EditText(this).apply {
            hint = "wss://host/api/g/sms-relay/ws"
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_URI
            setText(prefs.url)
        }
        token = EditText(this).apply {
            hint = "SMS_RELAY_TOKEN"
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
            setText(prefs.token)
        }
        status = TextView(this).apply { textSize = 16f; setPadding(0, pad, 0, 0) }
        sent = TextView(this).apply { textSize = 16f; setPadding(0, pad / 2, 0, pad) }

        val start = Button(this).apply {
            text = "Start relay"
            setOnClickListener { save(); startIfPermitted() }
        }
        val stop = Button(this).apply {
            text = "Stop relay"
            setOnClickListener { RelayService.stop(this@MainActivity) }
        }
        battery = Button(this).apply {
            text = "Allow running in background"
            setOnClickListener { askBatteryExemption() }
        }

        val col = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(pad, pad, pad, pad)
            addView(label("Server URL"))
            addView(url)
            addView(label("Relay token"))
            addView(token)
            addView(status)
            addView(sent)
            addView(start)
            addView(stop)
            addView(battery)
            addView(label("Messages are sent from this phone's default SIM. Keep it on a charger with mobile data or Wi-Fi."))
        }
        setContentView(ScrollView(this).apply { fitsSystemWindows = true; addView(col) })
    }

    override fun onResume() {
        super.onResume()
        RelayService.onStatus = { runOnUiThread { render() } }
        render()
    }

    override fun onPause() {
        RelayService.onStatus = null
        super.onPause()
    }

    private fun label(s: String) = TextView(this).apply {
        text = s
        setPadding(0, (12 * resources.displayMetrics.density).toInt(), 0, 0)
    }

    private fun render() {
        status.text = "Status: ${RelayService.status}"
        sent.text = "Sent today: ${prefs.sentToday}"
        val pm = getSystemService(PowerManager::class.java)
        battery.visibility = if (pm.isIgnoringBatteryOptimizations(packageName)) View.GONE else View.VISIBLE
    }

    private fun save() {
        prefs.url = url.text.toString().trim()
        prefs.token = token.text.toString().trim()
    }

    private fun startIfPermitted() {
        if (prefs.token.isEmpty()) {
            Toast.makeText(this, "Enter the relay token", Toast.LENGTH_SHORT).show()
            return
        }
        val needed = buildList {
            add(Manifest.permission.SEND_SMS)
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) add(Manifest.permission.POST_NOTIFICATIONS)
        }.filter { checkSelfPermission(it) != PackageManager.PERMISSION_GRANTED }

        if (needed.isEmpty()) {
            prefs.enabled = true
            RelayService.start(this)
        } else {
            requestPermissions(needed.toTypedArray(), 1)
        }
    }

    override fun onRequestPermissionsResult(code: Int, permissions: Array<out String>, results: IntArray) {
        super.onRequestPermissionsResult(code, permissions, results)
        if (checkSelfPermission(Manifest.permission.SEND_SMS) == PackageManager.PERMISSION_GRANTED) {
            prefs.enabled = true
            RelayService.start(this)
        } else {
            Toast.makeText(this, "SMS permission is required", Toast.LENGTH_LONG).show()
        }
    }

    @SuppressLint("BatteryLife")
    private fun askBatteryExemption() {
        startActivity(
            Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, Uri.parse("package:$packageName"))
        )
    }
}
