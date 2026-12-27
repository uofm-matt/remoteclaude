package com.matt.rclauncher

import com.matt.rclauncher.api.models.SessionKind
import com.matt.rclauncher.api.models.SessionState
import com.matt.rclauncher.api.models.SettingsRequest
import com.matt.rclauncher.api.models.StopRequest
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import kotlin.time.Duration.Companion.seconds
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.asCoroutineDispatcher
import kotlinx.coroutines.async
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import mockwebserver3.Dispatcher
import mockwebserver3.MockResponse
import mockwebserver3.MockWebServer
import mockwebserver3.RecordedRequest
import mockwebserver3.SocketEffect
import okhttp3.Call
import okhttp3.EventListener
import okhttp3.tls.HandshakeCertificates
import okhttp3.tls.HeldCertificate
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

/** Answers that the real server does not give when asked, but a network or a later version may. */
class ServerAnswersTest {
    private val held = HeldCertificate.Builder().addSubjectAlternativeName("localhost").build()
    private val certificates = HandshakeCertificates.Builder().heldCertificate(held).addTrustedCertificate(held.certificate).build()
    private val fake = MockWebServer()
    private lateinit var server: Server

    @Before fun start() {
        fake.useHttps(certificates.sslSocketFactory())
        fake.start()
        val pairing = Pairing(fake.url("/").newBuilder().host("localhost").build(), "rcd_x")
        server = Server(pairing, httpsClient(certificates.sslSocketFactory(), certificates.trustManager))
    }

    @After fun stop() = fake.close()

    private fun answer(status: Int, body: String, type: String = "application/json") =
        MockResponse.Builder().code(status).addHeader("Content-Type", type).body(body)

    private fun problem(answer: MockResponse.Builder, call: suspend () -> Unit): ServerProblem {
        fake.enqueue(answer.build())
        return assertThrows(ServerProblem::class.java) { runBlocking { call() } }
    }

    @Test fun anAnswerThatIsNotTheDocumentsIsAProblem() {
        for (body in listOf("", "null", "{}", "<html>")) assertEquals(200, problem(answer(200, body)) { server.status() }.status)
        val page = answer(200, "<html>sign in</html>", "text/html")
        assertEquals(200, problem(page) { server.delete("a") }.status)
        assertEquals(200, problem(page) { server.change(SettingsRequest(fork = true)) }.status)
        val year = """{"items":[{"name":"a","is_folder":false,"modified_at":"12000-01-01T00:00:00Z"}]}"""
        assertEquals(200, problem(answer(200, year)) { server.folder("") }.status)
    }

    @Test fun aRefusalKeepsItsStatusWhateverItsBody() {
        val full = problem(answer(507, """{"detail":"the disk is full"}""", "application/problem+json")) { server.create("a") }
        assertEquals(507, full.status)
        assertEquals("the disk is full", full.message)
        assertEquals("The server answered 502", problem(answer(502, "<html>")) { server.status() }.message)
        val cut = answer(401, """{"detail":"no"}""").onResponseBody(SocketEffect.ShutdownConnection)
        assertEquals(401, problem(cut) { server.download("a") { } }.status)
    }

    /** The request left with the old token, and the phone signed in again before it arrived. */
    @Test fun anUploadGoesOnWhenItsTokenIsRenewedOnTheWay() = runBlocking {
        val asked = mutableListOf<String?>()
        fake.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                asked += request.headers["Authorization"]
                if (asked.size > 1) return answer(200, """{"received":0,"stored":true}""").build()
                server.renew(Pairing(server.pairing.server, "rcd_newer"))
                return answer(401, """{"detail":"no valid device token"}""", "application/problem+json").build()
            }
        }
        val target = UploadTarget("a", 1, "0123456789abcdef")
        sendUntilStored({ server.uploadState(target) }, { error("it is stored") }, { })
        assertEquals(listOf<String?>("Bearer rcd_x", "Bearer rcd_newer"), asked)
    }

    @Test fun aRedirectIsNotFollowed() {
        val away = answer(302, "").addHeader("Location", fake.url("/elsewhere"))
        assertEquals(302, problem(away) { server.status() }.status)
        assertEquals(1, fake.requestCount)
    }

    @Test fun aNewerServersWordsAreRead() = runBlocking {
        fake.enqueue(answer(200, """{"changed":true,"new":1,"project":{"id":"a","sessions":[{"kind":"cloud","state":"dreaming","x":null}]}}""").build())
        val session = server.launch("a", null).project.sessions.single()
        assertEquals(SessionKind.unknown_default_open_api, session.kind)
        assertEquals(SessionState.unknown_default_open_api, session.state)
        assertEquals("""{"project":"a"}""", fake.takeRequest().body?.utf8())
    }

    @Test fun requestsSayWhatWasAskedAndNoNulls() = runBlocking {
        val done = answer(200, """{"changed":true,"project":{"id":"a","sessions":[]}}""").build()
        fake.enqueue(done)
        server.stop("a", StopRequest.Kind.desk)
        assertEquals("""{"project":"a","kind":"desk"}""", fake.takeRequest().body?.utf8())
        fake.enqueue(MockResponse.Builder().code(204).build())
        server.change(SettingsRequest(fork = false))
        assertEquals("""{"fork":false}""", fake.takeRequest().body?.utf8())
    }

    @Test fun aLostConnectionHasNoStatus() {
        val lost = answer(200, """{"items":[]}""").onResponseBody(SocketEffect.ShutdownConnection)
        assertNull(problem(lost) { server.folder("") }.status)
    }

    @Test fun anUploadIsNotSentAgainByItself() {
        val busy = answer(503, "").addHeader("Retry-After", "0")
        assertEquals(503, problem(busy) { server.sendUpload(UploadTarget("a", 1, "k"), 0) { it.writeUtf8("x") } }.status)
        assertEquals(1, fake.requestCount)
    }

    @Test fun cancellingEndsACallThatIsBeingRead() = runBlocking {
        val calls = listOf<suspend () -> Any>(
            { server.status() },
            { server.download("a") { it.body.bytes() } },
            { server.sendUpload(UploadTarget("a", 1, "k"), 0) { it.writeUtf8("x") } },
        )
        for (call in calls) {
            fake.enqueue(answer(200, "{").bodyDelay(60, TimeUnit.SECONDS).build())
            val work = async(Dispatchers.Default) { call() }
            fake.takeRequest()
            Thread.sleep(300)  // now it waits for the body
            withTimeout(5.seconds) { work.cancelAndJoin() }
            assertTrue(work.getCompletionExceptionOrNull() is CancellationException)
        }
    }

    @Test fun cancellingDoesNotWaitForABusyCaller() {
        val ended = CountDownLatch(1)
        val client = httpsClient(certificates.sslSocketFactory(), certificates.trustManager).newBuilder()
            .eventListener(object : EventListener() {
                override fun canceled(call: Call) = ended.countDown()
            }).build()
        val listened = Server(Pairing(fake.url("/").newBuilder().host("localhost").build(), "rcd_x"), client)
        fake.enqueue(answer(200, "{}").headersDelay(60, TimeUnit.SECONDS).build())
        val free = CountDownLatch(1)
        Executors.newSingleThreadExecutor().asCoroutineDispatcher().use { caller ->
            val work = CoroutineScope(caller).async { listened.status() }
            fake.takeRequest()
            caller.executor.execute { free.await() }
            work.cancel()
            val inTime = ended.await(5, TimeUnit.SECONDS)
            free.countDown()
            runBlocking { work.join() }
            assertTrue(inTime)
        }
    }
}
