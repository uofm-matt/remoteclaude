package com.matt.rclauncher

import com.matt.rclauncher.api.models.LoginState
import com.matt.rclauncher.api.models.Project
import com.matt.rclauncher.api.models.SessionKind
import com.matt.rclauncher.api.models.SettingsRequest
import com.matt.rclauncher.api.models.StopRequest
import java.io.File
import java.net.URL
import java.net.UnknownServiceException
import java.security.KeyStore
import java.security.cert.CertificateFactory
import javax.net.ssl.SSLContext
import javax.net.ssl.TrustManagerFactory
import javax.net.ssl.X509TrustManager
import kotlin.time.Duration.Companion.milliseconds
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.runBlocking
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.Request
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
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

    private fun refused(status: Int?, call: suspend () -> Unit): ServerProblem {
        val problem = assertThrows(ServerProblem::class.java) { runBlocking { call() } }
        assertEquals(problem.message, status, problem.status)
        return problem
    }

    private suspend fun project(id: String): Project = server.status().projects.single { it.id == id }

    private fun Project.kinds() = sessions.map { it.kind }

    private suspend fun put(target: UploadTarget, offset: Long, bytes: ByteArray) =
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

    @Test fun aStopNamesTheKindItCloses() = runBlocking {
        server.launch("beta", null)
        for (kind in listOf(StopRequest.Kind.desk, StopRequest.Kind.external)) assertFalse(server.stop("beta", kind).changed)
        assertTrue(server.stop("beta", StopRequest.Kind.launcher).changed)
    }

    @Test fun anOfferedFolderIsAddedAndRemoved() = runBlocking<Unit> {
        val path = server.roots().offered.single()
        server.addRoot(path)
        assertTrue(server.roots().roots.single { it.path == path }.removable)
        assertNotNull(project("extra/delta"))
        server.removeRoot(path)
        assertEquals(listOf(path), server.roots().offered)
        refused(409) { server.addRoot("/etc") }
    }

    @Test fun refusalsKeepTheirStatusAndReason() {
        assertEquals("no such project", refused(404) { server.launch("nowhere", null) }.message)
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
        assertThrows(PhoneProblem::class.java) {
            runBlocking { server.sendUpload(target, 0) { it.write(bytes, 0, cut).flush(); throw PhoneProblem("gone") } }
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

    private fun phone(token: String = newDeviceToken()) = Server(pairing(token), client(trust(world("RC_TLS_CA"))))

    /** What Google would answer, for the owner of this world. */
    private fun google(nonce: String) = URL("${world("RC_GOOGLE")}/sign?$nonce").readText()

    @Test fun aSignInMakesATokenOfThePhonesOwnWork() = runBlocking<Unit> {
        val phone = phone()
        refused(401) { phone.status() }
        phone.signIn("a phone") { client, nonce -> assertEquals("web.apps.googleusercontent.com", client); google(nonce) }
        assertNotNull(phone.status().tokenExpiresAt)
        phone.signIn("a phone") { _, nonce -> google(nonce) }  // as after an answer that got lost
        phone.endPairing()
        refused(401) { phone.status() }
        refused(409) { phone.signIn("a phone") { _, nonce -> google(nonce) } }
    }

    /** `rcgo cert` ran, and the connection the phone still has shows the certificate from before. */
    @Test fun aSignInWorksRightAfterTheCertificateIsRenewed() = runBlocking<Unit> {
        val phone = phone()
        refused(401) { phone.status() }
        val folder = File(world("RC_ROOT"))
        val pem = File(folder, "config/tls/server.pem")
        val before = pem.readBytes()
        val newer = File(folder, "newer.pem")
        // the same name and key, so the one certificate this test trusts vouches for it
        val made = ProcessBuilder(
            "openssl", "req", "-x509", "-key", "$folder/key.pem", "-days", "2", "-subj", "/CN=contract",
            "-addext", "subjectAltName=IP:127.0.0.1", "-out", "$newer",
        ).inheritIO().start().waitFor()
        assertEquals(0, made)
        try {
            pem.writeText(newer.readText() + File(folder, "key.pem").readText())
            phone.signIn("a phone") { _, nonce -> google(nonce) }
        } finally {
            pem.writeBytes(before)
        }
    }

    @Test fun aSignInDoesNotWaitForGoogleForever() {
        val said = assertThrows(PhoneProblem::class.java) {
            runBlocking { phone().signIn("a phone", patience = 50.milliseconds) { _, _ -> awaitCancellation() } }
        }
        assertEquals("Google did not answer in time, so try again", said.message)
    }

    @Test fun aSignInForSomethingElseIsRefused() {
        val phone = phone()
        refused(403) { phone.signIn("a phone") { _, _ -> google("another-nonce") } }
        refused(403) { phone.signIn("a phone") { _, _ -> "x" } }
        refused(401) { phone.status() }
        assertThrows(PhoneProblem::class.java) { runBlocking { phone.signIn("a phone") { _, _ -> throw PhoneProblem("closed") } } }
    }

    @Test fun aRenewedServerGoesOnWithTheNewerToken() = runBlocking<Unit> {
        val server = phone()
        refused(401) { server.status() }
        server.renew(pairing())
        server.status()
        assertThrows(IllegalArgumentException::class.java) { server.renew(Pairing("https://box.local".toHttpUrl(), "rcd_x")) }
    }

    @Test fun aComputerWithoutGoogleSaysSo() {
        // no token of this app's looks like this one, and the server says 401 to both
        val said = refused(401) { phone("rcd_" + "x".repeat(20)).signIn("a phone") { _, nonce -> google(nonce) } }
        assertEquals("The computer is not set up for signing in with Google", said.message)
    }

    @Test fun aCertificateFromAnotherCaIsRefused() {
        refused(null) { Server(pairing(), client(trust(null))).status() }
    }

    @Test fun aCertificateForAnotherHostIsRefused() {
        val other = world("RC_TLS_BASE").toHttpUrl().newBuilder().host("localhost").build()
        refused(null) { Server(Pairing(other, world("RC_DEVICE_TOKEN")), client(trust(world("RC_TLS_CA")))).status() }
    }

    @Test fun theClientDoesNotSpeakPlainHttp() {
        val plain = Request.Builder().url(world("RC_BASE")).build()
        assertThrows(UnknownServiceException::class.java) { client(trust(world("RC_TLS_CA"))).newCall(plain).execute() }
    }
}
