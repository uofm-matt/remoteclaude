package com.matt.rclauncher

import androidx.activity.compose.LocalActivity
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.repeatOnLifecycle
import com.matt.rclauncher.api.models.LoginState
import com.matt.rclauncher.api.models.Project
import com.matt.rclauncher.api.models.Session
import com.matt.rclauncher.api.models.SessionKind
import com.matt.rclauncher.api.models.SessionState
import com.matt.rclauncher.api.models.Status
import com.matt.rclauncher.api.models.StopRequest
import java.time.OffsetDateTime
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.launch

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun LauncherScreen(model: LauncherViewModel, app: RcApp, onFiles: () -> Unit) {
    val state by model.state.collectAsStateWithLifecycle()
    val choices by app.choices.state.collectAsStateWithLifecycle()
    var filter by rememberSaveable { mutableStateOf("") }
    var settings by rememberSaveable { mutableStateOf(false) }
    var naming by rememberSaveable { mutableStateOf(false) }
    var folders by rememberSaveable { mutableStateOf(false) }
    var closing by rememberSaveable { mutableStateOf<Pair<String, StopRequest.Kind>?>(null) }
    var pulled by remember { mutableStateOf(false) }
    val snacks = remember { SnackbarHostState() }
    val scope = rememberCoroutineScope()
    val owner = LocalLifecycleOwner.current
    val activity = LocalActivity.current

    LaunchedEffect(owner) { owner.repeatOnLifecycle(Lifecycle.State.RESUMED) { model.poll() } }
    LaunchedEffect(model) { model.messages.collectLatest { snacks.show(it) } }

    val status = state.status
    val projects = status?.projects.orEmpty()
    val bands = remember(projects, choices, filter) { bands(projects, choices, filter) }
    val fresh = newProjectName(filter, projects)

    fun launch(project: String) {
        filter = ""
        model.launch(project)
    }

    fun create(name: String) {
        filter = ""
        model.create(name)
    }

    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text(status?.host ?: "Remote Control", maxLines = 1, overflow = TextOverflow.Ellipsis) },
                actions = {
                    TextButton(onFiles) { Text("files") }
                    TextButton({ settings = true }, enabled = status != null || state.problem != null) { Text("settings") }
                },
            )
        },
        snackbarHost = { SnackbarHost(snacks) },
    ) { inside ->
        PullToRefreshBox(
            isRefreshing = pulled,
            onRefresh = { scope.launch { pulled = true; try { model.refresh() } finally { pulled = false } } },
            modifier = Modifier.padding(inside).fillMaxSize(),
        ) {
            LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(12.dp, 0.dp, 12.dp, 48.dp)) {
                state.problem?.let { item(key = "problem") { Banner(it.explained()) } }
                val ends = status?.signInEnds(OffsetDateTime.now())
                if (ends != null || state.problem?.status == 401) {
                    item(key = "sign in") {
                        if (ends != null) Quiet("This phone is signed in until ${DAY.format(ends.atZoneSameInstant(ZoneId.systemDefault()))}. You can sign in again at home.")
                        TextButton({ activity?.let(model::signInAgain) }, enabled = LauncherViewModel.SIGN_IN !in state.busy) { Text("Sign in again") }
                    }
                }
                if (status == null) {
                    if (state.problem == null) item(key = "wait") { Quiet("connecting\u2026") }
                    return@LazyColumn
                }
                if (status.login == LoginState.logged_out) {
                    item(key = "login") { Banner("Claude is logged out on the computer, so new sessions will fail. Run claude /login there.") }
                }
                item(key = "find") {
                    Find(filter, { filter = it }, onNew = { naming = true }) {
                        val found = bands[Band.All]?.firstOrNull()
                        if (filter.isNotBlank() && found != null) launch(found.id) else fresh?.let(::create)
                    }
                    ModelPicker(status, state.model, model::pick)
                }
                for ((band, members) in bands) {
                    // a search would hide its own results in a closed band
                    val open = filter.isNotBlank() || band !in choices.collapsed
                    item(key = band.name) {
                        val count = if (band == Band.All && filter.isNotBlank()) "${members.size} of ${projects.size}" else "${members.size}"
                        BandTitle(band, count, open) { app.choices.update { it.toggle(band) } }
                    }
                    if (open) items(members, key = { "${band.name}/${it.id}" }) { project ->
                        ProjectRow(
                            project, project.id in choices.pinned, state.busy[project.id],
                            onLaunch = { launch(project.id) },
                            onPin = { app.choices.update { it.togglePin(project.id) } },
                            onStop = { kind ->
                                if (kind == StopRequest.Kind.launcher) model.stop(project.id, kind) else closing = project.id to kind
                            },
                        )
                    }
                }
                fresh?.let { name ->
                    item(key = "create") {
                        Text(
                            "+ create and start \u201c$name\u201d",
                            Modifier.fillMaxWidth().padding(vertical = 3.dp).clip(ROW).border(1.dp, MaterialTheme.colorScheme.outlineVariant, ROW)
                                .clickable { create(name) }.padding(16.dp),
                            fontFamily = FontFamily.Monospace,
                        )
                    }
                }
                if (bands[Band.All].isNullOrEmpty() && fresh == null) item(key = "none") { Quiet(if (filter.isBlank()) "no projects" else "no match") }
                if (status.truncated == true) item(key = "cut") { Quiet("There are more projects than the server lists") }
                if (choices.pinned.isEmpty() && projects.size > 8) item(key = "hint") { Quiet("long-press a project to pin it") }
            }
        }
    }

    if (settings) SettingsDialog(app, state, model::change, onFolders = { settings = false; folders = true }) { settings = false }
    if (folders) RootsDialog(model, state) { folders = false }
    if (naming) NewProjectDialog(projects, filter, ::create) { naming = false }
    closing?.let { (project, kind) ->
        AlertDialog(
            onDismissRequest = { closing = null },
            title = { Text(if (kind == StopRequest.Kind.desk) "Close $project at the desk?" else "Close $project?") },
            text = { Text("This app did not start this session. Someone opened it on the computer itself.") },
            confirmButton = { TextButton({ closing = null; model.stop(project, kind) }) { Text("Close it") } },
            dismissButton = { TextButton({ closing = null }) { Text("Keep it") } },
        )
    }
}

