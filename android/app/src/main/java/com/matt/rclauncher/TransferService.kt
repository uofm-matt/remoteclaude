package com.matt.rclauncher

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.ClipData
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.Uri
import android.os.IBinder
import android.os.PowerManager
import android.util.Log
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.MainScope
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.cancel
import kotlinx.coroutines.cancelChildren
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.drop
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.flow.updateAndGet
import kotlinx.coroutines.job
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull

/**
 * Moves the queued files with the app out of sight. A foreground service, so Android keeps the
 * process alive while the user switches apps or the screen locks, with a progress notification
 * that has a Cancel action. The files screen and the share sheet both feed it.
 *
 * The queue is changed on the main thread only, as onStartCommand is, so a file that is queued
 * while the last one ends is either taken or starts the work again. Whatever asks another app
 * for something runs on a thread that a cancel can leave behind, because that app may never answer.
 *
 * shortcut: one file at a time, so a small download waits for a large upload; give each
 * direction its own queue when that gets in the way.
 */
class TransferService : Service() {
    private val scope: CoroutineScope = MainScope()
    private val takes = CoroutineScope(scope.coroutineContext + SupervisorJob(scope.coroutineContext.job))
    private var taking: Job? = null  // the newest of [takes], which waits for the ones before it
    private var work: Job? = null
    private var moving: Job? = null
    private var newest = 0
    private lateinit var notes: NotificationManager
    private lateinit var awake: PowerManager.WakeLock

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        notes = getSystemService(NotificationManager::class.java)
        notes.createNotificationChannel(NotificationChannel(CHANNEL, "Transfers", NotificationManager.IMPORTANCE_LOW))
        awake = getSystemService(PowerManager::class.java).newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "rc:transfer")
        awake.setReferenceCounted(false)
        FileMover.copies(this).deleteRecursively()
        // files queued for one computer must not go to the next
        scope.launch(start = CoroutineStart.UNDISPATCHED) { server.drop(1).collect { giveUp() } }
    }

    private val server get() = (application as RcApp).server

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        newest = startId
        // a service started for foreground use has to say so at once, whatever the intent holds
        startForeground(PROGRESS, progress(Transfers.batch.value), ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
        if (intent?.action == CANCEL) giveUp() else take(intent)
        if (work?.isActive != true) work = scope.launch { workOff() }
        return START_NOT_STICKY
    }

    override fun onDestroy() {
        scope.cancel()
        awake.release()
        super.onDestroy()
    }

    // not called cancel: in a coroutine that name is the coroutine's own
    private fun giveUp() {
        takes.coroutineContext.cancelChildren()
        Transfers.batch.update(Batch::drop)
        moving?.cancel()
    }

    private fun take(intent: Intent?) {
        val from = server.value ?: return
        val before = taking
        taking = takes.launch {
            before?.join()
            // an app that does not even answer this would hide the file, and with it the cancel button
            val files = withTimeoutOrNull(NAMES_MS) { apart { files(intent) { FileMover.displayName(this@TransferService, it) } } }
                ?: files(intent) { safeName(it.lastPathSegment) }
            if (server.value === from) Transfers.batch.update { it.add(files) }
        }
    }

    private fun files(intent: Intent?, name: (Uri) -> String): List<Transfer> {
        intent?.getStringExtra(DOWNLOAD)?.let { return listOf(Transfer.Down(it)) }
        val folder = intent?.getStringExtra(FOLDER).orEmpty()
        return intent?.clipData.uris().map { Transfer.Up(it.toString(), name(it), folder) }
    }

    /** Runs [work] on another thread. A cancel does not wait for it to notice. */
    private suspend fun <T> apart(work: suspend () -> T): T {
        val result = scope.async(Dispatchers.IO) { work() }
        try {
            return result.await()
        } finally {
            result.cancel()
        }
    }

    /** The next file, or null when none waits and no start is still looking up its files' names. */
    private suspend fun nextFile(): Transfer? {
        while (true) {
            Transfers.batch.updateAndGet(Batch::next).current?.let { return it }
            val naming = taking?.takeIf { it.isActive } ?: return null
            naming.join()
        }
    }

    private suspend fun workOff() {
        val shown = scope.launch {
            Transfers.batch.collect {
                notes.notify(PROGRESS, progress(it))
                delay(NOTIFY_MS)  // Android drops updates that come faster than it likes
            }
        }
        var worked = false  // a late cancel starts the service with nothing to do
        while (true) {
            val file = nextFile() ?: break
            worked = true
            awake.acquire(WAKE_MS)
            val to = server.value
            val move = scope.async { apart { move(file, to) } }  // waiting for apart's own job would wait for a stuck app
            moving = move
            val outcome = try {
                move.await()
            } catch (e: CancellationException) {
                currentCoroutineContext().ensureActive()  // the service itself is going
                Outcome(file, CANCELLED)
            }
            Transfers.batch.update { it.finish(outcome) }
            Transfers.outcomes.tryEmit(outcome)
        }
        shown.cancel()
        awake.release()
        stopForeground(STOP_FOREGROUND_REMOVE)
        if (worked) notes.notify(SUMMARY, summary(Transfers.batch.value))
        stopSelf(newest)  // not when another start is on its way: that one still has files
    }

    private suspend fun move(file: Transfer, to: Server?): Outcome {
        if (to == null) return Outcome(file, "This phone is not paired")
        val mover = FileMover(this, to) { percent ->
            Transfers.batch.update { if (it.current === file) it.progress(percent) else it }
        }
        return try {
            when (file) {
                is Transfer.Up -> { mover.upload(file); Outcome(file) }
                is Transfer.Down -> Outcome(file, saved = mover.download(file).toString())
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {  // one file's end: whatever it was, the next one still goes
            Log.w("rc-transfer", "failed", e)
            Outcome(file, e.message ?: e.javaClass.simpleName)
        }
    }

    private fun progress(batch: Batch): Notification {
        val stop = PendingIntent.getService(
            this, 0, Intent(this, TransferService::class.java).setAction(CANCEL), PendingIntent.FLAG_IMMUTABLE,
        )
        val up = batch.current !is Transfer.Down
        return Notification.Builder(this, CHANNEL)
            .setSmallIcon(if (up) android.R.drawable.stat_sys_upload else android.R.drawable.stat_sys_download)
            .setContentTitle(if (up) "Uploading ${batch.place}" else "Downloading ${batch.place}")
            .setContentText(batch.current?.name)
            .setProgress(100, batch.percent, batch.current == null)
            .setOngoing(true).setOnlyAlertOnce(true)
            .setContentIntent(openApp())
            .addAction(Notification.Action.Builder(null, "Cancel", stop).build())
            .build()
    }

    private fun summary(batch: Batch): Notification {
        val single = batch.ended.singleOrNull()
        val failed = batch.failed.lastOrNull()
        val title = when {
            single == null && failed == null -> "${batch.moved.size} files moved"
            single == null -> "${batch.moved.size} files moved, ${batch.failed.size} failed"
            single.problem != null -> "${single.transfer.name} failed"
            single.saved != null -> "${single.transfer.name} is in Downloads"
            else -> "${single.transfer.name} is in the share"
        }
        val open = single?.saved?.let {
            PendingIntent.getActivity(this, 2, viewIntent(it, single.transfer.name), PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        }
        return Notification.Builder(this, CHANNEL)
            .setSmallIcon(android.R.drawable.stat_sys_upload_done)
            .setContentTitle(title)
            .setContentText(failed?.let { if (single == null) "${it.transfer.name}: ${it.problem}" else it.problem })
            .setAutoCancel(true)
            .setContentIntent(open ?: openApp())
            .build()
    }

    private fun openApp() = PendingIntent.getActivity(
        this, 1, Intent(this, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP), PendingIntent.FLAG_IMMUTABLE,
    )

    companion object {
        private const val CHANNEL = "uploads"  // the name it had when it only sent; a phone keeps its settings by it
        private const val PROGRESS = 7
        private const val SUMMARY = 8
        private const val NOTIFY_MS = 500L
        private const val NAMES_MS = 15_000L
        private const val WAKE_MS = 6 * 60 * 60 * 1000L  // for one file; a stuck one must not hold the phone awake for good
        private const val CANCEL = "com.matt.rclauncher.CANCEL_TRANSFERS"
        private const val FOLDER = "folder"
        private const val DOWNLOAD = "download"

        /** Queues [uris] for [folder] of the share. The grant on the ClipData is what lets the
         *  service read them after the sender's screen is gone. False when this app may not read
         *  them, or when they are gone. */
        fun upload(context: Context, uris: List<Uri>, folder: String): Boolean {
            if (uris.isEmpty()) return true
            val clip = ClipData.newRawUri("files", uris.first())
            uris.drop(1).forEach { clip.addItem(ClipData.Item(it)) }
            val intent = Intent(context, TransferService::class.java)
                .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                .putExtra(FOLDER, folder)
            intent.clipData = clip
            return try {
                context.startForegroundService(intent)
                true
            } catch (e: SecurityException) {  // Android checks the grant before it starts anything
                Log.w("rc-transfer", "not readable", e)
                false
            }
        }

        fun download(context: Context, path: String) {
            context.startForegroundService(Intent(context, TransferService::class.java).putExtra(DOWNLOAD, path))
        }

        fun cancel(context: Context) {
            context.startForegroundService(Intent(context, TransferService::class.java).setAction(CANCEL))
        }
    }
}

internal fun ClipData?.uris(): List<Uri> = this?.let { c -> (0 until c.itemCount).mapNotNull { c.getItemAt(it).uri } }.orEmpty()

/** Opens a file this app saved, with whatever the phone has for it. */
internal fun viewIntent(saved: String, name: String): Intent =
    Intent(Intent.ACTION_VIEW).setDataAndType(Uri.parse(saved), FileMover.mimeType(name))
        .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
