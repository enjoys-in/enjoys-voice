package com.enjoys.smsrelay

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/** Restarts the relay after a reboot or app update if it was left running. */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        when (intent.action) {
            Intent.ACTION_BOOT_COMPLETED, Intent.ACTION_MY_PACKAGE_REPLACED -> {
                val p = Prefs(context)
                if (p.enabled && p.token.isNotEmpty()) RelayService.start(context)
            }
        }
    }
}