private val DAY = DateTimeFormatter.ofPattern("MMMM d")
internal val ROW = RoundedCornerShape(11.dp)

/** Shows [message] at once: the newest matters more than one that is still up. */
internal suspend fun SnackbarHostState.show(message: String) {
    currentSnackbarData?.dismiss()
    showSnackbar(message)
}

internal fun ServerProblem.explained(): String =
    if (status == 401) "The server does not know this phone's token any more. Sign in again on the first screen, or pair again in its settings." else message.orEmpty()

@Composable
internal fun Banner(text: String) = Text(
    text,
    Modifier.fillMaxWidth().padding(vertical = 6.dp).clip(ROW).background(MaterialTheme.colorScheme.errorContainer).padding(12.dp),
    color = MaterialTheme.colorScheme.onErrorContainer, style = MaterialTheme.typography.bodyMedium,
)

@Composable
internal fun Quiet(text: String) = Text(
    text, Modifier.padding(16.dp), color = MaterialTheme.colorScheme.onSurfaceVariant, style = MaterialTheme.typography.bodySmall,
)

@Composable
private fun Find(filter: String, onFilter: (String) -> Unit, onNew: () -> Unit, onGo: () -> Unit) {
    val focus = LocalFocusManager.current
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        OutlinedTextField(
            filter, onFilter, Modifier.weight(1f), singleLine = true, placeholder = { Text("filter projects\u2026") },
            trailingIcon = if (filter.isEmpty()) null else ({ TextButton({ onFilter("") }) { Text("\u2715", Modifier.semantics { contentDescription = "clear the filter" }) } }),
            keyboardOptions = KeyboardOptions(autoCorrectEnabled = false, imeAction = ImeAction.Go),
            keyboardActions = KeyboardActions(onGo = { focus.clearFocus(); onGo() }),
        )
        TextButton(onNew) { Text("+", Modifier.semantics { contentDescription = "new project" }, style = MaterialTheme.typography.headlineSmall) }
    }
}

