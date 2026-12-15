// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package io.github.getoffping.gateway

import android.Manifest
import android.annotation.SuppressLint
import android.app.Activity
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.Typeface
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.PowerManager
import android.provider.Settings as AndroidSettings
import android.text.InputType
import android.view.View
import android.widget.Button
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView

/** One page that walks through setup and shows the live status. No layout files, no libraries. */
class MainActivity : Activity() {
    private lateinit var settings: Settings
    private lateinit var status: TextView
    private val ticker = Handler(Looper.getMainLooper())
    private val refresh = object : Runnable {
        override fun run() { showStatus(); ticker.postDelayed(this, 2_000) }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        settings = Settings(this)
        val page = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL; setPadding(dp(16), dp(24), dp(16), dp(24)) }
        fun heading(text: String) = page.addView(TextView(this).apply { this.text = text; textSize = 18f; setTypeface(typeface, Typeface.BOLD); setPadding(0, dp(18), 0, dp(4)) })
        fun note(text: String) = page.addView(TextView(this).apply { this.text = text; textSize = 14f })
        fun button(text: String, onClick: () -> Unit) = page.addView(Button(this).apply { this.text = text; setOnClickListener { onClick() } })
        fun field(hint: String, value: String, password: Boolean = false) = EditText(this).apply {
            this.hint = hint; setText(value); isSingleLine = true
            if (password) inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD
            page.addView(this)
        }

        page.addView(TextView(this).apply { text = "OffPing Gateway"; textSize = 24f; setTypeface(typeface, Typeface.BOLD) })
        status = TextView(this).apply { textSize = 14f; setPadding(0, dp(8), 0, 0) }
        page.addView(status)

        heading("1. Allow SMS")
        note("The app reads incoming texts and sends the replies. If Android says this setting is restricted, " +
            "open App info, tap ⋮ (top right), choose \"Allow restricted settings\", then try again.")
        button("Allow SMS and notifications") {
            val wanted = mutableListOf(Manifest.permission.RECEIVE_SMS, Manifest.permission.SEND_SMS)
            if (Build.VERSION.SDK_INT >= 33) wanted += Manifest.permission.POST_NOTIFICATIONS
            requestPermissions(wanted.toTypedArray(), 1)
        }
        button("Open App info") {
            startActivity(Intent(AndroidSettings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:$packageName")))
        }

        heading("2. Pair with your server")
        note("On the server run:  offping pair  and paste the line it prints. It works like a password. " +
            "If it lists two addresses (home Wi-Fi, then Tailscale), the app uses home Wi-Fi when it can.")
        val pairing = field("offping://…", settings.pairingLine, password = true)
        button("Pair and start") {
            val line = pairing.text.toString().trim()
            if (Pairing.parse(line) == null) {
                pairing.error = "That isn't a complete pairing line"
            } else {
                settings.pairingLine = line
                stopService(Intent(this, GatewayService::class.java))
                GatewayService.start(this)
                showStatus()
            }
        }

        heading("3. Your number(s)")
        note("Only these numbers can text STATUS or FIX to this phone, and they get alerts when the server is " +
            "unreachable for 15 minutes. Comma separated, with country code.")
        val owners = field("+91…", settings.owners.joinToString(", "))
        owners.inputType = InputType.TYPE_CLASS_PHONE
        button("Save numbers") {
            settings.owners = owners.text.split(',').map { it.trim() }.filter { it.isNotEmpty() }
            showStatus()
        }

        heading("4. Keep it running")
        note("Allow unrestricted battery use. On Oppo/ColorOS also turn on Auto launch for this app (App info) " +
            "and lock it in Recents (pull its card down).")
        button("Allow running in the background") { askBatteryExemption() }
        button("Restart the connection") { GatewayService.restart(this); showStatus() }

        setContentView(ScrollView(this).apply { addView(page) })
    }

    override fun onResume() {
        super.onResume()
        ticker.post(refresh)
    }

    override fun onPause() {
        ticker.removeCallbacks(refresh)
        super.onPause()
    }

    @SuppressLint("BatteryLife") // sideloaded gateway app: running in the background is its whole job
    private fun askBatteryExemption() {
        startActivity(Intent(AndroidSettings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, Uri.parse("package:$packageName")))
    }

    private fun granted(permission: String) = checkSelfPermission(permission) == PackageManager.PERMISSION_GRANTED

    private fun showStatus() {
        val sms = granted(Manifest.permission.RECEIVE_SMS) && granted(Manifest.permission.SEND_SMS)
        val battery = getSystemService(PowerManager::class.java).isIgnoringBatteryOptimizations(packageName)
        val paired = settings.pairing
        val lines = mutableListOf(
            (if (sms) "✓" else "✗") + " SMS allowed",
            (if (paired != null) "✓ Paired with " + paired.addresses.joinToString(", ") else "✗ Not paired"),
            (if (settings.owners.isNotEmpty()) "✓" else "✗") + " Owner numbers: ${settings.owners.size}",
            (if (battery) "✓" else "✗") + " Unrestricted battery use",
        )
        if (paired != null) {
            lines += GatewayService.statusText(this).removePrefix("OffPing: ")
            if (settings.lastProblemAt > 0) {
                val ago = Commands.ago((System.currentTimeMillis() - settings.lastProblemAt) / 1000)
                lines += "Last problem $ago ago: ${settings.lastProblem}"
            }
        }
        status.text = lines.joinToString("\n")
        status.visibility = View.VISIBLE
    }

    private fun dp(value: Int) = (value * resources.displayMetrics.density).toInt()
}
