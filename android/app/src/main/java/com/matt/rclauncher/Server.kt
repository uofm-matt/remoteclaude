package com.matt.rclauncher

import com.matt.rclauncher.api.apis.FilesApi
import com.matt.rclauncher.api.apis.LauncherApi
import com.matt.rclauncher.api.infrastructure.ClientError
import com.matt.rclauncher.api.infrastructure.ClientException
import com.matt.rclauncher.api.infrastructure.Serializer
import com.matt.rclauncher.api.infrastructure.ServerError
import com.matt.rclauncher.api.infrastructure.ServerException
import com.matt.rclauncher.api.models.Folder
import com.matt.rclauncher.api.models.LaunchRequest
import com.matt.rclauncher.api.models.NewProject
import com.matt.rclauncher.api.models.Problem
import com.matt.rclauncher.api.models.ProjectResult
import com.matt.rclauncher.api.models.SettingsRequest
import com.matt.rclauncher.api.models.Status
import com.matt.rclauncher.api.models.StopRequest
import com.matt.rclauncher.api.models.Upload
import java.io.IOException
import java.util.concurrent.TimeUnit
import javax.net.ssl.SSLSocketFactory
import javax.net.ssl.X509TrustManager
import kotlinx.serialization.SerializationException
import okhttp3.ConnectionSpec
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Protocol
import okhttp3.Request
import okhttp3.RequestBody
import okhttp3.Response
import okhttp3.TlsVersion
import okio.BufferedSink

/** A request that did not do what was asked. The message is for a person. [status] is the
 *  server's answer, or null when there was none, which is the only case worth a retry. */
internal class ServerProblem(val status: Int?, message: String, cause: Throwable? = null) :
    IOException(message, cause)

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
 * The v1 API of one computer. The client generated from api/v1.yaml makes the JSON calls, and
 * the two calls that carry a file's bytes are here, so that they stream. Every failure is a
 * [ServerProblem].
 */
internal class Server(pairing: Pairing, client: OkHttpClient) {
    private val root = pairing.server.newBuilder().addPathSegments("api/v1").build()
    private val http = client.newBuilder().addInterceptor { chain ->
        chain.proceed(chain.request().newBuilder().header("Authorization", "Bearer ${pairing.token}").build())
    }.build()
    private val launcher = LauncherApi(root.toString(), http)
    private val files = FilesApi(root.toString(), http)

    suspend fun status(): Status = asking { launcher.getStatus() }

    suspend fun launch(project: String, model: String?): ProjectResult =
        asking { launcher.launchSession(LaunchRequest(project, model)) }

    suspend fun stop(project: String, kind: StopRequest.Kind): ProjectResult =
        asking { launcher.stopSession(StopRequest(project, kind)) }

    suspend fun create(name: String): ProjectResult = asking { launcher.createProject(NewProject(name)) }

    suspend fun change(settings: SettingsRequest) = asking { launcher.putSettings(settings) }

    suspend fun folder(path: String): Folder = asking { files.listFolder(path) }

    suspend fun delete(path: String) = asking { files.deleteFile(path) }

    suspend fun uploadState(target: UploadTarget): Upload =
        asking { files.getUpload(target.path, target.sizeBytes, target.key) }

    /** Sends the file from [offset] to its end. [write] puts exactly those bytes in the sink. */
    fun sendUpload(target: UploadTarget, offset: Long, write: (BufferedSink) -> Unit): Upload {
        val body = object : RequestBody() {
            override fun contentType() = OCTETS
            override fun contentLength() = target.sizeBytes - offset
            override fun isOneShot() = true  // a resend starts from what the server holds by then
            override fun writeTo(sink: BufferedSink) = write(sink)
        }
        val url = root.newBuilder().addPathSegment("upload")
            .addQueryParameter("path", target.path)
            .addQueryParameter("size_bytes", target.sizeBytes.toString())
            .addQueryParameter("key", target.key)
            .addQueryParameter("offset", offset.toString())
            .build()
        return send(Request.Builder().url(url).put(body).build()) { answer ->
            readable { json.decodeFromString<Upload>(answer.body.string()) }
        }
    }

    /** Hands [read] the open answer for a file: its body is the whole file. */
    fun <T> download(path: String, read: (Response) -> T): T {
        val url = root.newBuilder().addPathSegment("file").addQueryParameter("path", path).build()
        return send(Request.Builder().url(url).build(), read)
    }

    private fun <T> send(request: Request, read: (Response) -> T): T = try {
        http.newCall(request).execute().use { answer ->
            if (answer.code != 200) throw refusal(answer.code, answer.body.string())
            read(answer)
        }
    } catch (e: ServerProblem) {
        throw e
    } catch (e: IOException) {
        throw unreachable(e)
    }

    private suspend fun <T> asking(call: suspend () -> T): T = try {
        readable { call() }
    } catch (e: ClientException) {
        throw refusal(e.statusCode, (e.response as? ClientError<*>)?.body)
    } catch (e: ServerException) {
        throw refusal(e.statusCode, (e.response as? ServerError<*>)?.body)
    } catch (e: ServerProblem) {
        throw e
    } catch (e: IOException) {
        throw unreachable(e)
    }

    private inline fun <T> readable(read: () -> T): T = try {
        read()
    } catch (e: SerializationException) {
        throw ServerProblem(200, "The server's answer makes no sense to this version of the app", e)
    } catch (e: UnsupportedOperationException) {  // the generated client's word for a redirect
        throw ServerProblem(300, "Something other than the server answered", e)
    }

    private fun refusal(status: Int, body: Any?): ServerProblem {
        val detail = try {
            json.decodeFromString<Problem>(body.toString()).detail
        } catch (e: SerializationException) {
            "The server answered $status"  // not a Problem, so not from an operation in v1
        }
        return ServerProblem(status, detail)
    }

    private fun unreachable(e: IOException) =
        ServerProblem(null, "Can't reach ${root.host}: ${e.message ?: e.javaClass.simpleName}", e)

    private companion object {
        val OCTETS = "application/octet-stream".toMediaType()

        val json = Serializer.run {
            // The server refuses a null where a member may only be left out
            kotlinxSerializationJsonConfiguration = { explicitNulls = false }
            kotlinxSerializationJson
        }
    }
}
