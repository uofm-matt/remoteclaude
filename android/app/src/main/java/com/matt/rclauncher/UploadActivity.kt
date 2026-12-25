package com.matt.rclauncher

import android.app.Activity
import android.content.ContentResolver
import android.content.Intent
import android.net.Uri
import android.os.Bundle
import android.widget.Toast
import androidx.core.content.IntentCompat

internal const val NOT_READABLE = "The file is gone, or its app does not let others read it"

/**
 * Share target. Send file(s) to "Remote Control" from any app and they go to the top of
 * ~/rc-share. It has no screen of its own: it hands the files to TransferService, which keeps
 * sending (with a progress notification) while the user goes back to what they were doing.
 */
class UploadActivity : Activity() {

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val uris = uris(intent)
        val message = when {
            uris.isEmpty() -> "no file found in the share"
            (application as RcApp).server.value == null -> "open Remote Control once and pair this phone"
            TransferService.upload(this, uris, "") -> "Uploading in the background"
            else -> NOT_READABLE
        }
        Toast.makeText(this, message, Toast.LENGTH_LONG).show()
        finish()
    }

    // however the sending app delivered them: EXTRA_STREAM (one or a list) or ClipData
    private fun uris(i: Intent): List<Uri> {
        val shared = when (i.action) {
            Intent.ACTION_SEND -> listOfNotNull(IntentCompat.getParcelableExtra(i, Intent.EXTRA_STREAM, Uri::class.java))
            Intent.ACTION_SEND_MULTIPLE -> IntentCompat.getParcelableArrayListExtra(i, Intent.EXTRA_STREAM, Uri::class.java).orEmpty()
            else -> emptyList()
        }
        // a file: address would be opened with this app's own rights, its private files included
        return shared.ifEmpty { i.clipData.uris() }.filter { it.scheme == ContentResolver.SCHEME_CONTENT }
    }
}
