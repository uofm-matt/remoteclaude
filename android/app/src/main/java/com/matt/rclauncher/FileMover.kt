package com.matt.rclauncher

import android.content.ContentValues
import android.content.Context
import android.content.res.AssetFileDescriptor
import android.net.Uri
import android.os.ParcelFileDescriptor
import android.provider.MediaStore
import android.provider.OpenableColumns
import android.system.ErrnoException
import android.system.Os
import android.system.OsConstants
import android.util.Log
import android.webkit.MimeTypeMap
import java.io.File
import java.io.IOException
import java.io.InputStream
import kotlinx.coroutines.Job
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.job
import okhttp3.ResponseBody

/** Moves one file at a time between the phone and the share. Bytes stream, so size is no matter. */
internal class FileMover(
    private val context: Context,
    private val server: Server,
    private val progress: (Int) -> Unit,
) {
    private val resolver = context.contentResolver

    suspend fun upload(file: Transfer.Up) = open(Uri.parse(file.uri)).use { from ->
        // Every try reads this one descriptor: the app behind it may open another file next time.
        val state = state(from)
        if (state == null) sendCopy(file, from)
        else {
            val size = from.length
            send(file, size) { Part(from, size, state) }
        }
    }

    /**
     * v1 wants the size first, so a stream goes by way of a copy.
     *
     * shortcut: an app that opens its file and never writes holds the queue until a cancel. One
     * that fetches it from the cloud first can take minutes, so there is no limit that fits both.
     */
    private suspend fun sendCopy(file: Transfer.Up, stream: AssetFileDescriptor) {
        val copy = onPhone { File.createTempFile("upload", null, copies(context).apply { mkdirs() }) }
        var size = 0L
        try {
            // not stream.createInputStream(), which stops at the declared size without a word
            ParcelFileDescriptor.AutoCloseInputStream(stream.parcelFileDescriptor).use { from ->
                onPhone { skipFully(from, stream.startOffset) }
                copy.outputStream().use { to ->
                    val buffer = ByteArray(1 shl 16)
                    while (true) {
                        currentCoroutineContext().ensureActive()
                        val n = onPhone { from.read(buffer) }
                        if (n < 0) break
                        onPhone { to.write(buffer, 0, n) }
                        size += n
                    }
                }
            }
            val said = stream.declaredLength
            if (said >= 0 && said != size) throw PhoneProblem("The other app sent $size bytes and had said $said")
            send(file, size, copy::inputStream)
        } finally {
            copy.delete()
        }
    }

    private suspend fun send(file: Transfer.Up, size: Long, open: () -> InputStream) {
        if (size == 0L) throw PhoneProblem("The file is empty")
        val target = UploadTarget(join(file.folder, file.name), size, file.key)
        sendUntilStored(
            state = { server.uploadState(target) },
            send = { offset ->
                onPhone(open).use { input ->
                    onPhone { skipFully(input, offset) }
                    server.sendUpload(target, offset) { sink ->
                        val source = PhoneStream(input)
                        copyExactly(source, size - offset, { bytes, n -> sink.write(bytes, 0, n) }) { sent ->
                            progress(percent(offset + sent, size))
                        }
                    }
                }
            },
            pause = { delay(retryPauseMs(it)) },
        )
    }

    /**
     * The content URI it was saved under. A file that did not arrive whole leaves nothing.
     *
     * shortcut: every try starts at the first byte, so a large file over a connection that drops
     * [MAX_TRIES] times never arrives; ask for the rest with a Range when that happens.
     */
    suspend fun download(file: Transfer.Down): Uri {
        for (tries in 1..<MAX_TRIES) {
            try {
                return save(file)
            } catch (e: ServerProblem) {
                if (!e.mayPass) throw e
                Log.w(TAG, "download starts again", e)
            }
            delay(retryPauseMs(tries))
        }
        return save(file)
    }

    private suspend fun save(file: Transfer.Down): Uri {
        val job = currentCoroutineContext().job
        return server.download(file.path) { answer -> save(file, answer.body, job) }
    }

    private fun save(file: Transfer.Down, body: ResponseBody, job: Job): Uri {
        val size = body.contentLength()
        if (size < 0) throw ServerProblem(200, "The server did not say how long the file is")  // so a cut would not show
        val values = ContentValues().apply {
            put(MediaStore.Downloads.DISPLAY_NAME, file.name)
            put(MediaStore.Downloads.MIME_TYPE, mimeType(file.name))
            put(MediaStore.Downloads.IS_PENDING, 1)
        }
        val uri = onPhone { resolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values) }
            ?: throw PhoneProblem("The phone's Downloads cannot be written")
        var whole = false
        try {
            val out = onPhone { resolver.openOutputStream(uri) } ?: throw PhoneProblem("The phone's Downloads cannot be written")
            out.use {
                val source = body.byteStream()
                val buffer = ByteArray(1 shl 16)
                var got = 0L
                while (true) {
                    val n = source.read(buffer)  // throws when the connection ends before the size
                    if (n < 0) break
                    onPhone { out.write(buffer, 0, n) }
                    got += n
                    if (size > 0) progress(percent(got, size))
                }
                onPhone { out.close() }  // here, where a disk that filled up is not taken for a lost connection
            }
            job.ensureActive()  // the disk may have held this up until after a cancel
            val shown = onPhone { resolver.update(uri, ContentValues().apply { put(MediaStore.Downloads.IS_PENDING, 0) }, null, null) }
            if (shown != 1) throw PhoneProblem("The phone's Downloads lost the file")
            whole = true
            return uri
        } finally {
            if (!whole) discard(uri)
        }
    }

    private fun discard(uri: Uri) {
        try {
            resolver.delete(uri, null, null)
        } catch (e: RuntimeException) {  // the transfer has failed already, and that is what to report
            Log.w(TAG, "a partial download stays behind", e)
        }
    }

    private fun open(uri: Uri): AssetFileDescriptor =
        onPhone { resolver.openAssetFileDescriptor(uri, "r") } ?: throw PhoneProblem("The file cannot be opened")

    /** How the open file itself is now, or null for a stream. The provider's own table can be old
     *  or wrong, and a size that is too small would cut the file short. */
    private fun state(file: AssetFileDescriptor): FileState? = onPhone {
        val stat = Os.fstat(file.fileDescriptor)
        // a pipe can have a length too, but is gone once it is read
        if (file.length < 0 || !OsConstants.S_ISREG(stat.st_mode)) null
        else FileState(stat.st_size, stat.st_mtim.tv_sec, stat.st_mtim.tv_nsec)
    }

    private data class FileState(val size: Long, val second: Long, val nanos: Long)

    /** The [size] bytes that [file] stands for, as long as it is still in the [state] it was measured
     *  in. It looks at the start and again at the end, which copyExactly reaches before it sends
     *  the byte that makes the server store them. */
    private inner class Part(private val file: AssetFileDescriptor, private val size: Long, private val state: FileState) : InputStream() {
        private var at = 0L

        init { check() }

        private fun check() {
            if (state(file) != state) throw PhoneProblem("The file changed while it was being sent")
        }

        override fun read(b: ByteArray, off: Int, len: Int): Int {
            val n = Os.pread(file.fileDescriptor, b, off, minOf(len.toLong(), size - at).toInt(), file.startOffset + at)
            if (n == 0) check()
            at += n
            return if (n == 0) -1 else n
        }

        override fun read(): Int {
            val one = ByteArray(1)
            return if (read(one, 0, 1) < 0) -1 else one[0].toInt() and 0xff
        }

        override fun skip(n: Long): Long = minOf(n, size - at).also { at += it }
    }

    companion object {
        private const val TAG = "rc-transfer"

        /** Copies of streams on their way. One that is left here belongs to a process that ended. */
        fun copies(context: Context) = File(context.cacheDir, "uploads")

        /** What the sending app calls the file. It owns the provider behind this, and may be gone. */
        fun displayName(context: Context, uri: Uri): String {
            val name = try {
                context.contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use {
                    if (it.columnCount > 0 && it.moveToFirst()) it.getString(0) else null
                }
            } catch (e: RuntimeException) {  // whatever the other app's provider throws
                Log.w(TAG, "no name", e)
                null
            }
            return safeName(name ?: uri.lastPathSegment)
        }

        private fun percent(part: Long, whole: Long) = (part * 100.0 / whole).toInt()

        fun mimeType(name: String): String =
            MimeTypeMap.getSingleton().getMimeTypeFromExtension(name.substringAfterLast('.', "").lowercase())
                ?: "application/octet-stream"
    }
}

/** Runs [work] on the phone's own files, whose failures are not the server's. */
private inline fun <T> onPhone(work: () -> T): T = try {
    work()
} catch (e: IOException) {
    throw e as? PhoneProblem ?: PhoneProblem("The phone's file failed: ${e.message}", e)
} catch (e: ErrnoException) {
    throw PhoneProblem("The phone's file failed: ${e.message}", e)
} catch (e: SecurityException) {  // the sending app took the permission back
    throw PhoneProblem("The file may no longer be read", e)
} catch (e: RuntimeException) {  // another app's provider can throw anything
    throw PhoneProblem("The phone's file failed: ${e.message ?: e.javaClass.simpleName}", e)
}

/** Reads of the phone's file while a request is being written, so that they fail as its own. */
private class PhoneStream(private val file: InputStream) : InputStream() {
    override fun read(): Int = onPhone { file.read() }
    override fun read(b: ByteArray, off: Int, len: Int): Int = onPhone { file.read(b, off, len) }
}
