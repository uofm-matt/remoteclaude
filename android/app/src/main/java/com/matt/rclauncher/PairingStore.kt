package com.matt.rclauncher

import android.content.Context
import android.net.Uri
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import android.util.Log
import androidx.core.content.edit
import java.io.File
import java.io.IOException
import java.security.GeneralSecurityException
import java.security.KeyStore
import java.security.ProviderException
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * Keeps the pairing across restarts. The token is encrypted with a key that never leaves the
 * phone's Keystore, so a copy of the app's files is not enough to use it.
 */
internal class PairingStore(private val context: Context) {
    private val prefs = context.getSharedPreferences("pairing", Context.MODE_PRIVATE)

    fun load(): Pairing? {
        leaveWebView()
        val server = lastServer()?.let(::serverUrl) ?: return null
        val sealed = prefs.getString("token", null) ?: return null
        return try {
            Pairing(server, open(sealed))
        } catch (e: GeneralSecurityException) {  // the key is gone, so the token is too: pair again
            Log.w(TAG, "the saved token cannot be read", e)
            null
        }
    }

    /** When it returns, the pairing is on disk.
     *  @throws GeneralSecurityException when the Keystore does not work, not even with a new key
     *  @throws IOException when it cannot be written, and then the next start finds the one before */
    fun save(pairing: Pairing) {
        val sealed = try {
            seal(pairing.token)
        } catch (e: GeneralSecurityException) {
            Log.w(TAG, "the key is damaged, so make another", e)
            keystore { store().deleteEntry(ALIAS) }
            seal(pairing.token)
        }
        // not edit { }, which writes later and does not say how that went
        val kept = prefs.edit().putString("server", pairing.address).putString("token", sealed).commit()
        if (!kept) throw IOException("the phone's storage took nothing")
    }

    /** Keeps the address, which the next pairing most likely needs again. */
    fun forget() = prefs.edit { remove("token") }

    /** The address used last, by this app or by its web view days. */
    fun lastServer(): String? = prefs.getString("server", null)

    /** Versions before 2026-12-25 were a web view with the launcher's own token in its address
     *  and its cookie. That token opens everything and this version cannot use it. */
    private fun leaveWebView() {
        val old = context.getSharedPreferences("rc", Context.MODE_PRIVATE)
        val url = old.getString("url", null)?.let(Uri::parse)
        if (url?.scheme == "https" && lastServer() == null) prefs.edit { putString("server", "https://${url.authority}") }
        File(context.dataDir, "app_webview").deleteRecursively()
        old.edit { remove("url") }
    }

    private fun store() = KeyStore.getInstance(KEYSTORE).apply { load(null) }

    private fun key(): SecretKey {
        (store().getKey(ALIAS, null) as SecretKey?)?.let { return it }
        val spec = KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
            .setKeySize(256)
            .build()
        return KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, KEYSTORE).apply { init(spec) }.generateKey()
    }

    private fun seal(text: String): String = keystore {
        val cipher = Cipher.getInstance(AES).apply { init(Cipher.ENCRYPT_MODE, key()) }
        Base64.encodeToString(cipher.iv + cipher.doFinal(text.toByteArray()), Base64.NO_WRAP)
    }

    private fun open(sealed: String): String = keystore {
        val bytes = Base64.decode(sealed, Base64.NO_WRAP)
        val iv = GCMParameterSpec(128, bytes, 0, IV_BYTES)
        val cipher = Cipher.getInstance(AES).apply { init(Cipher.DECRYPT_MODE, key(), iv) }
        cipher.doFinal(bytes, IV_BYTES, bytes.size - IV_BYTES).decodeToString()
    }

    /** A Keystore that is down, and a token that was damaged on disk, throw unchecked ones. */
    private inline fun <T> keystore(work: () -> T): T = try {
        work()
    } catch (e: ProviderException) {
        throw GeneralSecurityException(e)
    } catch (e: IllegalArgumentException) {
        throw GeneralSecurityException(e)
    }

    private companion object {
        const val TAG = "rc-pairing"
        const val KEYSTORE = "AndroidKeyStore"
        const val ALIAS = "device-token"
        const val AES = "AES/GCM/NoPadding"
        const val IV_BYTES = 12
    }
}
