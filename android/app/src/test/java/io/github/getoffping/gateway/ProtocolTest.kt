// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package io.github.getoffping.gateway

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ProtocolTest {
    private val token = "A".repeat(43)
    private val fp = "zXRtybzvyWyCS43AZqaQjd29IhYraUi9u2tt2fGsRC0"

    @Test fun parsesPairingLines() {
        val p = Pairing.parse("  offping://100.64.0.1:8443#$token.$fp \n")!!
        assertEquals(Pairing(listOf(Address("100.64.0.1", 8443)), token, fp), p)
        assertEquals("https://100.64.0.1:8443", p.addresses[0].baseUrl)
        val v6 = Pairing.parse("offping://[fd7a::1]:8443#$token.$fp")!!
        assertEquals("fd7a::1", v6.addresses[0].host)
        assertEquals("https://[fd7a::1]:8443", v6.addresses[0].baseUrl)
        // Home Wi-Fi first, then Tailscale: same token and certificate for both.
        val two = Pairing.parse("offping://192.168.1.50:8443,100.64.0.1:8443#$token.$fp")!!
        assertEquals(listOf(Address("192.168.1.50", 8443), Address("100.64.0.1", 8443)), two.addresses)
        assertEquals("192.168.1.50:8443, 100.64.0.1:8443", two.addresses.joinToString(", "))
        for (bad in listOf("", "https://x:1#$token.$fp", "offping://host#$token.$fp", "offping://host:0#$token.$fp",
            "offping://host:8443#$token", "offping://host:8443#short.$fp", "offping://host:8443#$token.${fp}x",
            "offping://:8443#$token.$fp", "offping://host:8443#${token}!.$fp", "offping://a:1,#$token.$fp",
            "offping://a:1,b#$token.$fp", "offping://a:1,b:1,c:1,d:1,e:1#$token.$fp")) {
            assertNull("accepted $bad", Pairing.parse(bad))
        }
    }

    @Test fun fingerprintMatchesTheServerFormula() {
        // base64url(SHA-256) without padding, like Go's CertFingerprint; value computed independently in Python.
        assertEquals(fp, certFingerprint("offping".toByteArray()))
    }

    @Test fun ownerCommandsIgnoreCaseAndSpaces() {
        assertEquals("status", Commands.parse("STATUS "))      // the keyboard's trailing space (2026-12-13)
        assertEquals("status", Commands.parse(" status\n"))
        assertEquals("fix", Commands.parse("Fix"))
        for (not in listOf("STATUSES", "AI status", "status please", "", "fix it")) assertNull(not, Commands.parse(not))
    }

    @Test fun numbersMatchAcrossFormats() {
        assertTrue(Commands.sameNumber("+919876543210", "09876543210"))
        assertTrue(Commands.sameNumber("+91 98765 43210", "9876543210"))
        assertFalse(Commands.sameNumber("+919876543210", "+919876543211"))
        assertFalse(Commands.sameNumber("AX-BANKSM", "+919876543210"))
        assertFalse(Commands.sameNumber("12345", "12345")) // too short to trust
        assertTrue(Commands.isOwner("+919876543210", listOf("+441234567890", "9876543210")))
    }

    @Test fun chooserPrefersEarlierAddresses() {
        val c = AddressChooser(2)
        assertEquals(0, c.current)
        assertTrue(c.failed(0))   // home Wi-Fi failed: try Tailscale right away
        assertEquals(1, c.current)
        assertTrue(c.failed(0))   // a second thread's late failure on 0: Tailscale is already current
        assertEquals(1, c.current)
        assertFalse(c.failed(1))  // Tailscale failed too: back to the start, after a back-off
        assertEquals(0, c.current)
        c.failed(0)
        c.use(0)                  // home Wi-Fi answered again
        assertEquals(0, c.current)
        val single = AddressChooser(1)
        assertFalse(single.failed(0))
        assertEquals(0, single.current)
    }

    @Test fun problemsInPlainWords() {
        val home = Address("192.168.1.50", 8443)
        assertEquals("the server refused this pairing (HTTP 401): pair again with the newest line",
            Problems.describe(HttpException(401), home))
        assertEquals("nothing answers at 192.168.1.50:8443 (is offping running?)",
            Problems.describe(java.net.ConnectException("refused"), home))
        assertEquals("no answer from 192.168.1.50:8443 in time (check Wi-Fi or Tailscale)",
            Problems.describe(java.net.SocketTimeoutException(), home))
        val pin = javax.net.ssl.SSLHandshakeException("handshake").apply {
            initCause(java.security.cert.CertificateException("the server's certificate doesn't match the pairing"))
        }
        assertEquals("the certificate at 192.168.1.50:8443 doesn't match the pairing", Problems.describe(pin, home))
    }

    @Test fun statusTextReadsWell() {
        assertEquals("OffPing: server contact 12 s ago | queue 0 | battery 71% charging | Wi-Fi | app 0.1.0",
            Commands.statusText(12, 0, 71, true, "Wi-Fi", "0.1.0"))
        assertEquals("OffPing: server not reached yet | queue 3 | battery 18% | mobile data | app 0.1.0",
            Commands.statusText(null, 3, 18, false, "mobile data", "0.1.0"))
        assertEquals("2 h", Commands.ago(7300))
        assertEquals("OffPing: server contact 12 s ago via 192.168.1.50:8443 | queue 0 | battery 71% | Wi-Fi | app 0.3.0",
            Commands.statusText(12, 0, 71, false, "Wi-Fi", "0.3.0", via = "192.168.1.50:8443"))
        assertEquals("OffPing: server contact 20 min ago via 100.64.0.1:8443 | queue 2 | battery 64% | Wi-Fi | app 0.3.0" +
            " | error 30 s ago: no answer from 100.64.0.1:8443 in time (check Wi-Fi or Tailscale)",
            Commands.statusText(1200, 2, 64, false, "Wi-Fi", "0.3.0", via = "100.64.0.1:8443",
                problem = "no answer from 100.64.0.1:8443 in time (check Wi-Fi or Tailscale)", problemAgoSeconds = 30))
    }
}
