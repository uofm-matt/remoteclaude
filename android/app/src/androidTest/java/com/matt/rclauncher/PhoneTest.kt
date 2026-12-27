package com.matt.rclauncher

import android.Manifest
import android.content.ClipData
import android.content.ContentUris
import android.content.ContentValues
import android.content.Intent
import android.graphics.Bitmap
import android.net.Uri
import android.os.Build
import android.provider.MediaStore
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.isDialog
import androidx.compose.ui.test.isEnabled
import androidx.compose.ui.test.junit4.v2.createEmptyComposeRule
import androidx.compose.ui.test.longClick
import androidx.compose.ui.test.onFirst
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.test.performTextReplacement
import androidx.compose.ui.test.performTouchInput
import androidx.core.content.edit
import androidx.lifecycle.SavedStateHandle
import androidx.test.core.app.ActivityScenario
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.rule.GrantPermissionRule
import java.io.File
import java.io.FileOutputStream
import java.io.OutputStream
import java.net.InetAddress
import java.net.Socket
import java.net.URI
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import javax.crypto.KeyGenerator
import javax.net.ssl.SSLSocket
import kotlin.random.Random
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.coroutines.withTimeoutOrNull
import okhttp3.HttpUrl.Companion.toHttpUrl
import org.conscrypt.Conscrypt
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test

/**
 * The whole app on a phone, against a real server in the sealed world of
 * tests/contract/world.py. Run it with android/device-test.sh, which gives the build that
 * world's certificate and the tests its address and token.
 */
class PhoneTest {
    @get:Rule val screen = createEmptyComposeRule()
    @get:Rule val allowed: GrantPermissionRule =
        if (Build.VERSION.SDK_INT < 33) GrantPermissionRule.grant()
        else GrantPermissionRule.grant(Manifest.permission.POST_NOTIFICATIONS)

    private val arguments = InstrumentationRegistry.getArguments()
    private val base = arguments.getString("server")!!
    private val token = arguments.getString("token")!!
    private val context = InstrumentationRegistry.getInstrumentation().targetContext
    private val app = context.applicationContext as RcApp
    private val pairing = Pairing(base.toHttpUrl(), token)
    private val google = URI(arguments.getString("google")!!)
    private var activity: ActivityScenario<MainActivity>? = null

    /** Google's answer for the owner of the sealed world. By hand, as the app speaks no plain HTTP. */
    private fun signed(nonce: String): String = Socket(google.host, google.port).use {
        it.getOutputStream().write("GET /sign?$nonce HTTP/1.0\r\n\r\n".toByteArray())
        it.getInputStream().readBytes().decodeToString().substringAfter("\r\n\r\n")
    }

    /** Pairs with a token of its own, for a test that ends it. */
    private fun signIn() = runBlocking { app.pair(app.signIn(context, base.toHttpUrl())) }

    private fun refused(pairing: Pairing) = runBlocking {
        withTimeout(10_000) {
            while (runCatching { app.connect(pairing).status() }.exceptionOrNull().let { (it as? ServerProblem)?.status != 401 }) delay(100)
        }
    }

    @Before fun startOver() {
        app.unpair()  // which does not end the token that the tests share
        app.google = { _, _, nonce -> withContext(Dispatchers.IO) { signed(nonce) } }
        app.choices.update { Choices() }
        // the system's own "add to home screen" dialog would cover the app
        context.getSharedPreferences("rc", 0).edit { putBoolean("pinned", true) }
    }

    @After fun close() {
        activity?.close()
        if (Transfers.batch.value.active) TransferService.cancel(context)  // or the next test fails for this one
    }

    private fun open() {
        activity = ActivityScenario.launch(MainActivity::class.java)
    }

    private fun waitFor(what: SemanticsMatcher) = screen.waitUntil(what.description, 20_000) {
        screen.onAllNodes(what).fetchSemanticsNodes().isNotEmpty()
    }

    private fun waitForNo(what: SemanticsMatcher) = screen.waitUntil("no ${what.description}", 20_000) {
        screen.onAllNodes(what).fetchSemanticsNodes().isEmpty()
    }

    private fun tap(what: SemanticsMatcher) {
        waitFor(what and isEnabled())
        screen.onAllNodes(what and isEnabled()).onFirst().performClick()
    }

