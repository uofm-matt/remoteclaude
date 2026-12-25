package com.matt.rclauncher

import java.security.KeyStore
import javax.net.ssl.SSLContext
import javax.net.ssl.TrustManagerFactory
import javax.net.ssl.X509TrustManager
import okhttp3.OkHttpClient
import org.conscrypt.Conscrypt

/**
 * HTTPS on a phone. The trust comes from Android, which reads res/xml/network_security_config,
 * so a build with the private CA trusts that CA alone. The TLS itself is the Conscrypt in the
 * app: it offers the post-quantum X25519MLKEM768 first, and the one in today's phones does not.
 */
internal fun phoneHttp(): OkHttpClient {
    val trust = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm())
        .apply { init(null as KeyStore?) }.trustManagers.single() as X509TrustManager
    val tls = SSLContext.getInstance("TLSv1.3", Conscrypt.newProvider()).apply { init(null, arrayOf(trust), null) }
    return httpsClient(tls.socketFactory, trust)
}
