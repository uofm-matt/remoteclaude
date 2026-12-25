package com.matt.rclauncher

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Slider
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.matt.rclauncher.api.models.Project
import com.matt.rclauncher.api.models.SettingsRequest
import kotlin.math.roundToInt

@Composable
internal fun SettingsDialog(app: RcApp, state: LauncherState, onChange: (SettingsRequest) -> Unit, onClose: () -> Unit) {
    val choices by app.choices.state.collectAsStateWithLifecycle()
    AlertDialog(
        onDismissRequest = onClose,
        title = { Text("Settings") },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), Arrangement.spacedBy(12.dp)) {
                state.status?.settings?.let { stored ->
                    val idle = LauncherViewModel.SETTINGS !in state.busy
                    Toggle("Fork the conversation on resume (branch, not continue)", stored.fork, idle && !stored.worktree) {
                        onChange(SettingsRequest(fork = it))
                    }
                    Toggle("Isolate each session in its own git worktree", stored.worktree, idle) {
                        onChange(SettingsRequest(worktree = it))
                    }
                }
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    Text("Theme", Modifier.weight(1f))
                    Slider(
                        choices.theme.ordinal.toFloat(),
                        { at -> app.choices.update { it.copy(theme = Theme.entries[at.roundToInt()]) } },
                        Modifier.width(110.dp).semantics { contentDescription = "theme" },
                        valueRange = 0f..2f, steps = 1,
                    )
                    Text(choices.theme.name.lowercase(), Modifier.width(40.dp))
                }
                val server by app.server.collectAsStateWithLifecycle()
                Text(
                    listOfNotNull("app ${BuildConfig.VERSION_NAME}", state.status?.let { "server ${it.build}" }, server?.address).joinToString("\n"),
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
        },
        confirmButton = { TextButton(onClose) { Text("Done") } },
        dismissButton = { TextButton({ onClose(); app.unpair() }) { Text("Pair again") } },
    )
}

@Composable
private fun Toggle(text: String, on: Boolean, enabled: Boolean, onChange: (Boolean) -> Unit) =
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        Text(text, Modifier.weight(1f))
        Switch(on, onChange, Modifier.semantics { contentDescription = text }, enabled = enabled)
    }

@Composable
internal fun NewProjectDialog(projects: List<Project>, typed: String, onCreate: (String) -> Unit, onClose: () -> Unit) {
    var name by rememberSaveable { mutableStateOf(typed.trim()) }
    val free = newProjectName(name, projects)
    val problem = when {
        name.isBlank() || free != null -> null
        isProjectName(name.trim()) -> "$name already exists. Tap it in the list to start it."
        else -> "Use letters, digits, - and _, and start with a letter or a digit."
    }
    AlertDialog(
        onDismissRequest = onClose,
        title = { Text("New project") },
        text = {
            OutlinedTextField(
                name, { name = it }, Modifier.fillMaxWidth(), singleLine = true, label = { Text("Name") },
                isError = problem != null, supportingText = problem?.let { { Text(it) } },
                keyboardOptions = KeyboardOptions(autoCorrectEnabled = false),
            )
        },
        confirmButton = { TextButton({ free?.let { onClose(); onCreate(it) } }, enabled = free != null) { Text("Create and start") } },
        dismissButton = { TextButton(onClose) { Text("Cancel") } },
    )
}
