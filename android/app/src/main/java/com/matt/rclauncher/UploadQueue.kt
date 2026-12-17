package com.matt.rclauncher

import java.net.URLDecoder
import java.net.URLEncoder

/** One file waiting to go to the share. [uri] is a content URI string; [folder] is the
 *  share-relative directory it lands in ("" for the top). */
internal data class QueuedUpload(val id: Long, val uri: String, val name: String, val folder: String)

/** What the page and the notification show. [total] counts the whole batch, finished files
 *  included, so "3/5" stays true as files complete. */
internal data class UploadState(
    val total: Int,
    val done: Int,
    val failed: Int,
    val current: String,
    val percent: Int,
    val active: Boolean,
)

/**
 * The upload batch, kept free of Android classes so it is unit-testable. The foreground
 * service works through it one file at a time; the activity reads [state] to tell the page.
 * A batch is everything queued since the queue was last idle: when it drains, the next [add]
 * starts a fresh count.
 */
internal class UploadQueue {
    private val waiting = ArrayDeque<QueuedUpload>()
    private var nextId = 1L
    private var total = 0
    private var done = 0
    private var failed = 0
    private var current: QueuedUpload? = null
    private var percent = 0
    private var cancelled = false

    @Synchronized
    fun add(uris: List<String>, names: List<String>, folder: String): Int {
        if (waiting.isEmpty() && current == null) { total = 0; done = 0; failed = 0; cancelled = false }
        uris.zip(names).forEach { (u, n) -> waiting.addLast(QueuedUpload(nextId++, u, n, folder)); total++ }
        return uris.size
    }

    /** The next file to send, or null when the batch is finished or was cancelled. */
    @Synchronized
    fun next(): QueuedUpload? {
        if (cancelled) { drop(); return null }
        val item = waiting.removeFirstOrNull() ?: return null
        current = item; percent = 0
        return item
    }

    @Synchronized fun progress(percent: Int) { this.percent = percent.coerceIn(0, 100) }

    @Synchronized
    fun finish(ok: Boolean) {
        if (current == null) return
        if (ok) done++ else failed++
        current = null; percent = 0
    }

    /** Stop after the file in flight: the worker checks [isCancelled] between requests. */
    @Synchronized fun cancel() { cancelled = true; drop() }

    @Synchronized fun isCancelled(): Boolean = cancelled

    @Synchronized
    fun state(): UploadState = UploadState(
        total, done, failed, current?.name.orEmpty(), percent,
        active = current != null || waiting.isNotEmpty(),
    )

    // files that will never be sent count as failed, so the final tally adds up
    private fun drop() { failed += waiting.size; waiting.clear() }

    /** The state as the JSON the page's rcNativeUpload hook takes. */
    fun json(): String {
        val s = state()
        return """{"total":${s.total},"done":${s.done},"failed":${s.failed},"current":${DownloadLogic.jsString(s.current)},"percent":${s.percent},"active":${s.active}}"""
    }
}

// URLEncoder writes a space as '+', which a path reads as a plus, so spell it %20
private fun enc(s: String): String = URLEncoder.encode(s, "UTF-8").replace("+", "%20")

/** The PUT target for [name] in [folder]: every path segment encoded on its own, so a
 *  folder called "a b" or a name with "#" or "?" in it cannot change where the file lands. */
internal fun uploadUrl(base: String, folder: String, name: String, token: String): String {
    val dir = folder.split('/').filter { it.isNotEmpty() }.joinToString("") { "/" + enc(it) }
    return "$base/files$dir/${enc(name)}?token=$token"
}

/** The share-relative folder the files page is showing, from its URL ("" for the top). The
 *  picker's files go there, as they do when the page uploads them itself. */
internal fun folderFromPageUrl(url: String?): String {
    val path = url.orEmpty().substringBefore('#').substringBefore('?')
        .substringAfter("://").substringAfter('/', "")
    if (path != "files" && !path.startsWith("files/")) return ""
    return path.removePrefix("files").split('/').filter { it.isNotEmpty() }
        .map { URLDecoder.decode(it.replace("+", "%2B"), "UTF-8") }.filter { it != "." && it != ".." }.joinToString("/")
}
