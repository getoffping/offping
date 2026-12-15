// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package io.github.getoffping.gateway

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.provider.Telephony
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.UUID

/** Android delivers every incoming SMS here, even when the app isn't running. */
class SmsReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != Telephony.Sms.Intents.SMS_RECEIVED_ACTION) return
        val parts = Telephony.Sms.Intents.getMessagesFromIntent(intent) ?: return
        val settings = Settings(context)
        // One long SMS arrives as several parts from the same sender.
        for ((sender, pieces) in parts.filterNotNull().groupBy { it.displayOriginatingAddress ?: "" }) {
            if (sender.isEmpty()) continue
            val body = pieces.joinToString("") { it.displayMessageBody ?: "" }
            val command = Commands.parse(body)
            if (command != null && Commands.isOwner(sender, settings.owners)) {
                ownerCommand(context, command, sender)
                continue // owner commands never go to the AI, so they work while the server is down
            }
            val received = DateTimeFormatter.ISO_OFFSET_DATE_TIME
                .format(Instant.ofEpochMilli(pieces.first().timestampMillis).atZone(ZoneId.systemDefault()))
            Store.get(context).add(Sms(UUID.randomUUID().toString(), sender, body, received))
        }
        GatewayService.poke(context)
    }

    private fun ownerCommand(context: Context, command: String, sender: String) {
        val reply = when (command) {
            "fix" -> {
                GatewayService.restart(context)
                // Tailscale's documented automation intent; harmless if Tailscale isn't installed.
                context.sendBroadcast(Intent("com.tailscale.ipn.CONNECT_VPN").setClassName("com.tailscale.ipn", "com.tailscale.ipn.IPNReceiver"))
                "OffPing: reconnecting now and asked Tailscale to connect. Text STATUS in a minute."
            }
            else -> GatewayService.statusText(context)
        }
        if (Settings(context).takeQuota()) SmsSender.send(context, sender, reply, "cmd-" + UUID.randomUUID()) { _, _ -> }
    }
}

/** Starts the service after a reboot or an app update. */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action == Intent.ACTION_BOOT_COMPLETED || intent.action == Intent.ACTION_MY_PACKAGE_REPLACED) {
            if (Settings(context).pairing != null) GatewayService.start(context)
        }
    }
}

/**
 * Wakes the app about every 10 minutes, also while the phone is idle. Some phones (ColorOS) freeze apps with the
 * screen off despite a foreground service; this alarm lets the alert check and the reconnect run anyway.
 */
class WakeReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (Settings(context).pairing == null) return
        GatewayService.restart(context)
        GatewayService.scheduleWake(context)
    }
}

