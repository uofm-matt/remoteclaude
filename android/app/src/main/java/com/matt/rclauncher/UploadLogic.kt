package com.matt.rclauncher

import com.matt.rclauncher.api.models.Upload
import java.io.InputStream

/** No answer at all, or one the document says to go on from. Everything else is final. */
internal val ServerProblem.mayPass: Boolean get() = status == null || status in setOf(409, 502, 503, 504)

/**
 * Sends a file until the server says it is stored, going on after a lost connection from what
 * the server holds. It keeps going while it sees that number grow, and gives up after
 * [MAX_TRIES] tries in a row without that, with the last problem.
 *
 * @param state asks the server where the upload stands, which also gives every lasting refusal
 * @param send sends the file from that offset
 * @param pause waits before another try, given the tries so far without anything new
 */
internal suspend fun sendUntilStored(
    state: suspend () -> Upload,
    send: suspend (Long) -> Upload,
    pause: suspend (Int) -> Unit,
) {
    var held = -1L
    var stalls = 0
    while (true) {
        val problem = try {
            val upload = state()
            if (upload.stored) return
            if (upload.received > held) stalls = 0
            held = upload.received
            if (send(held).stored) return
            ServerProblem(200, "The server took the file and did not store it")
        } catch (e: ServerProblem) {
            if (!e.mayPass) throw e
            e
        }
        if (++stalls >= MAX_TRIES) throw problem
        pause(stalls)
    }
}

internal const val MAX_TRIES = 8

/** The wait after try number [tries]. All of them together outlast a phone that changes networks
 *  or a short outage: 106 seconds. */
internal fun retryPauseMs(tries: Int): Long = minOf(1500L shl (tries - 1), 30_000L)

/** Copies the [count] bytes that [input] holds, calling [moved] with the sum so far. An input
 *  with fewer or more is another file than the one that was measured. */
internal inline fun copyExactly(input: InputStream, count: Long, write: (ByteArray, Int) -> Unit, moved: (Long) -> Unit) {
    val buffer = ByteArray(1 shl 16)
    var sum = 0L
    while (sum < count) {
        val n = input.read(buffer, 0, minOf(buffer.size.toLong(), count - sum).toInt())
        if (n < 0) throw PhoneProblem("The file changed while it was being sent")
        // the server stores the file with its last byte, so look for more before sending that
        if (sum + n == count && input.read() >= 0) throw PhoneProblem("The file changed while it was being sent")
        write(buffer, n)
        sum += n
        moved(sum)
    }
}

/**
 * Advance [input] by exactly [n] bytes. skip() may stop short, so the rest is read and thrown
 * away: a miscount here would silently damage the uploaded file.
 */
internal fun skipFully(input: InputStream, n: Long) {
    var left = n
    val buffer = ByteArray(1 shl 16)
    while (left > 0) {
        val skipped = input.skip(left)
        if (skipped > 0) {
            left -= skipped
            continue
        }
        val read = input.read(buffer, 0, minOf(left, buffer.size.toLong()).toInt())
        if (read < 0) throw PhoneProblem("The file changed while it was being sent")
        left -= read
    }
}

/**
 * The name a shared file is stored under: the base name only. The sending app chooses the
 * display name, and one with a slash in it would otherwise write into a subfolder of the
 * share, over whatever is there.
 */
internal fun safeName(display: String?): String {
    val base = display.orEmpty().substringAfterLast('/').substringAfterLast('\\').trim()
    return if (base.isEmpty() || base == "." || base == "..") "upload.bin" else base
}
