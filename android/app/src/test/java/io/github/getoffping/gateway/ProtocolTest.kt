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
        assertEquals(Pairing("100.64.0.1", 8443, token, fp), p)
        assertEquals("https://100.64.0.1:8443", p.baseUrl)
        val v6 = Pairing.parse("offping://[fd7a::1]:8443#$token.$fp")!!
        assertEquals("fd7a::1", v6.host)
        assertEquals("https://[fd7a::1]:8443", v6.baseUrl)
        for (bad in listOf("", "https://x:1#$token.$fp", "offping://host#$token.$fp", "offping://host:0#$token.$fp",
            "offping://host:8443#$token", "offping://host:8443#short.$fp", "offping://host:8443#$token.${fp}x",
            "offping://:8443#$token.$fp", "offping://host:8443#${token}!.$fp")) {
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

    @Test fun statusTextReadsWell() {
        assertEquals("OffPing: server contact 12 s ago | queue 0 | battery 71% charging | Wi-Fi | app 0.1.0",
            Commands.statusText(12, 0, 71, true, "Wi-Fi", "0.1.0"))
        assertEquals("OffPing: server not reached yet | queue 3 | battery 18% | mobile data | app 0.1.0",
            Commands.statusText(null, 3, 18, false, "mobile data", "0.1.0"))
        assertEquals("2 h", Commands.ago(7300))
    }
}
