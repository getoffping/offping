// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package io.github.getoffping.gateway

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.ServiceInfo
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.os.BatteryManager
import android.os.Build
import android.os.IBinder
import android.util.Log
import java.util.UUID
import java.util.concurrent.Executors

/**
 * Keeps the link to the OffPing server: pushes received texts, long-polls for replies and sends them,
 * sends a heartbeat every minute, and texts the owner when the server has been unreachable for a while.
 */
class GatewayService : Service() {
    @Volatile private var running = false
    private val threads = mutableListOf<Thread>()
    private val wake = Object()
    private val reporter = Executors.newSingleThreadExecutor()
    private val reports = mutableListOf<Report>()
    private val startedAt = System.currentTimeMillis()
    private lateinit var settings: Settings
    private lateinit var store: Store
    private var chooser = AddressChooser(1)
    private var chooserFor: Pairing? = null

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        instance = this
        settings = Settings(this)
        store = Store.get(this)
        val channel = NotificationChannel(CHANNEL, "Connection", NotificationManager.IMPORTANCE_LOW)
        getSystemService(NotificationManager::class.java).createNotificationChannel(channel)
        val notification = notification("Starting")
        if (Build.VERSION.SDK_INT >= 34) {
            startForeground(NOTIFICATION_ID, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
        } else {
            startForeground(NOTIFICATION_ID, notification)
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (!running && settings.pairing != null) {
            running = true
            scheduleWake(this)
            for ((name, loop) in listOf("push" to ::pushLoop, "poll" to ::pollLoop, "tick" to ::tickLoop)) {
                threads += Thread({ loop() }, "offping-$name").apply { isDaemon = true; start() }
            }
        } else if (settings.pairing == null) {
            stopSelf()
        }
        return START_STICKY
    }

    override fun onDestroy() {
        running = false
        threads.forEach { it.interrupt() }
        threads.clear()
        reporter.shutdownNow()
        instance = null
        super.onDestroy()
    }

    /** A client for the address in use now (home Wi-Fi first when the pairing lists several). */
    private fun client(index: Int? = null): ServerClient? {
        val p = settings.pairing ?: return null
        synchronized(this) {
            if (p != chooserFor) { chooser = AddressChooser(p.addresses.size); chooserFor = p }
        }
        val i = (index ?: chooser.current).coerceIn(0, p.addresses.lastIndex)
        val address = p.addresses[i]
        // An earlier address (home Wi-Fi) gets a short connect timeout, so being away costs only a few seconds.
        val timeout = if (i < p.addresses.lastIndex) 4_000 else 10_000
        return ServerClient(p, address, timeout) { contact(address) }
    }

    private fun contact(address: Address) {
        settings.lastContact = System.currentTimeMillis()
        if (settings.via != address.toString()) settings.via = address.toString()
    }

    /**
     * Records why a request failed. A connection failure moves on to the next address; returns true when that
     * address should be tried at once (no back-off).
     */
    private fun failed(c: ServerClient, e: Exception, what: String): Boolean {
        Log.w(TAG, "$what failed via ${c.address}: ${e.message}")
        settings.recordProblem(Problems.describe(e, c.address))
        val p = settings.pairing ?: return false
        if (e is HttpException) return false // the server answered: another address won't help
        return chooser.failed(p.addresses.indexOf(c.address))
    }

    /** Waits up to ms, or until poke() / restart. */
    private fun pause(ms: Long) {
        synchronized(wake) { try { wake.wait(ms) } catch (_: InterruptedException) {} }
    }

    fun wakeUp() = synchronized(wake) { wake.notifyAll() }

    fun restartConnections() {
        threads.forEach { it.interrupt() } // an interrupted request fails and its loop reconnects at once
        wakeUp()
    }

    // Short back-off: the server may be asleep and only awake for a short window.
    private fun backoff(failures: Int) = pause(minOf(30_000L, 5_000L shl minOf(failures, 3)))

    private fun pushLoop() {
        var failures = 0
        while (running) {
            val batch = store.pending(100)
            if (batch.isEmpty()) { pause(30_000); continue }
            val c = client() ?: return
            try {
                store.remove(c.received(batch))
                failures = 0
            } catch (e: Exception) {
                if (!failed(c, e, "push")) backoff(failures++)
            }
        }
    }

    private fun pollLoop() {
        var failures = 0
        while (running) {
            val c = client() ?: return
            try {
                flushReports()
                for (m in c.outbox(55)) handleOutgoing(m)
                failures = 0
            } catch (e: Exception) {
                if (!failed(c, e, "outbox")) backoff(failures++)
            }
        }
    }

    private fun handleOutgoing(m: Outgoing) {
        when {
            store.wasSent(m.id) -> report(Report(m.id, "sent")) // offered again after a lost report
            !settings.takeQuota() -> report(Report(m.id, "failed", "daily SMS limit reached"))
            else -> SmsSender.send(this, m.to, m.text, m.id, onDelivered = { report(Report(m.id, "delivered")) }) { ok, error ->
                if (ok) store.markSent(m.id)
                report(if (ok) Report(m.id, "sent") else Report(m.id, "failed", error))
            }
        }
    }

    private fun report(r: Report) {
        synchronized(reports) { reports += r }
        try { reporter.execute { flushReports() } } catch (_: Exception) {}
    }

    private fun flushReports() {
        val batch = synchronized(reports) { reports.toList().also { reports.clear() } }
        if (batch.isEmpty()) return
        try {
            client()?.sent(batch)
        } catch (e: Exception) {
            synchronized(reports) { reports.addAll(0, batch) } // retried on the next poll
        }
    }

    private fun tickLoop() {
        var lastHello = 0L
        var lastPrune = 0L
        var lastProbe = 0L
        while (running) {
            val now = System.currentTimeMillis()
            val phone = phoneInfo(this)
            if (now - lastHello >= 60_000) {
                val c = client()
                try { c?.hello(phone); lastHello = now } catch (e: Exception) { if (c != null) failed(c, e, "hello") }
            }
            if (chooser.current > 0 && now - lastProbe >= PREFER_FIRST_EVERY_MS) {
                lastProbe = now
                preferFirst(phone)
            }
            if (now - lastPrune > 6 * 3_600_000L) { store.prune(); lastPrune = now }
            alerts(now, phone)
            updateNotification(now)
            pause(30_000)
        }
    }

    private fun alerts(now: Long, phone: PhoneInfo) {
        val owners = settings.owners
        if (owners.isEmpty()) return
        val contact = settings.lastContact
        val away = now - maxOf(contact, startedAt)
        if (!settings.serverAlertSent && away > SERVER_ALERT_MS && !serverAnswersNow(phone)) {
            alertOwners(owners, "OffPing: the server hasn't answered for ${Commands.ago(away / 1000)}. " +
                "Texts are queued and will be answered when it's back. Text STATUS or FIX.")
            settings.serverAlertSent = true
        } else if (settings.serverAlertSent && contact > 0 && now - contact < 120_000) {
            alertOwners(owners, "OffPing: the server is reachable again.")
            settings.serverAlertSent = false
        }
        if (!settings.lowBatteryAlertSent && phone.battery in 1 until 20 && !phone.charging) {
            alertOwners(owners, "OffPing: the gateway phone's battery is at ${phone.battery}%. Please charge it.")
            settings.lowBatteryAlertSent = true
        } else if (settings.lowBatteryAlertSent && (phone.charging || phone.battery >= 30)) {
            settings.lowBatteryAlertSent = false
        }
    }

    /** Back on home Wi-Fi? A quiet try of the first address; errors here are expected when away. */
    private fun preferFirst(phone: PhoneInfo) {
        val c = client(0) ?: return
        try {
            c.hello(phone)
            chooser.use(0)
            Log.i(TAG, "back on ${c.address}")
            wakeUp()
        } catch (_: Exception) {}
    }

    /** One direct try of every address before alerting: the app may just have been frozen while the server was fine. */
    private fun serverAnswersNow(phone: PhoneInfo): Boolean {
        val count = settings.pairing?.addresses?.size ?: return false
        for (i in 0 until count) {
            val c = client(i) ?: return false
            try {
                c.hello(phone) // a successful request also records the contact
                chooser.use(i)
                return true
            } catch (e: Exception) {
                settings.recordProblem(Problems.describe(e, c.address))
            }
        }
        return false
    }

    private fun alertOwners(owners: List<String>, text: String) {
        for (owner in owners) if (settings.takeQuota()) SmsSender.send(this, owner, text, "alert-" + UUID.randomUUID()) { _, _ -> }
    }

    private fun notification(text: String): Notification {
        val open = PendingIntent.getActivity(this, 0, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE)
        return Notification.Builder(this, CHANNEL).setSmallIcon(R.drawable.ic_stat)
            .setContentTitle("OffPing Gateway").setContentText(text).setContentIntent(open).setOngoing(true).build()
    }

    private fun updateNotification(now: Long) {
        val contact = settings.lastContact
        val state = if (contact > 0 && now - contact < 150_000) "Connected" else "Waiting for the server"
        getSystemService(NotificationManager::class.java).notify(NOTIFICATION_ID, notification("$state · ${store.queued()} queued"))
    }

    companion object {
        private const val TAG = "OffPing"
        private const val CHANNEL = "connection"
        private const val NOTIFICATION_ID = 1
        private const val SERVER_ALERT_MS = 15 * 60_000L
        private const val WAKE_EVERY_MS = 10 * 60_000L
        private const val PREFER_FIRST_EVERY_MS = 5 * 60_000L

        @Volatile var instance: GatewayService? = null

        fun start(context: Context) {
            try {
                context.startForegroundService(Intent(context, GatewayService::class.java))
            } catch (e: Exception) {
                Log.w(TAG, "could not start the service: ${e.message}")
            }
        }

        /** A new text is queued: push it now. */
        fun poke(context: Context) = instance?.wakeUp() ?: start(context)

        fun restart(context: Context) = instance?.restartConnections() ?: start(context)

        /** Next wake-up in ~10 min (Android allows idle alarms about every 9 min); no special permission needed. */
        fun scheduleWake(context: Context) {
            val alarms = context.getSystemService(android.app.AlarmManager::class.java) ?: return
            val wake = PendingIntent.getBroadcast(context, 0, Intent(context, WakeReceiver::class.java),
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
            alarms.setAndAllowWhileIdle(android.app.AlarmManager.ELAPSED_REALTIME_WAKEUP,
                android.os.SystemClock.elapsedRealtime() + WAKE_EVERY_MS, wake)
        }

        fun phoneInfo(context: Context): PhoneInfo {
            val battery = context.registerReceiver(null, IntentFilter(Intent.ACTION_BATTERY_CHANGED))
            val level = battery?.getIntExtra(BatteryManager.EXTRA_LEVEL, -1) ?: -1
            val scale = battery?.getIntExtra(BatteryManager.EXTRA_SCALE, 100) ?: 100
            val plugged = (battery?.getIntExtra(BatteryManager.EXTRA_PLUGGED, 0) ?: 0) != 0
            val cm = context.getSystemService(ConnectivityManager::class.java)
            val caps = cm.getNetworkCapabilities(cm.activeNetwork)
            val network = when {
                caps == null -> "no network"
                caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) -> "Wi-Fi"
                caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) -> "mobile data"
                caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN) -> "VPN"
                else -> "other network"
            }
            val percent = if (level >= 0 && scale > 0) level * 100 / scale else -1
            val version = try { context.packageManager.getPackageInfo(context.packageName, 0).versionName ?: "?" } catch (_: Exception) { "?" }
            return PhoneInfo(version, percent, plugged, network)
        }

        fun statusText(context: Context): String {
            val s = Settings(context)
            val info = phoneInfo(context)
            val now = System.currentTimeMillis()
            val ago = if (s.lastContact == 0L) null else (now - s.lastContact) / 1000
            // The latest error only while it is still the newest news (nothing has worked since).
            val current = s.lastProblemAt > s.lastContact
            return Commands.statusText(ago, Store.get(context).queued(), info.battery, info.charging, info.network,
                info.appVersion, via = s.via, problem = if (current) s.lastProblem else "",
                problemAgoSeconds = (now - s.lastProblemAt) / 1000)
        }
    }
}
