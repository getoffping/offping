// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package io.github.getoffping.gateway

import java.io.IOException
import java.net.URL
import java.security.MessageDigest
import java.security.SecureRandom
import java.security.cert.CertificateException
import java.security.cert.X509Certificate
import java.util.Base64
import javax.net.ssl.HostnameVerifier
import javax.net.ssl.HttpsURLConnection
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLSocketFactory
import javax.net.ssl.X509TrustManager
import org.json.JSONArray
import org.json.JSONObject

// Everything in this file is plain Java/Kotlin (no Android classes), so it is tested on the computer
// against the real Go server. Protocol v1: docs/COMPANION_APP.md.

/** One place the server listens, e.g. its home Wi-Fi address or its Tailscale address. */
data class Address(val host: String, val port: Int) {
    val baseUrl: String get() = "https://" + toString()
    override fun toString() = (if (host.contains(':')) "[$host]" else host) + ":" + port

    companion object {
        fun parse(text: String): Address? {
            val (host, portText) = if (text.startsWith("[")) {
                text.substringAfter('[').substringBefore(']') to text.substringAfter("]:", "")
            } else {
                text.substringBeforeLast(':') to text.substringAfterLast(':', "")
            }
            val port = portText.toIntOrNull() ?: return null
            if (host.isEmpty() || port !in 1..65535) return null
            return Address(host, port)
        }
    }
}

/**
 * The line `offping pair` prints: offping://host:port[,host:port…]#<token>.<fingerprint>. The addresses are in
 * order of preference (home Wi-Fi first, then Tailscale); token and certificate are the same for all of them.
 */
data class Pairing(val addresses: List<Address>, val token: String, val fingerprint: String) {
    companion object {
        private val b64url = Regex("^[A-Za-z0-9_-]+$")

        fun parse(line: String): Pairing? {
            val rest = line.trim().removePrefix("offping://").takeIf { line.trim().startsWith("offping://") } ?: return null
            val addressText = rest.substringBefore('#', "")
            val secret = rest.substringAfter('#', "")
            val token = secret.substringBeforeLast('.', "")
            val fingerprint = secret.substringAfterLast('.', "")
            if (addressText.isEmpty() || token.length < 32 || fingerprint.length != 43 ||
                !b64url.matches(token) || !b64url.matches(fingerprint)
            ) return null
            val parts = addressText.split(',').map { it.trim() }
            if (parts.size > 4) return null
            val addresses = parts.map { Address.parse(it) ?: return null }
            return Pairing(addresses, token, fingerprint)
        }
    }
}

/**
 * Which pairing address to use: the earliest one that works. After a network failure on the current address
 * the next one is tried at once; after the last one fails, it starts over from the first (after a back-off).
 */
class AddressChooser(private val count: Int) {
    @Volatile var current = 0
        private set

    /** A request to address [index] failed to connect. True when a later address should be tried right away. */
    @Synchronized
    fun failed(index: Int): Boolean {
        if (count < 2) return false
        if (index == current) current = (index + 1) % count
        return current > index
    }

    /** The preferred address answered again (e.g. the phone is back on home Wi-Fi). */
    @Synchronized
    fun use(index: Int) {
        current = index.coerceIn(0, maxOf(0, count - 1))
    }
}

/** A short, plain description of why a request failed, for the screen and the STATUS reply. */
object Problems {
    fun describe(e: Throwable, address: Address): String {
        val causes = generateSequence(e) { it.cause }.toList()
        return when {
            e is HttpException && e.code == 401 -> "the server refused this pairing (HTTP 401): pair again with the newest line"
            e is HttpException -> "the server at $address answered HTTP ${e.code}"
            causes.any { it is CertificateException } -> "the certificate at $address doesn't match the pairing"
            e is java.net.ConnectException -> "nothing answers at $address (is offping running?)"
            e is java.net.SocketTimeoutException -> "no answer from $address in time (check Wi-Fi or Tailscale)"
            e is java.net.NoRouteToHostException || e is java.net.UnknownHostException ->
                "can't reach $address (check Wi-Fi or Tailscale)"
            else -> "${e.javaClass.simpleName} reaching $address" + (e.message?.let { ": $it" } ?: "")
        }.take(160)
    }
}

/** Base64url SHA-256 of a certificate's DER bytes, the same as the Go server's CertFingerprint. */
fun certFingerprint(der: ByteArray): String =
    Base64.getUrlEncoder().withoutPadding().encodeToString(MessageDigest.getInstance("SHA-256").digest(der))

/** Trusts exactly the certificate whose fingerprint came with the pairing line; no certificate authority. */
class PinningTrustManager(private val fingerprint: String) : X509TrustManager {
    override fun checkServerTrusted(chain: Array<out X509Certificate>?, authType: String?) {
        val leaf = chain?.firstOrNull() ?: throw CertificateException("no certificate")
        val actual = certFingerprint(leaf.encoded)
        if (!MessageDigest.isEqual(actual.toByteArray(), fingerprint.toByteArray())) {
            throw CertificateException("the server's certificate doesn't match the pairing")
        }
    }

    override fun checkClientTrusted(chain: Array<out X509Certificate>?, authType: String?) {
        throw CertificateException("client certificates are not used")
    }

    override fun getAcceptedIssuers(): Array<X509Certificate> = arrayOf()
}

