package com.matt.rclauncher

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.Uri
import android.os.IBinder
import android.util.Log
import kotlin.concurrent.thread

/**
 * Sends the queued files with the app out of sight. A foreground service, so Android keeps
 * the process alive while the user switches apps or the screen locks, with a progress
 * notification that has a Cancel action. Both entry points feed it: the files page's picker
 * (MainActivity) and the share sheet (UploadActivity).
 */
class UploadService : Service() {

    private val lock = Object()
    private var running = false
    private lateinit var notes: NotificationManager

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        notes = getSystemService(NotificationManager::class.java)
        notes.createNotificationChannel(
            NotificationChannel(CHANNEL, "Uploads", NotificationManager.IMPORTANCE_LOW),
        )
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        // a service started for foreground use must call startForeground promptly, even when
        // the intent turns out to carry nothing
        startForeground(NOTIFICATION, notification(queue.state()), ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
        if (intent?.action == ACTION_CANCEL) {
            queue.cancel()
            return START_NOT_STICKY
        }
        val worker = UploadWorker(this, queue) { update() }
        if (!worker.hasCredentials) {
            Toast("no token: open Remote Control once and paste it")
            stopForeground(STOP_FOREGROUND_REMOVE); stopSelf(); return START_NOT_STICKY
        }
        val uris = intent?.clipData?.let { c -> (0 until c.itemCount).mapNotNull { c.getItemAt(it).uri } }.orEmpty()
        queue.add(uris.map(Uri::toString), uris.map(worker::displayName), intent?.getStringExtra(EXTRA_FOLDER).orEmpty())
        synchronized(lock) {
            if (!running) { running = true; thread { drain(worker) } }
        }
        return START_NOT_STICKY
    }

    private fun drain(worker: UploadWorker) {
        try {
            while (true) {
                val item = synchronized(lock) {
                    queue.next() ?: run { running = false; null }
                } ?: break
                val ok = try { worker.upload(item) } catch (e: Exception) { Log.w(TAG, "upload failed", e); false }
                queue.finish(ok)
                update()
            }
        } finally {
            synchronized(lock) { running = false }
            val s = queue.state()
            stopForeground(STOP_FOREGROUND_REMOVE)
            notes.notify(NOTIFICATION + 1, summary(s))
            stopSelf()
        }
    }

    private fun update() = notes.notify(NOTIFICATION, notification(queue.state()))

    private fun notification(s: UploadState): Notification {
        val cancel = PendingIntent.getService(
            this, 0, Intent(this, UploadService::class.java).setAction(ACTION_CANCEL),
            PendingIntent.FLAG_IMMUTABLE,
        )
        return Notification.Builder(this, CHANNEL)
            .setSmallIcon(android.R.drawable.stat_sys_upload)
            .setContentTitle("Uploading ${s.done + s.failed + 1}/${s.total.coerceAtLeast(1)} to rc-share")
            .setContentText(s.current)
            .setProgress(100, s.percent, s.current.isEmpty())
            .setOngoing(true).setOnlyAlertOnce(true)
            .setContentIntent(openApp())
            .addAction(Notification.Action.Builder(null, "Cancel", cancel).build())
            .build()
    }

    private fun summary(s: UploadState): Notification =
        Notification.Builder(this, CHANNEL)
            .setSmallIcon(android.R.drawable.stat_sys_upload_done)
            .setContentTitle(
                if (s.failed == 0) "Uploaded ${s.done} to rc-share"
                else "Uploaded ${s.done}, ${s.failed} failed",
            )
            .setAutoCancel(true).setContentIntent(openApp())
            .build()

    private fun openApp() = PendingIntent.getActivity(
        this, 1, Intent(this, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP),
        PendingIntent.FLAG_IMMUTABLE,
    )

    @Suppress("FunctionName")
    private fun Toast(m: String) =
        android.os.Handler(mainLooper).post { android.widget.Toast.makeText(this, m, android.widget.Toast.LENGTH_LONG).show() }

    companion object {
        private const val TAG = "rc-upload"
        private const val CHANNEL = "uploads"
        private const val NOTIFICATION = 7
        private const val ACTION_CANCEL = "com.matt.rclauncher.CANCEL_UPLOAD"
        private const val EXTRA_FOLDER = "folder"

        /** The batch, process-wide so a recreated Activity reads the same one the service works. */
        internal val queue = UploadQueue()

        /** Queue [uris] for [folder] and make sure the service is running. The grant on the
         *  ClipData is what lets the service read them after the sender's Activity is gone. */
        fun enqueue(context: Context, uris: List<Uri>, folder: String) {
            if (uris.isEmpty()) return
            val clip = android.content.ClipData.newRawUri("files", uris[0])
            uris.drop(1).forEach { clip.addItem(android.content.ClipData.Item(it)) }
            val intent = Intent(context, UploadService::class.java).apply {
                clipData = clip  // setClipData returns void, so it cannot be chained
                addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                putExtra(EXTRA_FOLDER, folder)
            }
            context.startForegroundService(intent)
        }
    }
}
