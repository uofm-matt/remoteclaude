package com.matt.rclauncher

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class UploadQueueTest {
    private fun queue(vararg names: String, folder: String = ""): UploadQueue =
        UploadQueue().also { it.add(names.map { n -> "content://x/$n" }, names.toList(), folder) }

    @Test
    fun filesGoOutInTheOrderTheyWereAdded() {
        val q = queue("a", "b", "c")
        assertEquals(listOf("a", "b", "c"), generateSequence { q.next()?.also { q.finish(true) } }.map { it.name }.toList())
        assertNull(q.next())
    }

    @Test
    fun theTallyKeepsTheWholeBatchAndAddsUp() {
        val q = queue("a", "b", "c")
        q.next(); q.progress(40)
        assertEquals(UploadState(3, 0, 0, "a", 40, true), q.state())
        q.finish(true)
        q.next(); q.finish(false)
        q.next(); q.finish(true)
        assertEquals(UploadState(3, 2, 1, "", 0, false), q.state())
    }

    @Test
    fun cancelFailsWhatNeverWentOutAndStopsTheWorker() {
        val q = queue("a", "b", "c")
        q.next()
        q.cancel()
        assertTrue(q.isCancelled())
        q.finish(false)               // the one in flight stops short
        assertNull(q.next())
        assertEquals(UploadState(3, 0, 3, "", 0, false), q.state())
    }

    @Test
    fun filesAddedMidBatchJoinIt() {
        val q = queue("a")
        q.next()
        q.add(listOf("content://x/b"), listOf("b"), "")
        q.finish(true)
        assertEquals("b", q.next()?.name)
        assertEquals(2, q.state().total)
    }

    @Test
    fun aDrainedQueueStartsAFreshCountAndForgetsACancel() {
        val q = queue("a")
        q.next(); q.cancel(); q.finish(false)
        q.add(listOf("content://x/b"), listOf("b"), "")
        assertFalse(q.isCancelled())
        assertEquals(UploadState(1, 0, 0, "", 0, true), q.state())
    }

    @Test
    fun theStateIsJsonThePageCanTake() {
        val q = queue("a\"b.txt")
        q.next(); q.progress(250)  // out of range is clamped
        assertEquals(
            "{\"total\":1,\"done\":0,\"failed\":0,\"current\":\"a\\\"b.txt\",\"percent\":100,\"active\":true}",
            q.json(),
        )
    }

    @Test
    fun everyPathSegmentIsEncodedOnItsOwn() {
        assertEquals(
            "http://h:8787/files/my%20docs/2026/a%23b%3Fc.txt?token=T",
            uploadUrl("http://h:8787", "my docs/2026", "a#b?c.txt", "T"),
        )
        assertEquals("http://h/files/a%2Bb.txt?token=T", uploadUrl("http://h", "", "a+b.txt", "T"))
        assertEquals("http://h/files/x.txt?token=T", uploadUrl("http://h", "/", "x.txt", "T"))
    }

    @Test
    fun theFolderComesFromTheFilesPageUrl() {
        assertEquals("", folderFromPageUrl("http://h:8787/files?token=T"))
        assertEquals("", folderFromPageUrl("http://h:8787/files/"))
        assertEquals("sub/my docs", folderFromPageUrl("http://h:8787/files/sub/my%20docs?x=1#top"))
        assertEquals("a+b", folderFromPageUrl("http://h/files/a+b"))
        // not the files page, or a path trying to leave the share: the top folder
        assertEquals("", folderFromPageUrl("http://h:8787/?token=T"))
        assertEquals("", folderFromPageUrl("http://h/filesomething/x"))
        assertEquals("a/b", folderFromPageUrl("http://h/files/a/../b"))
        assertEquals("", folderFromPageUrl(null))
    }
}
