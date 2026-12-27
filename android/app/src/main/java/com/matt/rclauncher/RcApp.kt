package com.matt.rclauncher

import android.app.Application
import android.content.Context
import android.os.Build
import android.util.Log
import java.io.IOException
import java.security.GeneralSecurityException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import okhttp3.HttpUrl

/** What the screens and the transfer service share. */
class RcApp : Application() {
    private val pairings by lazy { PairingStore(this) }
    private val http by lazy { phoneHttp() }
    private val current = MutableStateFlow<Server?>(null)
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)

    /** The tests put their own Google here: an emulator has no account. */
    internal var google: suspend (activity: Context, clientId: String, nonce: String) -> String = ::askGoogle

    /** The paired server, or null while this phone is not paired. */
    internal val server: StateFlow<Server?> = current.asStateFlow()

    internal val choices by lazy { ChoicesStore(this) }

    override fun onCreate() {
        super.onCreate()
        current.value = pairings.load()?.let(::connect)
    }

    /** The server these would reach, for trying them before [pair] keeps them. */
    internal fun connect(pairing: Pairing) = Server(pairing, http)

    /** @throws PhoneProblem when the phone cannot encrypt the token or write it down */
    internal fun pair(pairing: Pairing) {
        keep(pairing)
        change(connect(pairing))
    }

    private fun keep(pairing: Pairing) = try {
        pairings.save(pairing)
    } catch (e: GeneralSecurityException) {
        throw PhoneProblem("This phone cannot keep the token safe: ${e.message}", e)
    } catch (e: IOException) {
        throw PhoneProblem("This phone cannot keep the token: ${e.message}", e)
    }

    /** Pairs with [server] by a sign-in, with a new token. */
    internal suspend fun signIn(activity: Context, server: HttpUrl) = signIn(activity, server, ::pair)

    /** Gives the paired computer a new token and ends the old one. Transfers go on. */
    internal suspend fun signInAgain(activity: Context) {
        val server = current.value ?: return
        signIn(activity, server.pairing.server) { newer ->
            if (server !== current.value) throw PhoneProblem("This phone left that computer meanwhile")
            keep(newer)
            val older = server.pairing
            server.renew(newer)
            end(older)
        }
    }

    /** Has [take] take the new token once it works. A token that is not taken is ended again. */
    private suspend fun signIn(activity: Context, server: HttpUrl, take: (Pairing) -> Unit) {
        val newer = Pairing(server, newDeviceToken())
        connect(newer).signIn(Build.MODEL) { clientId, nonce -> google(activity, clientId, nonce) }
        try {
            take(newer)
        } catch (e: PhoneProblem) {
            end(newer)
            throw e
        }
    }

    /** Leaves the paired computer, which then takes this phone's token no more. */
    internal fun signOut() {
        current.value?.let { end(it.pairing) }
        unpair()
    }

    /** Only tried: the computer may be out of reach, and then the token ends by its date. */
    private fun end(pairing: Pairing) {
        scope.launch {
            try {
                connect(pairing).endPairing()
            } catch (e: ServerProblem) {
                Log.w("rc-pairing", "the old token is not ended: ${e.message}")
            }
        }
    }

    internal fun unpair() {
        pairings.forget()
        change(null)
    }

    /** What waits was queued for the computer that is paired now. [TransferService] ends the
     *  file on its way. */
    private fun change(server: Server?) {
        Transfers.batch.update(Batch::drop)
        current.value = server
    }

    /** What to offer in the address field of a phone that is not paired. */
    internal fun likelyServer(): String = pairings.lastServer() ?: BuildConfig.RC_HOST.takeIf { serverUrl(it) != null }.orEmpty()
}
