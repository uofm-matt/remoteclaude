package com.matt.rclauncher

import android.app.Activity
import android.content.ContentResolver
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.widget.Toast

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

    // Find the shared file however the sending app delivered it: EXTRA_STREAM (single or
    // list) or ClipData. Uses the type-safe parcelable API on 33+ where the old overload
    // can return null.
    private fun uris(i: Intent): List<Uri> {
        val out = ArrayList<Uri>()
        when (i.action) {
            Intent.ACTION_SEND -> stream(i)?.let(out::add)
            Intent.ACTION_SEND_MULTIPLE -> out.addAll(streams(i))
        }
        if (out.isEmpty()) out.addAll(i.clipData.uris())
        // a file: address would be opened with this app's own rights, its private files included
        return out.filter { it.scheme == ContentResolver.SCHEME_CONTENT }
    }

    // pre-33 (Tiramisu) has no typed getParcelableExtra overload; the untyped one is the
    // only option there, hence the suppressed deprecation on the else branch.
    private fun stream(i: Intent): Uri? =
        if (Build.VERSION.SDK_INT >= 33) i.getParcelableExtra(Intent.EXTRA_STREAM, Uri::class.java)
        else @Suppress("DEPRECATION") i.getParcelableExtra(Intent.EXTRA_STREAM)

    // same pre-33 reason as stream(): no typed getParcelableArrayListExtra before Tiramisu.
    private fun streams(i: Intent): List<Uri> =
        if (Build.VERSION.SDK_INT >= 33)
            i.getParcelableArrayListExtra(Intent.EXTRA_STREAM, Uri::class.java).orEmpty()
        else @Suppress("DEPRECATION") i.getParcelableArrayListExtra<Uri>(Intent.EXTRA_STREAM).orEmpty()
}
