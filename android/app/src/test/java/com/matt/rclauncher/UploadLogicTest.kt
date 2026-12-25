package com.matt.rclauncher

import com.matt.rclauncher.api.models.Upload
import java.io.ByteArrayInputStream
import java.io.ByteArrayOutputStream
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertSame
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

class UploadLogicTest {
    private val lost = ServerProblem(null, "Can't reach box")

    /** A server of 10 bytes. Each send stores what [sends] says, or fails with it. */
    private inner class Fake(vararg sends: Any) {
        private val left = ArrayDeque(sends.toList())
        var held = 0L
        val offsets = mutableListOf<Long>()
        var pauses = 0

        fun upload() = runBlocking {
            sendUntilStored({ Upload(held, held == 10L) }, ::send, { pauses++ })
        }

        private fun send(offset: Long): Upload {
            offsets += offset
            val (more, problem) = when (val next = left.removeFirstOrNull() ?: 0) {
                is Pair<*, *> -> next.first as Int to next.second as ServerProblem
                is ServerProblem -> 0 to next
                else -> next as Int to null
            }
            held += more
            problem?.let { throw it }
            return Upload(held, held == 10L)
        }
    }

    @Test fun aWholeSendIsAllItTakes() {
        val server = Fake(10)
        server.upload()
        assertEquals(listOf(0L), server.offsets)
        assertEquals(0, server.pauses)
    }

    @Test fun aLostConnectionGoesOnFromWhatTheServerHolds() {
        val server = Fake(4 to lost, 3 to lost, 3)
        server.upload()
        assertEquals(listOf(0L, 4L, 7L), server.offsets)
    }

    @Test fun anAnswerLostAfterTheLastByteIsFoundOut() {
        val server = Fake(10 to lost)
        server.upload()
        assertEquals(listOf(0L), server.offsets)
    }

    @Test fun whatTheServerHasIsNotSentAgain() {
        val server = Fake().apply { held = 10 }
        server.upload()
        assertTrue(server.offsets.isEmpty())
    }

    @Test fun aRefusalIsFinal() {
        for (status in listOf(400, 401, 403, 404, 507)) {
            val server = Fake(ServerProblem(status, "no"), 10)
            assertEquals(status, assertThrows(ServerProblem::class.java) { server.upload() }.status)
            assertEquals(1, server.offsets.size)
        }
    }

    @Test fun aConflictOrABusyProxyAsksAgain() {
        for (status in listOf(409, 502, 503, 504)) {
            val server = Fake(ServerProblem(status, "later"), 10)
            server.upload()
            assertEquals(2, server.offsets.size)
        }
    }

    @Test fun itGivesUpWhenNothingMovesAndStartsCountingAgainWhenSomethingDoes() {
        val stuck = Fake(*Array(20) { lost })
        assertSame(lost, assertThrows(ServerProblem::class.java) { stuck.upload() })
        assertEquals(MAX_TRIES, stuck.offsets.size)
        val slow = Fake(*Array(4) { lost }, 1 to lost, *Array(4) { lost }, 9)
        slow.upload()
        assertEquals(10, slow.offsets.size)
    }

    @Test fun theStateCanFailTooAndIsNeverTakenForZero() {
        var asked = 0
        val sent = mutableListOf<Long>()
        assertThrows(ServerProblem::class.java) {
            runBlocking { sendUntilStored({ asked++; throw lost }, { sent += it; Upload(0, false) }, { }) }
        }
        assertEquals(MAX_TRIES, asked)
        assertTrue(sent.isEmpty())
    }

    @Test fun theWaitsGrowAndOutlastAShortOutage() {
        val waits = (1..<MAX_TRIES).map(::retryPauseMs)
        assertEquals(listOf(1500L, 3000L, 6000L, 12_000L, 24_000L, 30_000L, 30_000L), waits)
    }

    // --- the bytes ---

    private val data = ByteArray(200_000) { (it * 7).toByte() }

    @Test fun copyExactlyCopiesItAll() {
        val out = ByteArrayOutputStream()
        val marks = mutableListOf<Long>()
        copyExactly(ByteArrayInputStream(data), data.size.toLong(), { b, n -> out.write(b, 0, n) }, marks::add)
        assertArrayEquals(data, out.toByteArray())
        assertEquals(data.size.toLong(), marks.last())
    }

    @Test fun aFileOfAnotherSizeNeverArrivesWhole() {
        for (count in listOf(1L, 65_536L, 150_000L, data.size - 1L, data.size + 1L)) {
            val out = ByteArrayOutputStream()
            assertThrows(PhoneProblem::class.java) {
                copyExactly(ByteArrayInputStream(data), count, { b, n -> out.write(b, 0, n) }, { })
            }
            assertTrue("$count", out.size() < count)
        }
    }

    @Test fun skipFullyIsExact() {
        val stubborn = object : ByteArrayInputStream(data) {
            override fun skip(n: Long): Long = 0  // it may, and then the bytes have to be read
        }
        for (input in listOf(ByteArrayInputStream(data), stubborn)) {
            skipFully(input, 70_000)
            assertArrayEquals(data.copyOfRange(70_000, data.size), input.readBytes())
        }
        assertThrows(PhoneProblem::class.java) { skipFully(ByteArrayInputStream(ByteArray(100)), 5000) }
    }

    @Test fun aSharedNameIsReducedToItsBaseName() {
        assertEquals("photo.jpg", safeName("photo.jpg"))
        assertEquals("passwd", safeName("../../etc/passwd"))
        assertEquals("x.txt", safeName("C:\\Users\\me\\x.txt"))
        for (nothing in listOf("..", "dir/", "", null)) assertEquals("upload.bin", safeName(nothing))
    }
}
