package com.matt.rclauncher

import android.app.Application
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update

/** What the screens and the transfer service share. */
class RcApp : Application() {
    private val pairings by lazy { PairingStore(this) }
    private val http by lazy { phoneHttp() }
    private val current = MutableStateFlow<Server?>(null)

    /** The paired server, or null while this phone is not paired. */
    internal val server: StateFlow<Server?> = current.asStateFlow()

    internal val choices by lazy { ChoicesStore(this) }

    override fun onCreate() {
        super.onCreate()
        current.value = pairings.load()?.let(::connect)
    }

    /** The server these would reach, for trying them before [pair] keeps them. */
    internal fun connect(pairing: Pairing) = Server(pairing, http)

    /** @throws java.security.GeneralSecurityException when the phone cannot encrypt the token */
    internal fun pair(pairing: Pairing) {
        pairings.save(pairing)
        change(connect(pairing))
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
