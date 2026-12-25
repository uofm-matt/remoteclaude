package com.matt.rclauncher

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class TransfersTest {
    private var files = 0
    private fun up(name: String, folder: String = "") = Transfer.Up("content://${files++}", name, folder)
    private fun Batch.moved() = finish(Outcome(current!!))
    private fun Batch.lost() = finish(Outcome(current!!, "no"))
    private val Batch.names get() = waiting.map { it.name }

    @Test fun aBatchCountsUpToItsTotal() {
        var batch = Batch().add(listOf(up("a"), up("b"), Transfer.Down("sub/c")))
        assertEquals(3, batch.total)
        batch = batch.next()
        assertEquals("a", batch.current?.name)
        assertEquals("1 of 3", batch.place)
        batch = batch.progress(40).moved().next()
        assertEquals(0, batch.percent)
        assertEquals("2 of 3", batch.place)
        batch = batch.lost().next()
        assertEquals("c", batch.current?.name)
        batch = batch.moved().next()
        assertNull(batch.current)
        assertFalse(batch.active)
        assertEquals(listOf(2, 1, 3), listOf(batch.moved.size, batch.failed.size, batch.total))
    }

    @Test fun anIdleBatchStartsOverAndABusyOneGrows() {
        val busy = Batch().add(listOf(up("a"))).next()
        assertEquals(2, busy.add(listOf(up("b"))).total)
        assertEquals(1, busy.moved().next().add(listOf(up("b"))).total)
    }

    @Test fun droppingLeavesTheFileInFlightToItsOwnEnd() {
        val batch = Batch().add(listOf(up("a"), up("b"), up("c"))).next().drop()
        assertTrue(batch.active)
        assertEquals("a", batch.current?.name)
        val ended = batch.finish(Outcome(batch.current!!, CANCELLED)).next()
        assertFalse(ended.active)
        assertEquals(listOf("b", "c", "a"), ended.failed.map { it.transfer.name })
    }

    @Test fun twoFilesOfOneNameBothArrive() {
        val batch = Batch().add(listOf(up("image.jpg"), up("Image.JPG"), up("image.jpg"), up("image.jpg", "sub"), up(".env"), up(".env")))
        assertEquals(listOf("image.jpg", "Image (2).JPG", "image (3).jpg", "image.jpg", ".env", ".env (2)"), batch.names)
    }

    @Test fun aFileInFlightKeepsItsNameToo() {
        val batch = Batch().add(listOf(up("image.jpg"))).next().add(listOf(up("image.jpg")))
        assertEquals(listOf("image (2).jpg"), batch.names)
    }

    @Test fun aFileThatHasArrivedKeepsItsNameToo() {
        val batch = Batch().add(listOf(up("image.jpg"), up("b"))).next().moved().next().add(listOf(up("image.jpg")))
        assertEquals(listOf("image (2).jpg"), batch.names)
    }

    @Test fun aSecondTapOnAFileThatIsOnItsWayDoesNothing() {
        val photo = up("a")
        val batch = Batch().add(listOf(photo, Transfer.Down("b"))).next()
        assertEquals(2, batch.add(listOf(photo.copy(key = "other"), Transfer.Down("b"))).total)
        assertEquals(3, batch.add(listOf(photo.copy(folder = "sub"))).total)
        // once it has arrived it may go again, in place of itself
        assertEquals(listOf("b", "a"), batch.moved().add(listOf(photo)).names)
    }

    @Test fun aDownloadIsNamedByTheEndOfItsPath() {
        assertEquals("c.txt", Transfer.Down("a/b/c.txt").name)
        assertEquals("c.txt", Transfer.Down("c.txt").name)
    }
}
