// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package io.github.getoffping.gateway

import android.content.Context
import java.time.LocalDate

/** App settings in private storage. The pairing line works like a password and never leaves the phone. */
class Settings(context: Context) {
    private val prefs = context.applicationContext.getSharedPreferences("offping", Context.MODE_PRIVATE)

    var pairingLine: String
        get() = prefs.getString("pairing", "") ?: ""
        set(v) = prefs.edit().putString("pairing", v).apply()

    val pairing: Pairing? get() = Pairing.parse(pairingLine)

    /** Numbers allowed to use STATUS / FIX, and who gets alerts. */
    var owners: List<String>
        get() = (prefs.getString("owners", "") ?: "").split(',').map { it.trim() }.filter { it.isNotEmpty() }
        set(v) = prefs.edit().putString("owners", v.joinToString(",")).apply()

    /** Last successful request to the server (ms since the epoch), 0 = never. */
    var lastContact: Long
        get() = prefs.getLong("last_contact", 0)
        set(v) = prefs.edit().putLong("last_contact", v).apply()

    /** The server address of the last successful request. */
    var via: String
        get() = prefs.getString("via", "") ?: ""
        set(v) = prefs.edit().putString("via", v).apply()

    /** The latest failed request, in plain words, and when (ms since the epoch). */
    val lastProblem: String get() = prefs.getString("problem", "") ?: ""
    val lastProblemAt: Long get() = prefs.getLong("problem_at", 0)

    fun recordProblem(text: String) {
        prefs.edit().putString("problem", text).putLong("problem_at", System.currentTimeMillis()).apply()
    }

    var serverAlertSent: Boolean
        get() = prefs.getBoolean("server_alert", false)
        set(v) = prefs.edit().putBoolean("server_alert", v).apply()

    var lowBatteryAlertSent: Boolean
        get() = prefs.getBoolean("battery_alert", false)
        set(v) = prefs.edit().putBoolean("battery_alert", v).apply()

    /** SMS this app may send per day (replies and its own alerts), like the gateway app's cap. */
    var dailyCap: Int
        get() = prefs.getInt("daily_cap", 150)
        set(v) = prefs.edit().putInt("daily_cap", v).apply()

    /** Counts one SMS against today's cap; false when the cap is reached. */
    @Synchronized
    fun takeQuota(): Boolean {
        val today = LocalDate.now().toString()
        val used = if (prefs.getString("cap_day", "") == today) prefs.getInt("cap_used", 0) else 0
        if (used >= dailyCap) return false
        prefs.edit().putString("cap_day", today).putInt("cap_used", used + 1).apply()
        return true
    }
}
