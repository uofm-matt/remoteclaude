package com.matt.rclauncher

import java.security.MessageDigest
import java.security.SecureRandom
import java.util.Base64
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

/** The computer this phone talks to, and the device token it shows there. */
internal data class Pairing(val server: HttpUrl, val token: String) {
    init {
        require(server.isHttps) { "the token must not go over plain HTTP" }
    }

    /** The server as [serverUrl] reads it back: with its port, also when that is 443. */
    val address get() = "https://${if (':' in server.host) "[${server.host}]" else server.host}:${server.port}"

    override fun toString() = address  // never the token, which would end up in a log
}

private const val DEFAULT_PORT = 8788
private val ADDRESS = Regex("""https://(\[[0-9a-f:.]+]|[^\[\]/\\?#@:\s]+)(?::(\d+))?/?""", RegexOption.IGNORE_CASE)

/**
 * The server a person meant by [text]: `https://box.local:8788`, or just `box.local`. Only
 * HTTPS, because the token would be readable on the way over anything else. Null for anything
 * more than a host and a port, which is a sign of a wrong paste.
 */
internal fun serverUrl(text: String): HttpUrl? {
    val typed = text.trim().let { if ("://" in it) it else "https://$it" }
    val (host, port) = ADDRESS.matchEntire(typed)?.destructured ?: return null
    return "https://$host:${port.ifEmpty { DEFAULT_PORT }}".toHttpUrlOrNull()
}

private fun base64(bytes: ByteArray) = Base64.getUrlEncoder().withoutPadding().encodeToString(bytes)
private fun sha256(bytes: ByteArray): ByteArray = MessageDigest.getInstance("SHA-256").digest(bytes)
private fun hex(bytes: ByteArray) = bytes.joinToString("") { "%02x".format(it) }

/** A token of this phone's own making, for a computer to turn on. */
internal fun newDeviceToken(): String = "rcd_" + base64(ByteArray(32).also(SecureRandom()::nextBytes))

/** What Google signs along with who it was, so that the answer is good for this token at the
 *  computer with this certificate (DER) and nowhere else. api/v1.yaml says how, at startPairing. */
internal fun pairingNonce(certificate: ByteArray, challenge: String, token: String): String =
    base64(sha256("${hex(sha256(certificate))}\n$challenge\n${hex(sha256(token.toByteArray()))}".toByteArray()))

/** A device token as `rcgo token new` prints it, or null when [text] holds none. */
internal fun deviceToken(text: String): String? =
    text.trim().takeIf { Regex("rcd_[A-Za-z0-9_-]{20,196}").matches(it) }
