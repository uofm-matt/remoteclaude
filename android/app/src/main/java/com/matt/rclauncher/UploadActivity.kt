package com.matt.rclauncher

import android.app.Activity
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.widget.Toast

/**
 * Share target. Send file(s) to "Remote Control" from any app and they go to the top of
 * ~/rc-share. It has no screen of its own: it hands the files to UploadService, which keeps
 * sending (with a progress notification) while the user goes back to what they were doing.
 */
class UploadActivity : Activity() {

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val uris = uris(intent)
        if (uris.isEmpty()) {
            Toast.makeText(this, "no file found in the share", Toast.LENGTH_LONG).show()
        } else {
            UploadService.enqueue(this, uris, "")
            Toast.makeText(this, "Uploading in the background", Toast.LENGTH_SHORT).show()
        }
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
        if (out.isEmpty()) i.clipData?.let { c ->
            for (k in 0 until c.itemCount) c.getItemAt(k).uri?.let(out::add)
        }
        return out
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
