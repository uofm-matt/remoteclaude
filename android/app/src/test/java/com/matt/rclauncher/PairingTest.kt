package com.matt.rclauncher

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class PairingTest {

    private fun url(text: String) = serverUrl(text)?.toString()

    @Test fun aBareHostGetsHttpsAndTheUsualPort() {
        assertEquals("https://box.local:8788/", url(" box.local "))
        assertEquals("https://10.0.0.5:8788/", url("10.0.0.5"))
        assertEquals("https://10.0.0.5:9000/", url("10.0.0.5:9000"))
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
        assertNull(url("not a host"))
    }

    @Test fun aTokenIsTakenWholeOrNotAtAll() {
        val token = "rcd_" + "a1-_".repeat(10) + "xyz"
        assertEquals(token, deviceToken("  $token\n"))
        assertNull(deviceToken("launcher-token"))
        assertNull(deviceToken("$token $token"))
        assertNull(deviceToken("rcd_short"))
    }
}