    private fun hold(what: SemanticsMatcher) {
        waitFor(what)
        screen.onAllNodes(what).onFirst().performTouchInput { longClick() }
    }

    /** Keeps a picture where the build collects it, for a person to look at. */
    private fun picture(name: String) {
        val folder = arguments.getString("additionalTestOutputDir") ?: return
        screen.waitForIdle()
        Thread.sleep(700)  // the phone shows a frame some time after the test can see what is in it
        val image = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
        File(folder, "$name-api${Build.VERSION.SDK_INT}.png").outputStream().use { image.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    private fun ends(start: () -> Unit): Outcome = runBlocking {
        idle()
        withTimeout(60_000) {
            val outcome = async(start = CoroutineStart.UNDISPATCHED) { Transfers.outcomes.first() }
            start()
            outcome.await()
        }
    }

    private suspend fun idle() = withTimeout(10_000) { Transfers.batch.first { !it.active } }

    private fun other(how: String, name: String): Uri = Uri.parse("content://com.matt.rclauncher.other/$how/$name")

    private fun onServer(path: String): ByteArray = runBlocking { app.connect(pairing).download(path) { it.body.bytes() } }

    private fun namesOnServer(): List<String> = runBlocking { app.connect(pairing).folder("") }.items.map { it.name }

    private fun sent(file: Uri): Outcome = ends { TransferService.upload(context, listOf(file), "") }

    private fun share(file: Uri) = Intent(Intent.ACTION_SEND).setClass(context, UploadActivity::class.java).setType("*/*")
        .putExtra(Intent.EXTRA_STREAM, file).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)

    private fun remove(path: String) = runBlocking { app.connect(pairing).delete(path) }

    /** What Downloads holds under [name], with what is not finished: the uri and whether it is. */
    @Suppress("DEPRECATION")  // the newer way does not exist on Android 10
    private fun downloads(name: String): List<Pair<Uri, Boolean>> {
        val all = MediaStore.setIncludePending(MediaStore.Downloads.EXTERNAL_CONTENT_URI)
        val columns = arrayOf(MediaStore.Downloads._ID, MediaStore.Downloads.IS_PENDING)
        return context.contentResolver.query(all, columns, "${MediaStore.Downloads.DISPLAY_NAME} LIKE ?", arrayOf("%$name"), null)!!.use {
            buildList {
                while (it.moveToNext()) add(ContentUris.withAppendedId(MediaStore.Downloads.EXTERNAL_CONTENT_URI, it.getLong(0)) to (it.getInt(1) == 0))
            }
        }
    }

    /** A file in the phone's Downloads, as another app would share it. */
    private fun fileOnPhone(name: String, bytes: ByteArray): Uri {
        val values = ContentValues().apply { put(MediaStore.Downloads.DISPLAY_NAME, name) }
        val uri = context.contentResolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values)!!
        context.contentResolver.openOutputStream(uri)!!.use { it.write(bytes) }
        return uri
    }

    @Test fun theConnectionIsPostQuantum() {
        val url = base.toHttpUrl()
        val socket = phoneHttp().sslSocketFactory.createSocket(InetAddress.getByName(url.host), url.port) as SSLSocket
        socket.use {
            it.startHandshake()
            assertEquals("TLSv1.3", it.session.protocol)
            assertEquals("X25519MLKEM768", Conscrypt.getGroupName(it))
        }
    }

    @Test fun onlyTheBuildsOwnCaIsTrusted() = runBlocking {
        assertEquals(1, app.connect(pairing).status().api)
        val trusted = phoneHttp().x509TrustManager!!.acceptedIssuers
        assertEquals(1, trusted.size)
    }

    @Test fun aPairingIsKeptEncrypted() {
        app.pair(pairing)
        assertEquals(pairing, PairingStore(context).load())
        val files = File(context.dataDir, "shared_prefs").listFiles()!!
        assertTrue(files.isNotEmpty())
        for (file in files) assertFalse(file.name, token in file.readText())
        app.unpair()
        assertNull(PairingStore(context).load())
        assertEquals(pairing.address, PairingStore(context).lastServer())
    }

