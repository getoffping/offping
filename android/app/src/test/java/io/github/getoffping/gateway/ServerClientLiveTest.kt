// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package io.github.getoffping.gateway

import java.io.IOException
import java.util.UUID
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Assume.assumeTrue
import org.junit.Test

/**
 * The app's real network code against the real Go server in companion mode.
 * Runs only when android/tools/live-test.sh starts a server and passes its pairing line.
 */
class ServerClientLiveTest {
    private val line = System.getenv("OFFPING_TEST_LINE") ?: ""
    private val allowed = System.getenv("OFFPING_TEST_NUMBER") ?: "+919999999999"

    @Test fun roundTripWithTheGoServer() {
        assumeTrue("set by tools/live-test.sh", line.isNotEmpty())
        val pairing = Pairing.parse(line)!!
        var contacts = 0
        val client = ServerClient(pairing) { contacts++ }

        assertEquals(0, client.hello(PhoneInfo("test", 80, true, "Wi-Fi")))
        val id = UUID.randomUUID().toString()
        val sms = Sms(id, allowed, "AI Reply with just the word PONG.", "2026-12-13T12:00:00+05:30")
        assertEquals(listOf(id), client.received(listOf(sms)))
        assertEquals(listOf(id), client.received(listOf(sms))) // a repeat is confirmed, not answered twice

        var replies = emptyList<Outgoing>()
        for (attempt in 1..4) {
            replies = client.outbox(30)
            if (replies.isNotEmpty()) break
        }
        assertEquals(1, replies.size)
        assertEquals(allowed, replies[0].to)
        assertTrue("reply was: ${replies[0].text}", replies[0].text.endsWith(" #1"))
        client.sent(listOf(Report(replies[0].id, "sent"), Report(replies[0].id, "delivered")))
        assertTrue(client.outbox(2).isEmpty())
        assertTrue(contacts >= 6)
        println("live reply: ${replies[0].text}")
    }

    @Test fun refusesAWrongTokenOrAWrongCertificate() {
        assumeTrue("set by tools/live-test.sh", line.isNotEmpty())
        val pairing = Pairing.parse(line)!!
        try {
            ServerClient(pairing.copy(token = "B".repeat(43))).hello(PhoneInfo("test", 1, false, "x"))
            fail("a wrong token was accepted")
        } catch (e: HttpException) {
            assertEquals(401, e.code)
        }
        try {
            ServerClient(pairing.copy(fingerprint = "zXRtybzvyWyCS43AZqaQjd29IhYraUi9u2tt2fGsRC0")).hello(PhoneInfo("test", 1, false, "x"))
            fail("connected to a server whose certificate doesn't match the pairing")
        } catch (e: IOException) {
            assertTrue(e.toString(), e !is HttpException) // the TLS handshake itself failed
        }
    }

    /** Like being away from home: the first address doesn't answer, the second (the real server) does. */
    @Test fun movesOnToTheNextAddress() {
        assumeTrue("set by tools/live-test.sh", line.isNotEmpty())
        val real = Pairing.parse(line)!!
        val pairing = real.copy(addresses = listOf(Address("127.0.0.1", 1)) + real.addresses)
        val chooser = AddressChooser(pairing.addresses.size)
        val problems = mutableListOf<String>()
        var answered: Address? = null
        for (attempt in 1..3) {
            val client = ServerClient(pairing, pairing.addresses[chooser.current], 2_000)
            try {
                client.hello(PhoneInfo("test", 50, false, "Wi-Fi"))
                answered = client.address
                break
            } catch (e: IOException) {
                problems += Problems.describe(e, client.address)
                assertTrue("should try the next address at once", chooser.failed(pairing.addresses.indexOf(client.address)))
            }
        }
        assertEquals(real.addresses[0], answered)
        assertEquals(listOf("nothing answers at 127.0.0.1:1 (is offping running?)"), problems)
    }
}
