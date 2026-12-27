package com.matt.rclauncher

import com.matt.rclauncher.api.infrastructure.OffsetDateTimeAdapter
import com.matt.rclauncher.api.models.Folder
import com.matt.rclauncher.api.models.LaunchRequest
import com.matt.rclauncher.api.models.NewProject
import com.matt.rclauncher.api.models.NewRoot
import com.matt.rclauncher.api.models.PairingRequest
import com.matt.rclauncher.api.models.PairingStart
import com.matt.rclauncher.api.models.Problem
import com.matt.rclauncher.api.models.ProjectResult
import com.matt.rclauncher.api.models.Roots
import com.matt.rclauncher.api.models.SettingsRequest
import com.matt.rclauncher.api.models.Status
import com.matt.rclauncher.api.models.StopRequest
import com.matt.rclauncher.api.models.Upload
import java.io.IOException
import java.time.OffsetDateTime
import java.util.concurrent.TimeUnit
import javax.net.ssl.SSLSocketFactory
import javax.net.ssl.X509TrustManager
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.Json
import kotlinx.serialization.modules.SerializersModule
import okhttp3.ConnectionSpec
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Protocol
import okhttp3.Request
import okhttp3.RequestBody
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okhttp3.TlsVersion
import okio.BufferedSink

/** A request that did not do what was asked. The message is for a person. [status] is what
 *  the server answered, or null when no whole answer came or none that counts. */
internal class ServerProblem(val status: Int?, message: String, cause: Throwable? = null) :
    IOException(message, cause)

/** The phone's side failed: a file that cannot be read, a full disk, no answer from Google. The
 *  caller's own reading and writing throws it, so that it is not taken for a lost connection. */
internal class PhoneProblem(message: String, cause: Throwable? = null) : IOException(message, cause)

/** HTTPS as the server speaks it, TLS 1.3 and HTTP/1.1. No plain HTTP: OkHttp then refuses an
 *  http address before anything is sent. */
internal fun httpsClient(sockets: SSLSocketFactory, trust: X509TrustManager): OkHttpClient =
    OkHttpClient.Builder()
        .sslSocketFactory(sockets, trust)
        .connectionSpecs(
            listOf(ConnectionSpec.Builder(ConnectionSpec.RESTRICTED_TLS).tlsVersions(TlsVersion.TLS_1_3).build()),
        )
        .protocols(listOf(Protocol.HTTP_1_1))
        .followRedirects(false)  // v1 never redirects, and the token must not follow one
        .connectTimeout(10, TimeUnit.SECONDS)
        .readTimeout(30, TimeUnit.SECONDS)  // starting or closing a session takes several
        .writeTimeout(30, TimeUnit.SECONDS)
        .build()

/** One upload as v1 knows it. The same three values go on where they stopped. */
internal data class UploadTarget(val path: String, val sizeBytes: Long, val key: String)

/**
 * The v1 API of one computer, with the types that the build generates from api/v1.yaml. The
 * requests are written here, because the generated ones cannot stream a file or be cancelled
 * halfway through an answer. Every failure is a [ServerProblem], and cancelling the coroutine
 * ends its request at once, unless it is still looking up a host name.
 */
internal class Server(first: Pairing, private val http: OkHttpClient) {
    @Volatile var pairing = first
        private set
    val address get() = pairing.address

    /** Goes on with a newer token for the same computer, also in what is under way. */
    fun renew(newer: Pairing) {
        require(newer.server == pairing.server) { "a token is for one computer" }
        pairing = newer
    }

    /** What to sign in with, and the certificate that this answer came with. */
    suspend fun startPairing(): Pair<PairingStart, ByteArray> {
        // a connection from before may show a certificate that the server has replaced since
        withContext(Dispatchers.IO) { http.connectionPool.evictAll() }
        return send(request("pairing")) { decoded<PairingStart>(it) to it.handshake!!.peerCertificates.first().encoded }
    }

    suspend fun finishPairing(signIn: PairingRequest) = send(request("pairing").post(json(signIn)), wanted = 204) { }

    /** Ends the token that asks, for good. */
    suspend fun endPairing() = send(request("pairing").delete(), wanted = 204) { }

    suspend fun status(): Status = send(request("status")) { decoded(it) }

    suspend fun launch(project: String, model: String?): ProjectResult =
        send(request("launch").post(json(LaunchRequest(project, model)))) { decoded(it) }

    suspend fun stop(project: String, kind: StopRequest.Kind): ProjectResult =
        send(request("stop").post(json(StopRequest(project, kind)))) { decoded(it) }