    @Test fun theWebViewDaysAreCleanedUpBeforeAnyPairing() {
        val old = context.getSharedPreferences("rc", 0)
        context.getSharedPreferences("pairing", 0).edit { clear() }
        val cookies = File(context.dataDir, "app_webview/Default/Cookies")
        cookies.parentFile!!.mkdirs()
        cookies.writeText("rc_token=launcher-token")
        old.edit { putString("url", "https://10.0.0.5:8788/?token=launcher-token") }
        assertNull(PairingStore(context).load())
        assertEquals("https://10.0.0.5:8788", PairingStore(context).lastServer())
        assertNull(old.getString("url", null))
        assertFalse(cookies.exists())
        assertTrue(old.getBoolean("pinned", false))
    }

    @Test fun aDamagedKeyOrTokenOnlyMeansPairingAgain() {
        app.pair(pairing)
        val saved = context.getSharedPreferences("pairing", 0)
        for (damaged in listOf("", "AAAA", "not base64!", "A".repeat(80))) {
            saved.edit { putString("token", damaged) }
            assertNull(damaged, PairingStore(context).load())
        }
        // a key that cannot encrypt, under the name of the app's own
        KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_HMAC_SHA256, "AndroidKeyStore")
            .apply { init(KeyGenParameterSpec.Builder("device-token", KeyProperties.PURPOSE_SIGN).build()) }.generateKey()
        assertNull(PairingStore(context).load())
        app.pair(pairing)
        assertEquals(pairing, PairingStore(context).load())
    }

    @Test fun pairLaunchPinAndClose() {
        open()
        waitFor(hasText("Pair this phone"))
        picture("1-pair")
        screen.onNode(hasSetTextAction() and hasText("Server address")).performTextReplacement(base)
        screen.onNode(hasSetTextAction() and hasText("Device token")).performTextInput("rcd_" + "x".repeat(43))
        tap(hasText("Connect"))
        waitFor(hasText("The server does not know this token"))
        screen.onNode(hasSetTextAction() and hasText("Device token")).performTextReplacement(token)
        activity!!.recreate()  // as when the phone is turned: the token was shown only once
        tap(hasText("Connect"))

        waitFor(hasText("alpha"))
        waitFor(hasText("main", substring = true))
        hold(hasText("alpha"))
        waitFor(hasText("\u2605 alpha"))
        tap(hasText("beta"))
        waitFor(hasContentDescription("close beta"))
        waitFor(hasText("launched beta", substring = true))
        picture("2-launcher")
        tap(hasContentDescription("close beta"))
        waitForNo(hasContentDescription("close beta"))

        // a name that is not there yet can be made from the filter
        screen.onNode(hasSetTextAction()).performTextInput("from-phone-${Build.VERSION.SDK_INT}")
        tap(hasText("create and start", substring = true))
        waitFor(hasContentDescription("close from-phone-${Build.VERSION.SDK_INT}"))
        tap(hasContentDescription("close from-phone-${Build.VERSION.SDK_INT}"))
        waitForNo(hasContentDescription("close from-phone-${Build.VERSION.SDK_INT}"))
    }

    @Test fun signingInWithGooglePairsThePhone() {
        app.google = { _, _, _ -> throw PhoneProblem("Google did not sign you in: closed") }
        open()
        waitFor(hasText("Pair this phone"))
        screen.onNode(hasSetTextAction() and hasText("Server address")).performTextReplacement(base)
        tap(hasText("Sign in with Google"))
        waitFor(hasText("Google did not sign you in: closed"))
        picture("7-sign-in-refused")
        app.google = { _, client, nonce -> assertEquals("web.apps.googleusercontent.com", client); withContext(Dispatchers.IO) { signed(nonce) } }
        tap(hasText("Sign in with Google"))
        waitFor(hasText("alpha"))
        assertEquals(app.server.value!!.pairing, PairingStore(context).load())
        assertNotEquals(token, app.server.value!!.pairing.token)
    }

    @Test fun aTokenThatHasEndedIsReplacedInPlace() {
        signIn()
        val first = app.server.value!!.pairing
        runBlocking { app.connect(first).endPairing() }
        open()
        waitFor(hasText("does not know this phone's token", substring = true))
        picture("8-sign-in-again")
        tap(hasText("Sign in again"))
        waitFor(hasText("alpha"))
        waitForNo(hasText("Sign in again"))
        assertNotEquals(first, app.server.value!!.pairing)
        assertEquals(app.server.value!!.pairing, PairingStore(context).load())
    }

    @Test fun signingInAgainEndsTheOldTokenAndTransfersGoOn() {
        val bytes = Random(2).nextBytes(3_000_000)
        val name = "renewed-${Build.VERSION.SDK_INT}.bin"
        val uri = fileOnPhone(name, bytes)
        signIn()
        Wire(base.toHttpUrl()).use { wire ->
            val first = Pairing(wire.address, app.server.value!!.pairing.token)
            app.pair(first)
            wire.breaksAfter(1_500_000)  // so the rest of the file needs the newer token
            wire.holdsAfter = 1_000_000
            assertTrue(TransferService.upload(context, listOf(uri, other("stream", "second.bin")), ""))
            assertTrue(wire.held.await(20, TimeUnit.SECONDS))
            runBlocking { withContext(Dispatchers.Main) { app.signInAgain(context) } }
            refused(first)
            wire.goOn.countDown()
            runBlocking { withTimeout(60_000) { Transfers.batch.first { !it.active && it.ended.size == 2 } } }
        }
        assertEquals(emptyList<Outcome>(), Transfers.batch.value.failed)
        assertArrayEquals(bytes, onServer(name))
        assertArrayEquals(OtherApp.content(), onServer("second.bin"))
        remove(name)
        remove("second.bin")
        context.contentResolver.delete(uri, null, null)
    }

    @Test fun aTokenThatCannotBeKeptDoesNotReplaceTheOldOne() {
        signIn()
        val first = app.server.value!!.pairing
        val folder = File(context.dataDir, "shared_prefs")
        assertTrue(folder.setWritable(false))  // nothing can be saved, as on a full disk
        try {
            assertThrows(PhoneProblem::class.java) { runBlocking { withContext(Dispatchers.Main) { app.signInAgain(context) } } }
        } finally {
            folder.setWritable(true)
        }
        assertEquals(first, app.server.value!!.pairing)
        runBlocking {
            delay(1_000)  // the old token would be ended by now
            app.connect(first).status()
        }
    }

    @Test fun aSecondTapDoesNotStartASecondSignIn() {
        val asked = AtomicInteger()
        app.google = { _, _, nonce -> asked.incrementAndGet(); withContext(Dispatchers.IO) { signed(nonce) } }
        InstrumentationRegistry.getInstrumentation().runOnMainSync {
            val model = PairViewModel(app).apply { address = base }
            repeat(2) { model.signIn(context) }
        }
        runBlocking {
            withTimeout(20_000) { app.server.first { it != null } }
            delay(2_000)
        }
        assertEquals(1, asked.get())
    }

    @Test fun pairingAgainWinsOverASignInUnderWay() {
        signIn()
        val asked = CompletableDeferred<Unit>()
        val answer = CompletableDeferred<Unit>()
        app.google = { _, _, nonce -> asked.complete(Unit); answer.await(); withContext(Dispatchers.IO) { signed(nonce) } }
        runBlocking(Dispatchers.Main) {
            val model = LauncherViewModel(app).apply { signInAgain(context) }
            withTimeout(20_000) { asked.await() }
            app.signOut()
            answer.complete(Unit)
            assertNull(withTimeoutOrNull(3_000) { model.messages.first() })
        }
        assertNull(app.server.value)
        assertNull(PairingStore(context).load())
    }

    @Test fun settingsReachTheServer() {
        signIn()
        val mine = app.server.value!!.pairing
        open()
        tap(hasText("settings"))
        waitFor(isDialog())
        val fork = hasContentDescription("Fork the conversation", substring = true)
        val was = runBlocking { app.server.value!!.status().settings.fork }
        tap(fork)
        runBlocking { withTimeout(10_000) { while (app.server.value!!.status().settings.fork == was) delay(100) } }
        picture("3-settings")
        app.choices.update { it.copy(theme = Theme.Dark) }
        waitFor(hasText("dark"))
        picture("3-settings-dark")
        tap(fork)
        runBlocking { withTimeout(10_000) { while (app.server.value!!.status().settings.fork != was) delay(100) } }
        tap(hasText("Pair again"))
        waitFor(hasText("Pair this phone"))
        refused(mine)
    }

    @Test fun aProjectFolderComesAndGoes() {
        app.pair(pairing)
        open()
        tap(hasText("settings"))
        tap(hasText("Project folders", substring = true))
        tap(hasContentDescription("Add ", substring = true))
        waitFor(hasContentDescription("Remove ", substring = true) and isEnabled())
        picture("6-folders")
        tap(hasText("Done"))
        waitFor(hasText("extra/delta"))
        tap(hasText("settings"))
        tap(hasText("Project folders", substring = true))
        tap(hasContentDescription("Remove ", substring = true))
        waitFor(hasContentDescription("Add ", substring = true))
        runBlocking { app.connect(pairing).create("extra") }  // which takes the folder's name
        tap(hasContentDescription("Add ", substring = true))
        waitForNo(hasContentDescription("Add ", substring = true))
        tap(hasText("Done"))
        waitForNo(hasText("extra/delta"))
    }

    @Test fun aFileComesDownAndOpensFromDownloads() {
        app.pair(pairing)
        open()
        tap(hasText("files"))
        waitFor(hasText("hello.txt"))
        tap(hasText("sub/"))
        waitFor(hasText("empty"))
        tap(hasText("rc-share /"))
        waitFor(hasText("hello.txt"))
        picture("4-files")
        val outcome = ends { tap(hasText("hello.txt")) }
        assertNull(outcome.problem)
        val saved = Uri.parse(outcome.saved)
        assertEquals("hello\n", context.contentResolver.openInputStream(saved)!!.use { it.readBytes().decodeToString() })
        waitFor(hasText("Open"))
        context.contentResolver.delete(saved, null, null)
    }

    @Test fun aSharedFileGoesUpAndCanBeDeleted() {
        app.pair(pairing)
        val bytes = ByteArray(3_000_000) { (it * 31).toByte() }
        val name = "from phone ${Build.VERSION.SDK_INT} é.bin"
        val uri = fileOnPhone(name, bytes)
        val share = share(uri).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        share.clipData = ClipData.newRawUri("file", uri)
        val outcome = ends { context.startActivity(share) }
        assertNull(outcome.problem)
        val up = outcome.transfer as Transfer.Up
        assertEquals(name, up.name)
        assertArrayEquals(bytes, onServer(up.name))
        context.contentResolver.delete(uri, null, null)

        open()
        tap(hasText("files"))
        hold(hasText(name))
        tap(hasText("Delete"))
        waitForNo(hasText(name))
    }

    @Test fun aFileOfAnotherAppArrivesWholeWhateverThatAppSaysOfIt() {
        app.pair(pairing)
        for (how in listOf("fresh", "lies", "range", "stream", "sized", "late", "silent")) {
            val outcome = ends { assertTrue(TransferService.upload(context, listOf(other(how, "$how.bin")), "sub")) }
            assertNull(outcome.problem)
            assertArrayEquals(OtherApp.content(), onServer("sub/$how.bin"))
            remove("sub/$how.bin")
        }
        assertTrue(FileMover.copies(context).list().orEmpty().isEmpty())
    }

    @Test fun aFileThatCannotBeReadSaysSo() {
        app.pair(pairing)
        val broken = sent(other("breaks", "broken.bin")).problem!!
        assertTrue(broken, "The phone's file failed" in broken)
        for ((how, sent) in listOf("short" to 50_000, "long" to 100_000)) {
            val wrong = sent(other(how, "broken.bin")).problem!!
            assertTrue(wrong, wrong.startsWith("The other app sent $sent bytes"))
        }
        val gone = fileOnPhone("gone.txt", byteArrayOf(1))
        context.contentResolver.delete(gone, null, null)
        // newer Androids look before they start the service
        if (TransferService.upload(context, listOf(gone), "")) runBlocking { idle() }
        val there = namesOnServer()
        assertFalse("$there", "broken.bin" in there || "gone.txt" in there)
    }

    @Test fun aFileThatIsNotThereLeavesNothingInDownloads() {
        app.pair(pairing)
        assertEquals("no such file", ends { TransferService.download(context, "nowhere.txt") }.problem)
        assertEquals(0, downloads("nowhere.txt").size)
    }

    @Test fun aTransferOverABadWireIsTheSameFile() {
        val bytes = Random(1).nextBytes(3_000_000)
        val name = "cut-${Build.VERSION.SDK_INT}.bin"
        val uri = fileOnPhone(name, bytes)
        Wire(base.toHttpUrl()).use { wire ->
            app.pair(Pairing(wire.address, token))
            wire.breaksAfter(1_000_000, 700_000, 900_000)
            assertNull(sent(uri).problem)
            assertArrayEquals(bytes, onServer(name))
            context.contentResolver.delete(uri, null, null)

            // a new pairing, so that no connection of the upload is used again
            app.pair(Pairing(wire.address, token))
            wire.breaksAfter(1_000_000, 1_000_000)
            val outcome = ends { TransferService.download(context, name) }
            assertNull(outcome.problem)
            assertEquals(listOf(Uri.parse(outcome.saved) to true), downloads(name))
            assertArrayEquals(bytes, context.contentResolver.openInputStream(Uri.parse(outcome.saved))!!.use { it.readBytes() })
            context.contentResolver.delete(Uri.parse(outcome.saved), null, null)
        }
        remove(name)
    }

    @Test fun aFileThatIsWrittenWhileItIsSentIsNotStored() {
        val name = "rewritten-${Build.VERSION.SDK_INT}.bin"
        // more than the sockets hold, and written in parts: Android 10 gives the app less memory
        fun fill(out: OutputStream, with: Byte) = out.use { repeat(24) { out.write(ByteArray(1_000_000) { with }) } }
        val uri = fileOnPhone(name, byteArrayOf())
        fill(context.contentResolver.openOutputStream(uri)!!, 1)
        Wire(base.toHttpUrl()).use { wire ->
            app.pair(Pairing(wire.address, token))
            wire.holdsAfter = 1_000_000
            val outcome = ends {
                TransferService.upload(context, listOf(uri), "")
                assertTrue(wire.held.await(20, TimeUnit.SECONDS))
                // in place: a file that is cut first shows by its size
                context.contentResolver.openFileDescriptor(uri, "rw")!!.use { fill(FileOutputStream(it.fileDescriptor), 2) }
                wire.goOn.countDown()
            }
            assertEquals("The file changed while it was being sent", outcome.problem)
        }
        context.contentResolver.delete(uri, null, null)
        assertFalse(name in namesOnServer())
    }

    /** Any app can start the share target, and name a file that only this app may read. */
    @Test fun aSharedAddressOfTheAppsOwnFilesIsRefused() {
        app.pair(pairing)
        runBlocking { idle() }
        val own = File(context.filesDir, "private.txt").apply { writeText("private") }
        ActivityScenario.launch<UploadActivity>(share(Uri.fromFile(own))).close()
        runBlocking { delay(1_000); idle() }
        assertFalse("private.txt" in namesOnServer())
    }

    @Test fun cancelEndsAFileWhoseAppNeverSendsIt() {
        app.pair(pairing)
        open()
        tap(hasText("files"))
        val outcome = ends {
            TransferService.upload(context, listOf(other("hangs", "never.bin")), "")
            waitFor(hasText("never.bin", substring = true))
            picture("5-transfer")
            tap(hasText("cancel"))
        }
        assertEquals(CANCELLED, outcome.problem)
        assertNull(sent(other("stream", "after.bin")).problem)
        remove("after.bin")
    }

    @Test fun waitingFilesDoNotGoToTheNextComputer() {
        app.pair(pairing)
        ends {
            TransferService.upload(context, listOf(other("hangs", "first.bin"), other("stream", "second.bin")), "")
            runBlocking { withTimeout(10_000) { Transfers.batch.first { it.current != null } } }
            InstrumentationRegistry.getInstrumentation().runOnMainSync { app.pair(pairing) }
        }
        runBlocking { idle() }
        assertEquals(2, Transfers.batch.value.failed.size)
        assertFalse("second.bin" in namesOnServer())
    }

    @Test fun pickedFilesGoToTheFolderThatWasOpenBeforeAndroidEndedTheApp() {
        app.pair(pairing)
        InstrumentationRegistry.getInstrumentation().runOnMainSync {
            val kept = SavedStateHandle()
            FilesViewModel(app, kept).open("sub")
            assertEquals("sub", FilesViewModel(app, kept).state.value.path)
        }
    }
}