@Composable
private fun ModelPicker(status: Status, picked: String?, onPick: (String?) -> Unit) {
    var open by remember { mutableStateOf(false) }
    fun label(id: String) = status.models.firstOrNull { it.id == id }?.label ?: id
    Box {
        TextButton({ open = true }) { Text("launch on ${label(picked ?: status.defaultModel)} \u25BE") }
        DropdownMenu(open, { open = false }) {
            for (model in status.models) {
                val default = model.id == status.defaultModel
                DropdownMenuItem(
                    { Text(if (default) "${model.label} (default)" else model.label) },
                    { open = false; onPick(model.id.takeUnless { default }) },
                )
            }
        }
    }
}

@Composable
private fun BandTitle(band: Band, count: String, open: Boolean, onClick: () -> Unit) = Text(
    "${if (open) "\u25BE" else "\u25B8"} ${band.title}  $count",
    Modifier.fillMaxWidth().clickable(onClick = onClick).padding(start = 6.dp, top = 18.dp, bottom = 8.dp),
    color = MaterialTheme.colorScheme.onSurfaceVariant, style = MaterialTheme.typography.labelLarge,
)

@Composable
private fun ProjectRow(
    project: Project, pinned: Boolean, busy: String?,
    onLaunch: () -> Unit, onPin: () -> Unit, onStop: (StopRequest.Kind) -> Unit,
) {
    val session = project.session
    val quiet = MaterialTheme.colorScheme.onSurfaceVariant
    Row(
        Modifier.fillMaxWidth().padding(vertical = 3.dp).clip(ROW).background(MaterialTheme.colorScheme.surfaceContainer)
            .combinedClickable(onLongClickLabel = if (pinned) "unpin" else "pin", onLongClick = onPin, onClick = onLaunch)
            .heightIn(min = 52.dp).padding(start = 14.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        if (busy != null) CircularProgressIndicator(Modifier.size(12.dp), strokeWidth = 2.dp) else Dot(session)
        Text(
            if (pinned) "\u2605 ${project.id}" else project.id, Modifier.weight(1f),
            color = MaterialTheme.colorScheme.secondary, fontFamily = FontFamily.Monospace,
            maxLines = 1, overflow = TextOverflow.Ellipsis,
        )
        project.git?.let {
            Text(
                if (it.dirty) "${it.branch} \u25CF" else it.branch, Modifier.widthIn(max = 110.dp),
                color = if (it.dirty) Accents.amber else quiet, style = MaterialTheme.typography.labelSmall,
                maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
        }
        (busy ?: session?.label())?.let { Text(it, color = quiet, style = MaterialTheme.typography.labelMedium) }
        val kind = when (session?.kind) {
            SessionKind.launcher -> StopRequest.Kind.launcher
            SessionKind.desk -> StopRequest.Kind.desk
            SessionKind.external -> StopRequest.Kind.external
            else -> null  // none, or a kind that a newer server knows
        }
        if (kind != null && busy == null) {
            TextButton({ onStop(kind) }) { Text("\u2715", Modifier.semantics { contentDescription = "close ${project.id}" }, color = quiet) }
        } else {
            Box(Modifier.size(4.dp))
        }
    }
}

@Composable
private fun Dot(session: Session?) {
    val color = when {
        session == null -> Color.Transparent
        session.state == SessionState.waiting -> Accents.amber
        session.kind == SessionKind.launcher -> Accents.green
        session.kind == SessionKind.desk -> Accents.blue
        else -> Accents.violet
    }
    Box(
        Modifier.size(12.dp).clip(CircleShape).background(color)
            .border(1.5.dp, if (session == null) MaterialTheme.colorScheme.outline else color, CircleShape),
    )
}
