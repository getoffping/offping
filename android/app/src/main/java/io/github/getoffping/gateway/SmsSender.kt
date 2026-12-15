// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package io.github.getoffping.gateway

import android.app.Activity
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.telephony.SmsManager
import java.util.concurrent.ConcurrentHashMap

/** Sends SMS (split into parts when long) and reports the result per message id. */
object SmsSender {
    private class Tracker(var partsLeft: Int, val onResult: (Boolean, String) -> Unit, val onDelivered: () -> Unit) {
        var failure = ""
    }

    private val trackers = ConcurrentHashMap<String, Tracker>()

    private fun manager(context: Context): SmsManager =
        if (Build.VERSION.SDK_INT >= 31) context.getSystemService(SmsManager::class.java) else @Suppress("DEPRECATION") SmsManager.getDefault()

    fun send(context: Context, to: String, text: String, id: String,
             onDelivered: () -> Unit = {}, onResult: (ok: Boolean, error: String) -> Unit) {
        try {
            val sms = manager(context)
            val parts = sms.divideMessage(text)
            trackers[id] = Tracker(parts.size, onResult, onDelivered)
            // A distinct data URI per part keeps Android from merging the PendingIntents.
            fun result(action: String, part: Int) = PendingIntent.getBroadcast(context, 0,
                Intent(action, Uri.parse("offping://sms/$id/$part"), context, SmsResultReceiver::class.java).putExtra("id", id),
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
            val sent = ArrayList(parts.indices.map { result(ACTION_SENT, it) })
            val delivered = ArrayList(parts.indices.map { if (it == parts.lastIndex) result(ACTION_DELIVERED, it) else null })
            sms.sendMultipartTextMessage(to, null, parts, sent, delivered)
        } catch (e: Exception) {
            trackers.remove(id)
            onResult(false, e.message ?: e.javaClass.simpleName)
        }
    }

    internal fun onSent(id: String, resultCode: Int) {
        val t = trackers[id] ?: return
        synchronized(t) {
            if (resultCode != Activity.RESULT_OK && t.failure.isEmpty()) t.failure = "SMS error code $resultCode"
            if (--t.partsLeft > 0) return
        }
        if (t.failure.isNotEmpty()) trackers.remove(id)
        t.onResult(t.failure.isEmpty(), t.failure)
    }

    internal fun onDelivered(id: String) {
        trackers.remove(id)?.onDelivered?.invoke()
    }

    const val ACTION_SENT = "io.github.getoffping.gateway.SMS_SENT"
    const val ACTION_DELIVERED = "io.github.getoffping.gateway.SMS_DELIVERED"
}

/** Receives Android's sent and delivery reports for SmsSender (not exported). */
class SmsResultReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val id = intent.getStringExtra("id") ?: return
        when (intent.action) {
            SmsSender.ACTION_SENT -> SmsSender.onSent(id, resultCode)
            SmsSender.ACTION_DELIVERED -> SmsSender.onDelivered(id)
        }
    }
}
