package com.matt.rclauncher

import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

/** The computer this phone talks to, and the device token it shows there. */
internal data class Pairing(val server: HttpUrl, val token: String)

private const val DEFAULT_PORT = 8788

/**
 * The server a person meant by [text]: `https://box.local:8788`, or just `box.local`. Only
 * HTTPS, because the token would be readable on the way over anything else. Null when it is
 * neither, or names a path or a user, which is a sign of a wrong paste.
 */
internal fun serverUrl(text: String): HttpUrl? {
    val typed = text.trim().trimEnd('/')
    val full = if ("://" in typed) typed else "https://$typed"
    if (!full.startsWith("https://", ignoreCase = true)) return null
    val url = full.toHttpUrlOrNull() ?: return null
    if (url.encodedPath != "/" || url.query != null || url.username.isNotEmpty()) return null
    val portGiven = Regex(":\\d+$").containsMatchIn(full)
    return if (portGiven) url else url.newBuilder().port(DEFAULT_PORT).build()
}

/** A device token as `rcgo token new` prints it, or null when [text] holds none. */
internal fun deviceToken(text: String): String? =
    text.trim().takeIf { Regex("rcd_[A-Za-z0-9_-]{20,196}").matches(it) }
