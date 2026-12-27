package com.matt.rclauncher

import android.app.Application
import android.content.Context
import androidx.activity.compose.LocalActivity
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import java.io.IOException
import kotlinx.coroutines.launch
import okhttp3.HttpUrl

/** What is typed in, and the try. Kept here when the phone is turned: the computer shows the
 *  token only once. It is never written to disk, as a saved screen would be. */
internal class PairViewModel(application: Application) : AndroidViewModel(application) {
    private val app = application as RcApp
    var address by mutableStateOf(app.likelyServer())
    var token by mutableStateOf("")
    var problem by mutableStateOf<String?>(null)
        private set
    var trying by mutableStateOf(false)
        private set

    fun signIn(activity: Context) = attempt { server -> app.signIn(activity, server) }

    fun connect() {
        val device = deviceToken(token)
        attempt(if (device == null) "That is not a device token. It starts with rcd_" else null) { server ->
            val pairing = Pairing(server, device!!)
            try {
                app.connect(pairing).status()
            } catch (e: ServerProblem) {
                throw if (e.status == 401) ServerProblem(401, "The server does not know this token", e) else e
            }
            app.pair(pairing)
        }
    }

    /** One at a time: a second tap can come before the buttons are off. */
    private fun attempt(wrong: String? = null, pair: suspend (HttpUrl) -> Unit) {
        if (trying) return
        val server = serverUrl(address)
        problem = if (server == null) "The address has to be https, like https://192.168.1.10:8788" else wrong
        if (server == null || problem != null) return
        trying = true
        viewModelScope.launch {
            try {
                pair(server)
                token = ""
            } catch (e: IOException) {  // the server's side or the phone's
                problem = e.message
            } finally {
                trying = false
            }
        }
    }
}

/** Asks for the computer, and for a sign-in or a token that it takes. */
@Composable
internal fun PairScreen(model: PairViewModel) {
    val activity = LocalActivity.current
    Scaffold { inside ->
        Column(
            Modifier.padding(inside).imePadding().verticalScroll(rememberScrollState()).padding(24.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Text("Pair this phone", style = MaterialTheme.typography.headlineSmall)
            OutlinedTextField(
                model.address, { model.address = it }, Modifier.fillMaxWidth(), singleLine = true,
                label = { Text("Server address") },
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, autoCorrectEnabled = false),
            )
            Button({ activity?.let(model::signIn) }, Modifier.fillMaxWidth(), enabled = !model.trying) { Text("Sign in with Google") }
            Text(
                "Only at home, with Tailscale off. After that it works from anywhere.",
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
            model.problem?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            HorizontalDivider()
            Text("Or run this on the computer and paste what it prints. It is shown once.")
            Text("~/.local/bin/rcgo token new phone", fontFamily = FontFamily.Monospace, color = MaterialTheme.colorScheme.secondary)
            OutlinedTextField(
                model.token, { model.token = it }, Modifier.fillMaxWidth(), singleLine = true,
                label = { Text("Device token") }, visualTransformation = PasswordVisualTransformation(),
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password, autoCorrectEnabled = false),
            )
            OutlinedButton(model::connect, Modifier.fillMaxWidth(), enabled = !model.trying) { Text(if (model.trying) "Connecting\u2026" else "Connect") }
            Text(
                "app ${BuildConfig.VERSION_NAME}",
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
    }
}
