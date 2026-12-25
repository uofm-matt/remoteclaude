package com.matt.rclauncher

import com.matt.rclauncher.api.models.LoginState
import com.matt.rclauncher.api.models.Project
import com.matt.rclauncher.api.models.SessionKind
import com.matt.rclauncher.api.models.SettingsRequest
import com.matt.rclauncher.api.models.StopRequest
import java.io.File
import java.security.KeyStore
import java.security.cert.CertificateFactory
import javax.net.ssl.SSLContext
import javax.net.ssl.TrustManagerFactory
import javax.net.ssl.X509TrustManager
import kotlinx.coroutines.runBlocking
import okhttp3.HttpUrl.Companion.toHttpUrl
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Assume.assumeNotNull
import org.junit.Before
import org.junit.Test

/**
 * The app's client against a real server in the sealed world of tests/contract/world.py, which
 * starts it and names it in the environment. Without one these tests skip themselves:
 *
 *     android/contract-test.sh
 */
class ServerContractTest {

    private lateinit var server: Server

    @Before fun connect() {
        assumeNotNull(System.getenv("RC_TLS_BASE"))
        server = Server(pairing(), client(trust(world("RC_TLS_CA"))))
    }

    private fun world(name: String): String = System.getenv(name) ?: error("$name is not set")

    private fun pairing(token: String = world("RC_DEVICE_TOKEN")) = Pairing(world("RC_TLS_BASE").toHttpUrl(), token)

    /** Trusts the one certificate in the file, or what this computer trusts when it is null. */
    private fun trust(pem: String?): X509TrustManager {
        val store = pem?.let {
            KeyStore.getInstance(KeyStore.getDefaultType()).apply {
                load(null)
                setCertificateEntry("ca", File(it).inputStream().use(CertificateFactory.getInstance("X.509")::generateCertificate))
            }
        }
        return TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm())
            .apply { init(store) }.trustManagers.single() as X509TrustManager
    }

    private fun client(trust: X509TrustManager) =
        httpsClient(SSLContext.getInstance("TLSv1.3").apply { init(null, arrayOf(trust), null) }.socketFactory, trust)

    private fun refused(status: Int?, call: suspend () -> Unit) {
        try {
            runBlocking { call() }
        } catch (e: ServerProblem) {
            assertEquals(e.message, status, e.status)
            assertFalse(e.message.isNullOrBlank())
            return
        }
        fail("expected $status")
    }

    private suspend fun project(id: String): Project = server.status().projects.single { it.id == id }

    private fun Project.kinds() = sessions.map { it.kind }

    private fun put(target: UploadTarget, offset: Long, bytes: ByteArray) =
        server.sendUpload(target, offset) { it.write(bytes) }

    @Test fun theStatusReadsInFull() = runBlocking {
        val status = server.status()
        assertEquals(1, status.api)
        assertEquals(LoginState.ok, status.login)
        assertTrue(status.models.any { it.id == status.defaultModel })
        assertEquals("main", project("alpha").git?.branch)
        assertNull(project("beta").git)
        assertNotNull(project("grp/gamma"))
    }

    @Test fun aSessionStartsOnceWithItsModelAndStops() = runBlocking {
        val model = server.status().models.last().id
        val started = server.launch("beta", model)
        assertTrue(started.changed)
        assertEquals(listOf(SessionKind.launcher), started.project.kinds())
        assertEquals(model, project("beta").sessions.single().model)
        assertFalse(server.launch("beta", null).changed)
        val stopped = server.stop("beta", StopRequest.Kind.launcher)
        assertTrue(stopped.changed)
        assertEquals(emptyList<SessionKind>(), stopped.project.kinds())
        assertFalse(server.stop("beta", StopRequest.Kind.launcher).changed)
    }

    @Test fun refusalsKeepTheirStatusAndReason() {
        refused(404) { server.launch("nowhere", null) }
        refused(400) { server.launch("alpha", "no-such-model") }
        refused(400) { server.create("../up") }
        refused(409) { server.create("grp") }
        refused(404) { server.folder("nowhere") }
        refused(404) { server.delete("nowhere.txt") }
        refused(404) { server.download("nowhere.txt") { } }
        refused(400) { server.uploadState(UploadTarget("sub", 3, "k")) }
    }

    @Test fun aProjectIsMadeOnce() = runBlocking {
        assertTrue(server.create("made-here").changed)
        assertFalse(server.create("made-here").changed)
        assertNotNull(project("made-here"))
    }

    @Test fun oneSwitchLeavesTheOtherAlone() = runBlocking {
        server.change(SettingsRequest(fork = true, worktree = true))
        server.change(SettingsRequest(fork = false))
        val settings = server.status().settings
        assertFalse(settings.fork)
        assertTrue(settings.worktree)
        server.change(SettingsRequest(worktree = false))
        assertFalse(server.status().settings.worktree)
    }

    @Test fun aFileGoesUpInPartsAndComesBackTheSame() = runBlocking {
        val bytes = ByteArray(300_000) { (it * 31).toByte() }
        // every character here means something in an address
        val name = "sub/a +&=#%25?;é 日本.bin"
        val target = UploadTarget(name, bytes.size.toLong(), "key +&1")
        assertEquals(0L, server.uploadState(target).received)
        val cut = 100_000
        try {
            server.sendUpload(target, 0) { it.write(bytes, 0, cut).flush(); throw java.io.IOException("lost") }
            fail("a cut upload cannot succeed")
        } catch (e: ServerProblem) {
            assertNull(e.status)
        }
        // the server notices the lost connection by itself, so ask until it has the bytes
        var held = 0L
        for (n in 1..50) {
            held = server.uploadState(target).received
            if (held == cut.toLong()) break
            Thread.sleep(100)
        }
        assertEquals(cut.toLong(), held)
        refused(409) { put(target, 5, bytes.copyOfRange(5, bytes.size)) }
        assertTrue(put(target, held, bytes.copyOfRange(cut, bytes.size)).stored)
        assertTrue(server.uploadState(target).stored)

        val entry = server.folder("sub").items.single { it.name == name.substringAfter('/') }
        assertEquals(bytes.size.toLong(), entry.sizeBytes)
        assertArrayEquals(bytes, server.download(name) { it.body.bytes() })
        server.delete(name)
        assertTrue(server.folder("sub").items.none { it.name == entry.name })
    }

    @Test fun theTopOfTheShareHasNoPath() = runBlocking {
        val top = server.folder("").items.associate { it.name to it.isFolder }
        assertEquals(false, top["hello.txt"])
        assertEquals(true, top["sub"])
    }

    @Test fun anotherTokenIsRefused() {
        val stranger = Server(pairing("rcd_" + "x".repeat(43)), client(trust(world("RC_TLS_CA"))))
        refused(401) { stranger.status() }
        refused(401) { stranger.download("hello.txt") { } }
    }

    @Test fun aCertificateFromAnotherCaIsRefused() {
        refused(null) { Server(pairing(), client(trust(null))).status() }
    }

    @Test fun plainHttpSendsNothing() {
        val plain = Pairing(world("RC_BASE").toHttpUrl(), world("RC_DEVICE_TOKEN"))
        refused(null) { Server(plain, client(trust(world("RC_TLS_CA")))).status() }
    }
}