    suspend fun create(name: String): ProjectResult =
        send(request("projects").post(json(NewProject(name)))) { decoded(it) }

    suspend fun change(settings: SettingsRequest) = send(request("settings").put(json(settings)), wanted = 204) { }

    suspend fun roots(): Roots = send(request("roots")) { decoded(it) }

    suspend fun addRoot(path: String) = send(request("roots").post(json(NewRoot(path))), wanted = 204) { }

    suspend fun removeRoot(path: String) = send(request("roots", "path" to path).delete(), wanted = 204) { }

    suspend fun folder(path: String): Folder = send(request("folder", "path" to path)) { decoded(it) }

    suspend fun delete(path: String) = send(request("file", "path" to path).delete(), wanted = 204) { }

    suspend fun uploadState(target: UploadTarget): Upload = send(request("upload", *target.query())) { decoded(it) }

    /** Sends the file from [offset] to its end. [write] puts exactly those bytes in the sink. */
    suspend fun sendUpload(target: UploadTarget, offset: Long, write: (BufferedSink) -> Unit): Upload {
        val body = object : RequestBody() {
            override fun contentType() = "application/octet-stream".toMediaType()
            override fun contentLength() = target.sizeBytes - offset
            override fun isOneShot() = true  // a resend starts from what the server holds by then
            override fun writeTo(sink: BufferedSink) = write(sink)
        }
        return send(request("upload", *target.query(), "offset" to "$offset").put(body)) { decoded(it) }
    }

    /** Hands [read] the open answer for a file: its body is the whole file. */
    suspend fun <T> download(path: String, read: (Response) -> T): T = send(request("file", "path" to path), read)

    private fun UploadTarget.query() = arrayOf("path" to path, "size_bytes" to "$sizeBytes", "key" to key)

    private fun request(operation: String, vararg query: Pair<String, String>): Request.Builder {
        val url = pairing.server.newBuilder().addPathSegments("api/v1/$operation")
        for ((name, value) in query) url.addQueryParameter(name, value)
        return Request.Builder().url(url.build())
    }

    private suspend fun <T> send(request: Request.Builder, read: (Response) -> T): T = send(request, 200, read)

    private suspend fun <T> send(request: Request.Builder, wanted: Int, read: (Response) -> T): T = coroutineScope {
        val token = pairing.token
        val call = http.newCall(request.header("Authorization", "Bearer $token").build())
        // Blocking reads and writes do not notice a cancelled coroutine, but they do end with the
        // call. Not on the caller's thread, which may be busy.
        val watch = launch(Dispatchers.IO, CoroutineStart.UNDISPATCHED) {
            try {
                awaitCancellation()
            } finally {
                if (!this@coroutineScope.isActive) call.cancel()
            }
        }
        try {
            withContext(Dispatchers.IO) {
                call.execute().use { answer ->
                    // it left with the token from before [renew], so the next try is let in
                    if (answer.code == 401 && token != pairing.token) throw ServerProblem(null, "This phone signed in again meanwhile")
                    if (answer.code != wanted) throw refusal(answer)
                    read(answer)
                }
            }
        } catch (e: IOException) {
            ensureActive()  // a cancelled call ends like a lost connection
            throw if (e is ServerProblem || e is PhoneProblem) e else unreachable(e)
        } finally {
            watch.cancel()
        }
    }

    private fun unreachable(e: IOException) =
        ServerProblem(null, "Can't reach ${pairing.server.host}: ${e.message ?: e.javaClass.simpleName}", e)

    private fun refusal(answer: Response): ServerProblem {
        val reason = try {
            JSON.decodeFromString<Problem>(answer.body.string()).detail
        } catch (e: SerializationException) {  // not a Problem, so not from an operation in v1
            ""
        } catch (e: IOException) {  // cut off, but the status did arrive
            ""
        }
        return ServerProblem(answer.code, reason.ifBlank { "The server answered ${answer.code}" })
    }

    private companion object {
        val JSON = Json {
            serializersModule = SerializersModule { contextual(OffsetDateTime::class, OffsetDateTimeAdapter) }
            ignoreUnknownKeys = true  // a newer server may say more
        }

        inline fun <reified T> json(value: T) = JSON.encodeToString(value).toRequestBody("application/json".toMediaType())

        inline fun <reified T> decoded(answer: Response): T = try {
            JSON.decodeFromString<T>(answer.body.string())
        } catch (e: SerializationException) {
            throw ServerProblem(answer.code, "The server's answer makes no sense to this version of the app", e)
        }
    }
}
