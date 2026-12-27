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
import androidx.compose.runtime.LaunchedEffect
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
internal fun SettingsDialog(
    app: RcApp, state: LauncherState, onChange: (SettingsRequest) -> Unit, onFolders: () -> Unit, onClose: () -> Unit,
) {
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
                    TextButton(onFolders) { Text("Project folders\u2026") }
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
        dismissButton = { TextButton({ onClose(); app.signOut() }) { Text("Pair again") } },
    )
}

@Composable
private fun Toggle(text: String, on: Boolean, enabled: Boolean, onChange: (Boolean) -> Unit) =
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        Text(text, Modifier.weight(1f))
        Switch(on, onChange, Modifier.semantics { contentDescription = text }, enabled = enabled)
    }

/** The folders projects come from besides the main one. The computer says which may come and go. */
@Composable
internal fun RootsDialog(model: LauncherViewModel, state: LauncherState, onClose: () -> Unit) {
    LaunchedEffect(model) { model.readRoots() }
    val idle = LauncherViewModel.ROOTS !in state.busy
    val roots = state.roots
    AlertDialog(
        onDismissRequest = onClose,
        title = { Text("Project folders") },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), Arrangement.spacedBy(4.dp)) {
                when {
                    roots == null -> Text(if (idle) "The computer did not list them." else "asking\u2026")
                    roots.roots.isEmpty() && roots.offered.isEmpty() ->
                        Text("None. RC_ROOT_PARENTS on the computer says which folders this app may add.")
                }
                for (root in roots?.roots.orEmpty()) {
                    FolderRow(root.path, "Remove".takeIf { root.removable }, idle) { model.removeRoot(root.path) }
                }
                for (path in roots?.offered.orEmpty()) FolderRow(path, "Add", idle) { model.addRoot(path) }
            }
        },
        confirmButton = { TextButton(onClose) { Text("Done") } },
    )
}

@Composable
private fun FolderRow(path: String, action: String?, enabled: Boolean, onClick: () -> Unit) =
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        Text(path, Modifier.weight(1f), style = MaterialTheme.typography.bodyMedium)
        if (action != null) {
            TextButton(onClick, Modifier.semantics { contentDescription = "$action $path" }, enabled = enabled) { Text(action) }
        }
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
