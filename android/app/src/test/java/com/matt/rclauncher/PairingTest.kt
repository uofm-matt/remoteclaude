package com.matt.rclauncher

import okhttp3.HttpUrl.Companion.toHttpUrl
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

class PairingTest {

    private fun url(text: String) = serverUrl(text)?.toString()

    @Test fun aBareHostGetsHttpsAndTheUsualPort() {
        assertEquals("https://box.local:8788/", url(" box.local "))
        assertEquals("https://10.0.0.5:8788/", url("10.0.0.5"))
        assertEquals("https://10.0.0.5:9000/", url("10.0.0.5:9000"))
        assertEquals("https://[fd00::1]:8788/", url("[fd00::1]"))
        assertEquals("https://[fd00::1]:9000/", url("[fd00::1]:9000"))
    }

    @Test fun aFullAddressIsKept() {
        assertEquals("https://box.local:8788/", url("https://box.local:8788/"))
        assertEquals("https://box.local/", url("https://box.local:443"))
        assertEquals("https://box.local:8788/", url("https://box.local"))
    }

    @Test fun plainHttpIsRefused() {
        assertNull(url("http://box.local:8787"))
        assertNull(url("HTTP://box.local"))
    }

    @Test fun aPasteThatIsNotAServerIsRefused() {
        assertNull(url(""))
        assertNull(url("https://box.local:8787/?token=x"))
        assertNull(url("https://box.local/files"))
        assertNull(url("https://me@box.local"))
        assertNull(url("https://:pw@box.local"))
        assertNull(url("https://box.local:9000#x"))
        assertNull(url("https://box.local:99999"))
        assertNull(url("https://"))
        assertNull(url("not a host"))
    }

    @Test fun anAddressReadsBackAsTheSameServer() {
        for (text in listOf("box.local:443", "box.local", "[fd00::1]:443")) {
            val server = serverUrl(text)!!
            assertEquals(server, serverUrl(Pairing(server, "").address))
        }
    }

    @Test fun aPairingIsNeverPlainHttpAndDoesNotShowItsToken() {
        assertThrows(IllegalArgumentException::class.java) { Pairing("http://box.local:8787".toHttpUrl(), "secret") }
        assertEquals("https://box.local:8788", Pairing(serverUrl("box.local")!!, "secret").toString())
    }

    @Test fun aTokenIsTakenWholeOrNotAtAll() {
        val token = "rcd_" + "a1-_".repeat(10) + "xyz"
        assertEquals(token, deviceToken("  $token\n"))
        assertNull(deviceToken("launcher-token"))
        assertNull(deviceToken("$token $token"))
        assertNull(deviceToken("rcd_short"))
    }

    @Test fun aTokenOfThePhonesOwnIsOneTheServerTakes() {
        val made = List(100) { newDeviceToken() }
        assertEquals(100, made.toSet().size)
        for (token in made) assertTrue(token, Regex("rcd_[A-Za-z0-9_-]{43}").matches(token))
    }

    /** The same example is in go/pairing_test.go, so that the two sides cannot drift apart. */
    @Test fun theNonceIsTheOneTheServerWorksOut() {
        assertEquals(
            "-u5DpB3U_D_uwCeofbm59SGtje3MzIje9EI9thH-1nY",
            pairingNonce("certificate".toByteArray(), "challenge", "rcd_" + "A".repeat(43)),
        )
    }
}