data class Sms(val id: String, val sender: String, val body: String, val receivedAt: String)
data class Outgoing(val id: String, val to: String, val text: String)
data class Report(val id: String, val state: String, val error: String = "")
data class PhoneInfo(val appVersion: String, val battery: Int, val charging: Boolean, val network: String)

class HttpException(val code: Int) : IOException("server answered HTTP $code")

/** Talks to the OffPing server at one of its addresses. Every successful call counts as contact (onContact). */
class ServerClient(
    private val pairing: Pairing,
    val address: Address = pairing.addresses.first(),
    private val connectTimeoutMs: Int = 10_000,
    private val onContact: () -> Unit = {},
) {
    private val sockets: SSLSocketFactory = SSLContext.getInstance("TLS").apply {
        init(null, arrayOf(PinningTrustManager(pairing.fingerprint)), SecureRandom())
    }.socketFactory

    // The pin above is the identity check, so the host name in the certificate doesn't matter.
    private val anyHost = HostnameVerifier { _, _ -> true }

    private fun call(method: String, path: String, body: JSONObject?, readTimeoutMs: Int = 30_000): JSONObject {
        val c = URL(address.baseUrl + path).openConnection() as HttpsURLConnection
        try {
            c.sslSocketFactory = sockets
            c.hostnameVerifier = anyHost
            c.requestMethod = method
            c.connectTimeout = connectTimeoutMs
            c.readTimeout = readTimeoutMs
            c.useCaches = false
            c.setRequestProperty("Authorization", "Bearer " + pairing.token)
            if (body != null) {
                c.doOutput = true
                c.setRequestProperty("Content-Type", "application/json")
                c.outputStream.use { it.write(body.toString().toByteArray(Charsets.UTF_8)) }
            }
            val code = c.responseCode
            val text = (if (code < 400) c.inputStream else c.errorStream)?.bufferedReader()?.use { it.readText() } ?: ""
            if (code != 200) throw HttpException(code)
            onContact()
            return if (text.isBlank()) JSONObject() else JSONObject(text)
        } finally {
            c.disconnect()
        }
    }

    /** Heartbeat; returns how many replies are waiting. */
    fun hello(info: PhoneInfo): Int {
        val body = JSONObject().put("app_version", info.appVersion).put("battery", info.battery)
            .put("charging", info.charging).put("network", info.network)
        return call("POST", "/v1/phone/hello", body).optInt("outbox", 0)
    }

    /** Pushes received texts; returns the ids the server has stored (safe to forget). */
    fun received(batch: List<Sms>): List<String> {
        val messages = JSONArray()
        for (s in batch) {
            messages.put(JSONObject().put("id", s.id).put("sender", s.sender).put("body", s.body)
                .put("received_at", s.receivedAt))
        }
        val stored = call("POST", "/v1/phone/received", JSONObject().put("messages", messages)).optJSONArray("stored")
            ?: return emptyList()
        return List(stored.length()) { stored.getString(it) }
    }

    /** Long-poll: waits up to waitSeconds for replies to send. */
    fun outbox(waitSeconds: Int): List<Outgoing> {
        val out = call("GET", "/v1/phone/outbox?wait=$waitSeconds", null, (waitSeconds + 20) * 1000)
            .optJSONArray("messages") ?: return emptyList()
        return List(out.length()) {
            val m = out.getJSONObject(it)
            Outgoing(m.getString("id"), m.getString("to"), m.getString("text"))
        }
    }

    fun sent(reports: List<Report>) {
        val list = JSONArray()
        for (r in reports) list.put(JSONObject().put("id", r.id).put("state", r.state).put("error", r.error))
        call("POST", "/v1/phone/sent", JSONObject().put("reports", list))
    }
}

/** Owner commands and the STATUS text. */
object Commands {
    private val pattern = Regex("^\\s*(status|fix)\\s*$", RegexOption.IGNORE_CASE)

    /** "status" or "fix" for an exact command (any case, surrounding spaces), else null. */
    fun parse(body: String): String? = pattern.find(body)?.groupValues?.get(1)?.lowercase()

    /** Same phone number despite formatting: compares the last 10 digits (fewer if shorter, at least 7). */
    fun sameNumber(a: String, b: String): Boolean {
        val x = a.filter { it.isDigit() }
        val y = b.filter { it.isDigit() }
        if (x.length < 7 || y.length < 7) return false
        val n = minOf(10, x.length, y.length)
        return x.takeLast(n) == y.takeLast(n)
    }

    fun isOwner(sender: String, owners: List<String>) = owners.any { sameNumber(sender, it) }

    fun ago(seconds: Long): String = when {
        seconds < 60 -> "$seconds s"
        seconds < 3600 -> "${seconds / 60} min"
        seconds < 172800 -> "${seconds / 3600} h"
        else -> "${seconds / 86400} days"
    }

    /** [problem] is the latest error, given only while it is newer than the last contact. */
    fun statusText(contactAgoSeconds: Long?, queued: Int, battery: Int, charging: Boolean, network: String,
                   version: String, via: String = "", problem: String = "", problemAgoSeconds: Long = 0): String {
        val server = (if (contactAgoSeconds == null) "server not reached yet" else "server contact ${ago(contactAgoSeconds)} ago") +
            (if (via.isNotEmpty() && contactAgoSeconds != null) " via $via" else "")
        val power = "battery $battery%" + if (charging) " charging" else ""
        val error = if (problem.isEmpty()) "" else " | error ${ago(problemAgoSeconds)} ago: $problem"
        return "OffPing: $server | queue $queued | $power | $network | app $version$error"
    }
}
