package com.matt.rclauncher

import java.util.UUID
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow

/** One file on its way. [name] is the file's own name, for the screen. */
internal sealed interface Transfer {
    val name: String

    /** Equal for two requests to bring the same file to the same place. */
    val what: Any

    /** From the content URI [uri] to [folder] of the share. [key] marks these exact bytes: the
     *  server goes on with an upload of the same key, and starts over for any other. */
    data class Up(
        val uri: String,
        override val name: String,
        val folder: String,
        val key: String = UUID.randomUUID().toString(),
    ) : Transfer {
        override val what get() = uri to folder
    }

    /** The share's file at [path], to the phone's Downloads. */
    data class Down(val path: String) : Transfer {
        override val name get() = path.substringAfterLast('/')
        override val what get() = path
    }
}

/**
 * Everything queued since the queue was last idle, and how far it is. Values only: the service
 * works through it, the screens and the notification read it.
 *
 * shortcut: it is not kept on disk, so what waits is lost if Android ends the process. The right
 * to read a shared file ends with the process too, so a kept queue could only save downloads.
 */
internal data class Batch(
    val waiting: List<Transfer> = emptyList(),
    val current: Transfer? = null,
    val percent: Int = 0,
    val moved: List<Transfer> = emptyList(),
    val failed: List<Outcome> = emptyList(),
) {
    val active get() = current != null || waiting.isNotEmpty()
    val total get() = moved.size + failed.size + waiting.size + if (current == null) 0 else 1

    /** "2 of 5", or nothing for a single file. */
    val place get() = if (total > 1) "${moved.size + failed.size + 1} of $total" else ""

    fun add(files: List<Transfer>): Batch = files.fold(if (active) this else Batch(), Batch::add)

    private fun add(file: Transfer): Batch {
        val ahead = waiting + listOfNotNull(current)
        if (ahead.any { it.what == file.what }) return this  // a second tap on a file that is on its way
        return copy(waiting = waiting + file.apart(ahead + moved))
    }

    fun next() = copy(waiting = waiting.drop(1), current = waiting.firstOrNull(), percent = 0)

    fun progress(percent: Int) = copy(percent = percent.coerceIn(0, 100))

    fun finish(outcome: Outcome): Batch {
        val ended = copy(current = null, percent = 0)
        return if (outcome.problem == null) ended.copy(moved = moved + outcome.transfer) else ended.copy(failed = failed + outcome)
    }

    /** Drops what has not started. It counts as failed, so that the sum stays right. */
    fun drop() = copy(waiting = emptyList(), failed = failed + waiting.map { Outcome(it, CANCELLED) })

    // Two files called image.jpg, picked from two places, would end as one. Upper and lower case
    // are the same file on a Mac's disk.
    private fun Transfer.apart(others: List<Transfer>): Transfer {
        if (this !is Transfer.Up) return this
        val taken = others.filterIsInstance<Transfer.Up>().filter { it.folder == folder && it.uri != uri }.map { it.name.lowercase() }
        if (name.lowercase() !in taken) return this
        val dot = name.lastIndexOf('.').takeIf { it > 0 } ?: name.length
        val free = generateSequence(2) { it + 1 }
            .map { name.substring(0, dot) + " ($it)" + name.substring(dot) }
            .first { it.lowercase() !in taken }
        return copy(name = free)
    }
}

internal const val CANCELLED = "Cancelled"

/** How a transfer ended. [saved] is the content URI of a download. */
internal data class Outcome(val transfer: Transfer, val problem: String? = null, val saved: String? = null)

/** The one queue, process-wide, so a screen that is made again reads the one the service works. */
internal object Transfers {
    val batch = MutableStateFlow(Batch())
    val outcomes = MutableSharedFlow<Outcome>(extraBufferCapacity = 64)
}
