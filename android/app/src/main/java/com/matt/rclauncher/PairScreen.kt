package com.matt.rclauncher

import android.app.Application
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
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
import java.security.GeneralSecurityException
import kotlinx.coroutines.launch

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

    fun connect() {
        val server = serverUrl(address)
        val device = deviceToken(token)
        problem = when {
            server == null -> "The address has to be https, like https://192.168.1.10:8788"
            device == null -> "That is not a device token. It starts with rcd_"
            else -> null
        }
        if (server == null || device == null) return
        trying = true
        viewModelScope.launch {
            val pairing = Pairing(server, device)
            try {
                app.connect(pairing).status()
                app.pair(pairing)
                token = ""
            } catch (e: ServerProblem) {
                problem = if (e.status == 401) "The server does not know this token" else e.message
            } catch (e: GeneralSecurityException) {
                problem = "This phone cannot keep the token safe: ${e.message}"
            } finally {
                trying = false
            }
        }
    }
}

/** Asks for the computer and this phone's token, and keeps them once the server took them. */
@Composable
internal fun PairScreen(model: PairViewModel) {
    Scaffold { inside ->
        Column(
            Modifier.padding(inside).imePadding().verticalScroll(rememberScrollState()).padding(24.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Text("Pair this phone", style = MaterialTheme.typography.headlineSmall)
            Text("On the computer, run this and paste what it prints. It is shown once.")
            Text("~/.local/bin/rcgo token new phone", fontFamily = FontFamily.Monospace, color = MaterialTheme.colorScheme.secondary)
            OutlinedTextField(
                model.address, { model.address = it }, Modifier.fillMaxWidth(), singleLine = true,
                label = { Text("Server address") },
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, autoCorrectEnabled = false),
            )
            OutlinedTextField(
                model.token, { model.token = it }, Modifier.fillMaxWidth(), singleLine = true,
                label = { Text("Device token") }, visualTransformation = PasswordVisualTransformation(),
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password, autoCorrectEnabled = false),
            )
            model.problem?.let { Text(it, color = MaterialTheme.colorScheme.error) }
            Button(model::connect, Modifier.fillMaxWidth(), enabled = !model.trying) { Text(if (model.trying) "Connecting\u2026" else "Connect") }
            Text(
                "app ${BuildConfig.VERSION_NAME}",
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
    }
}
