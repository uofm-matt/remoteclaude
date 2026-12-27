package com.matt.rclauncher

import android.content.Context
import androidx.credentials.CredentialManager
import androidx.credentials.GetCredentialRequest
import androidx.credentials.exceptions.GetCredentialException
import com.google.android.libraries.identity.googleid.GetSignInWithGoogleOption
import com.google.android.libraries.identity.googleid.GoogleIdTokenCredential
import com.google.android.libraries.identity.googleid.GoogleIdTokenParsingException
import com.matt.rclauncher.api.models.PairingRequest

/**
 * Signs in at a computer that does not know this server's token yet. When it returns, the token
 * works there. [askGoogle] gets a client id and a nonce, and gives Google's ID token for them.
 */
internal suspend fun Server.signIn(name: String, askGoogle: suspend (clientId: String, nonce: String) -> String) {
    val (start, certificate) = try {
        startPairing()
    } catch (e: ServerProblem) {
        throw if (e.status == 401) ServerProblem(401, "The computer is not set up for signing in with Google", e) else e
    }
    val nonce = pairingNonce(certificate, start.challenge, pairing.token)
    finishPairing(PairingRequest(start.challenge, askGoogle(start.googleClientId, nonce), name))
}

/** Shows Google's own sheet over [activity]. @throws PhoneProblem when no ID token comes of it */
internal suspend fun askGoogle(activity: Context, clientId: String, nonce: String): String {
    val option = GetSignInWithGoogleOption.Builder(clientId).setNonce(nonce).build()
    val request = GetCredentialRequest.Builder().addCredentialOption(option).build()
    return try {
        GoogleIdTokenCredential.createFrom(CredentialManager.create(activity).getCredential(activity, request).credential.data).idToken
    } catch (e: GetCredentialException) {  // also when the person closes the sheet
        throw PhoneProblem("Google did not sign you in: ${e.message ?: e.type}", e)
    } catch (e: GoogleIdTokenParsingException) {
        throw PhoneProblem("Google's answer makes no sense to this version of the app", e)
    }
}
