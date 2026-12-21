package com.matt.rclauncher

/** The pure half of download confirmation: the JS the app runs in the page when
 *  DownloadManager finishes. Guarded so a page without the hook (an older launcher) is a
 *  no-op, and the name is escaped as a JS string literal — a file called `"</script>` must
 *  not break the call. Kept free of Android classes so it is unit-testable on the JVM. */
object DownloadLogic {
    fun doneScript(name: String, ok: Boolean): String =
        "window.rcDownloadDone&&rcDownloadDone(${jsString(name)},$ok)"

    /** DownloadManager takes http and https only and throws on anything else, such as the
     *  blob: link the files page builds for a browser. */
    fun isHttp(url: String): Boolean =
        url.startsWith("http://", ignoreCase = true) || url.startsWith("https://", ignoreCase = true)

    /** The file's own name, from the last path segment of its URL. The share serves a file at
     *  its name, so this is exact, where guessing from the Content-Type renames a .tar.gz to
     *  .tar and a .gz to .bin. Null when the URL has no usable last segment. */
    fun nameFromUrl(url: String): String? {
        val raw = url.substringBefore('#').substringBefore('?').substringAfterLast('/')
        val name = try {
            java.net.URLDecoder.decode(raw.replace("+", "%2B"), "UTF-8")
        } catch (e: IllegalArgumentException) {
            return null
        }
        return name.takeUnless { it.isBlank() || it == "." || it == ".." || '/' in it }
    }

    /** Statuses that mean the token or the address is wrong, which is what the app's own
     *  "can't reach" page (with its token prompt) is for. A 404 or 500 keeps the page the
     *  server sent. */
    fun needsToken(status: Int): Boolean = status == 401 || status == 403

    fun jsString(s: String): String {
        val b = StringBuilder("\"")
        for (ch in s) {
            when (ch) {
                '\\' -> b.append("\\\\")
                '"' -> b.append("\\\"")
                '\n' -> b.append("\\n")
                '\r' -> b.append("\\r")
                '<', '>', '&', '\u2028', '\u2029' -> b.append("\\u%04x".format(ch.code))
                else -> if (ch.code < 0x20 || ch.code == 0x7f) b.append("\\u%04x".format(ch.code)) else b.append(ch)
            }
        }
        return b.append("\"").toString()
    }
}
