package com.matt.rclauncher

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** The completion call the app injects into the files page must be guarded (older pages
 *  lack the hook) and must survive hostile file names without breaking out of the string.
 *  Exact strings, so an over- or under-escaping implementation cannot pass on fragments. */
class DownloadLogicTest {

    @Test
    fun plainNameAndOutcome() {
        assertEquals(
            "window.rcDownloadDone&&rcDownloadDone(\"report.pdf\",true)",
            DownloadLogic.doneScript("report.pdf", true),
        )
        assertTrue(DownloadLogic.doneScript("x", false).endsWith(",false)"))
    }

    @Test
    fun hostileNameStaysInsideTheStringLiteral() {
        assertEquals(
            "window.rcDownloadDone&&rcDownloadDone(\"a\\\"b\\\\c\\u003c/script\\u003e\\nd\",true)",
            DownloadLogic.doneScript("a\"b\\c</script>\nd", true),
        )
    }

    @Test
    fun lineTerminatorsAndControlsAreEscaped() {
        // U+2028/2029 end a JS statement while being invisible in a file name; a NUL or a
        // tab must not reach evaluateJavascript raw either
        assertEquals("\"x\\u2028y\\u2029z\"", DownloadLogic.jsString("x\u2028y\u2029z"))
        assertEquals("\"a\\u0000b\\u0009c\\u007fd\\r\"", DownloadLogic.jsString("a\u0000b\tc\u007fd\r"))
    }

    @Test
    fun onlyHttpLinksGoToTheDownloadManager() {
        assertTrue(DownloadLogic.isHttp("http://h:8787/files/a.zip"))
        assertTrue(DownloadLogic.isHttp("HTTPS://h/files/a.zip"))
        // the files page hands a browser a blob: link; DownloadManager throws on it
        assertFalse(DownloadLogic.isHttp("blob:http://h:8787/3f2a"))
        assertFalse(DownloadLogic.isHttp("data:text/plain,x"))
        assertFalse(DownloadLogic.isHttp("file:///sdcard/x"))
    }

    @Test
    fun theSavedNameIsTheUrlsLastSegment() {
        assertEquals("backup.tar.gz", DownloadLogic.nameFromUrl("http://h/files/sub/backup.tar.gz"))
        assertEquals("log.gz", DownloadLogic.nameFromUrl("http://h/files/log.gz?token=t#frag"))
        assertEquals("a b+c.txt", DownloadLogic.nameFromUrl("http://h/files/a%20b+c.txt"))
        assertEquals("r\u00e9sum\u00e9.pdf", DownloadLogic.nameFromUrl("http://h/files/r%C3%A9sum%C3%A9.pdf"))
    }

    @Test
    fun aUrlWithNoUsableNameFallsBack() {
        assertNull(DownloadLogic.nameFromUrl("http://h/files/"))
        assertNull(DownloadLogic.nameFromUrl("http://h/files/%2E%2E"))
        assertNull(DownloadLogic.nameFromUrl("http://h/files/a%2Fb"))  // a decoded slash is a path
        assertNull(DownloadLogic.nameFromUrl("http://h/files/bad%zz"))
    }

    @Test
    fun onlyAuthFailuresGetTheTokenPage() {
        assertTrue(DownloadLogic.needsToken(401))
        assertTrue(DownloadLogic.needsToken(403))
        assertFalse(DownloadLogic.needsToken(404))
        assertFalse(DownloadLogic.needsToken(500))
    }
}
