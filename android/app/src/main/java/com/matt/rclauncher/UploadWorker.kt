package com.matt.rclauncher

import android.content.Context
import android.net.Uri
import android.provider.DocumentsContract
import android.provider.OpenableColumns
import android.util.Log
import java.net.HttpURLConnection

/**
 * The I/O half of an upload: sends one queued file to the launcher with the resume policy in
 * UploadLogic.kt. It owns no screen, so the foreground service can run it with the app out of
 * sight. Streams straight from the content URI, so a large video never buffers in memory.
 */
internal class UploadWorker(
    private val context: Context,
    private val queue: UploadQueue,
    private val onProgress: () -> Unit,
) {
    // (base, token) parsed from the URL MainActivity persisted on paste. No token is baked
    // into CI APKs (public repo, world-downloadable artifacts), so the pasted credential is
    // the only source, and it also carries the right host if it differs from RC_HOST.
    private val creds: Pair<String, String>? =
        context.getSharedPreferences("rc", Context.MODE_PRIVATE).getString("url", null)?.let {
            val u = Uri.parse(it)
            val t = u.getQueryParameter("token")
            if (t.isNullOrEmpty() || u.scheme == null) null else "${u.scheme}://${u.authority}" to t
        }

    val hasCredentials: Boolean get() = creds != null

    fun upload(item: QueuedUpload): Boolean {
        val uri = Uri.parse(item.uri)
        val total = fileSize(uri)
        if (total < 0) return unknownSize(uri, item)  // can't resume without a size
        if (total == 0L) return false  // the server 400s zero-byte PUTs; don't fake success
        val rid = "$total-${lastModified(uri)}"  // keys the resume so a stale same-name partial isn't merged onto
        // one writer per file in this process: a second share of the same file while the
        // first is sending would interleave on one server temp and finish with a gap
        val key = "${item.folder}/${item.name}|$rid"
        if (!active.claim(key)) return false
        try {
            return resumeUpload(
                total,
                probe = { serverHave(item, rid) },
                send = { off -> putFrom(uri, item, off, total, rid) },
                onRetry = { Thread.sleep(1500) },
                cancelled = { queue.isCancelled() },
            )
        } finally {
            active.release(key)
        }
    }

    private fun unknownSize(uri: Uri, item: QueuedUpload): Boolean {
        repeat(4) { a ->
            if (queue.isCancelled()) return false
            if (a > 0) Thread.sleep(1500)
            if (putWhole(uri, item)) return true
        }
        return false
    }

    private fun serverHave(item: QueuedUpload, rid: String): Long = try {
        val c = (url(item).openConnection() as HttpURLConnection).apply {
            requestMethod = "HEAD"; connectTimeout = 15000
            setRequestProperty("X-Rc-Id", rid)
        }
        val h = haveFromResponse(c.responseCode, c.getHeaderField("X-Rc-Have"))
        c.disconnect(); h
    } catch (e: Exception) { Log.w(TAG, "HEAD probe failed", e); -1L }  // unknown, NOT "0 bytes"

    private fun putFrom(uri: Uri, item: QueuedUpload, offset: Long, total: Long, rid: String): Boolean = try {
        queue.progress((offset * 100 / total).toInt()); onProgress()
        val conn = (url(item).openConnection() as HttpURLConnection).apply {
            requestMethod = "PUT"; doOutput = true; connectTimeout = 15000
            setRequestProperty("X-Rc-Offset", offset.toString())
            setRequestProperty("X-Rc-Total", total.toString())
            setRequestProperty("X-Rc-Id", rid)
            setFixedLengthStreamingMode(total - offset)
        }
        context.contentResolver.openInputStream(uri)!!.use { input ->
            skipFully(input, offset)
            conn.outputStream.use { out ->
                val buf = ByteArray(65536); var sent = offset; var last = (offset * 100 / total).toInt(); var n: Int
                while (input.read(buf).also { n = it } >= 0) {
                    if (queue.isCancelled()) throw java.io.IOException("cancelled")  // the partial is kept
                    out.write(buf, 0, n); sent += n
                    val pct = (sent * 100 / total).toInt()
                    if (pct != last) { last = pct; queue.progress(pct); onProgress() }
                }
            }
        }
        // finalized only when the server says so: a 200 can be a partial write ({"done":false})
        val code = conn.responseCode
        isDone(code, conn.inputStream.use { it.readBytes().decodeToString() })
    } catch (e: Exception) { Log.w(TAG, "PUT failed", e); false }

    private fun putWhole(uri: Uri, item: QueuedUpload): Boolean = try {
        val bytes = context.contentResolver.openInputStream(uri)!!.use { it.readBytes() }
        val conn = (url(item).openConnection() as HttpURLConnection).apply {
            requestMethod = "PUT"; doOutput = true; connectTimeout = 15000
            setFixedLengthStreamingMode(bytes.size)
        }
        conn.outputStream.use { it.write(bytes) }
        val code = conn.responseCode
        isDone(code, conn.inputStream.use { it.readBytes().decodeToString() })
    } catch (e: Exception) { Log.w(TAG, "PUT(whole) failed", e); false }

    private fun url(item: QueuedUpload) =
        creds!!.let { (base, token) -> java.net.URL(uploadUrl(base, item.folder, item.name, token)) }

    // The sending app owns the provider behind these queries: it can revoke the grant or die
    // mid-batch, and the query then throws. Each falls back instead of raising.
    fun displayName(uri: Uri): String {
        val shown: String? = try {
            context.contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use {
                if (it.moveToFirst() && !it.isNull(0)) it.getString(0) else null
            }
        } catch (e: Exception) { Log.w(TAG, "name query failed", e); null }
        return safeName(shown ?: uri.lastPathSegment)
    }

    private fun fileSize(uri: Uri): Long = try {
        context.contentResolver.query(uri, arrayOf(OpenableColumns.SIZE), null, null, null)?.use {
            if (it.moveToFirst() && !it.isNull(0)) it.getLong(0) else -1L
        } ?: -1L
    } catch (e: Exception) { Log.w(TAG, "size query failed", e); -1L }

    private fun lastModified(uri: Uri): Long = try {
        context.contentResolver.query(
            uri, arrayOf(DocumentsContract.Document.COLUMN_LAST_MODIFIED), null, null, null,
        )?.use { if (it.moveToFirst() && !it.isNull(0)) it.getLong(0) else 0L } ?: 0L
    } catch (e: Exception) { 0L }

    private companion object {
        const val TAG = "rc-upload"
        val active = ActiveUploads()  // process-wide, so two batches see each other
    }
}
