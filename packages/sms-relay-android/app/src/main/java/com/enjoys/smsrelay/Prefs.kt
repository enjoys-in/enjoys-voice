package com.enjoys.smsrelay

import android.content.Context
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.TimeZone

class Prefs(ctx: Context) {
    private val sp = ctx.getSharedPreferences("relay", Context.MODE_PRIVATE)

    var url: String
        get() = sp.getString("url", DEFAULT_URL)!!
        set(v) = sp.edit().putString("url", v).apply()

    var token: String
        get() = sp.getString("token", "")!!
        set(v) = sp.edit().putString("token", v).apply()

    var enabled: Boolean
        get() = sp.getBoolean("enabled", false)
        set(v) = sp.edit().putBoolean("enabled", v).apply()

    // Same IST day the server uses for OTP_DAILY_LIMIT, so the numbers line up.
    val sentToday: Int
        get() = if (sp.getString("day", "") == today()) sp.getInt("sent", 0) else 0

    fun countSent() {
        sp.edit().putString("day", today()).putInt("sent", sentToday + 1).apply()
    }

    private fun today(): String =
        SimpleDateFormat("yyyy-MM-dd", Locale.US)
            .apply { timeZone = TimeZone.getTimeZone("Asia/Kolkata") }
            .format(Date())

    companion object {
        const val DEFAULT_URL = "wss://voice.enjoys.in/api/g/sms-relay/ws"
    }
}
