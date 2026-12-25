package com.matt.rclauncher

import android.content.ActivityNotFoundException
import android.content.Context
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarDuration
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.SnackbarResult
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
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.matt.rclauncher.api.models.Entry
import java.time.ZoneId
import kotlinx.coroutines.launch

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun FilesScreen(model: FilesViewModel, choices: ChoicesStore, onClose: () -> Unit) {
    val state by model.state.collectAsStateWithLifecycle()
    val sort = choices.value.collectAsStateWithLifecycle().value.sort
    val batch by Transfers.batch.collectAsStateWithLifecycle()
    var deleting by remember { mutableStateOf<Entry?>(null) }
    val snacks = remember { SnackbarHostState() }
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val pick = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { picked ->
        if (!TransferService.upload(context, picked, state.path)) scope.launch { snacks.show(NOT_READABLE) }
    }

    LifecycleEventEffect(Lifecycle.Event.ON_RESUME) { model.refresh() }
    LaunchedEffect(model) { model.messages.collect { snacks.show(it) } }
    LaunchedEffect(model) {
        Transfers.outcomes.collect { outcome ->
            if (outcome.transfer is Transfer.Up && outcome.problem == null) model.refresh()
            launch { snacks.show(outcome, context) }  // it waits for the snackbar, and the next outcome should not
        }
    }
    BackHandler { if (state.path.isEmpty()) onClose() else model.open(parent(state.path)) }

    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text("rc-share", maxLines = 1) },
                navigationIcon = { TextButton(onClose) { Text("\u2039 projects") } },
                actions = { TextButton({ pick.launch(arrayOf("*/*")) }) { Text("+ add files") } },
            )
        },
        bottomBar = { if (batch.active) Progress(batch) { TransferService.cancel(context) } },
        snackbarHost = { SnackbarHost(snacks) },
    ) { inside ->
        PullToRefreshBox(state.loading && state.folder != null, model::refresh, Modifier.padding(inside).fillMaxSize()) {
            LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(12.dp, 0.dp, 12.dp, 48.dp)) {
                item(key = "\u0000head") {
                    Crumbs(state.path, model::open)
                    SortBar(sort) { key -> choices.update { it.copy(sort = it.sort.tapped(key)) } }
                }
                state.problem?.let { item(key = "\u0000problem") { Banner(it.explained()) } }
                val folder = state.folder
                if (folder == null) {
                    if (state.problem == null) item(key = "\u0000wait") { Quiet("loading\u2026") }
                    return@LazyColumn
                }
                items(folder.items.sorted(sort), key = { it.name }) { entry ->
                    EntryRow(
                        entry,
                        onOpen = {
                            val path = join(state.path, entry.name)
                            if (entry.isFolder) model.open(path) else TransferService.download(context, path)
                        },
                        onDelete = { deleting = entry },
                    )
                }
                if (folder.items.isEmpty()) item(key = "\u0000none") { Quiet("empty") }
                if (folder.truncated == true) item(key = "\u0000cut") { Quiet("There are more files than the server lists") }
            }
        }
    }

    deleting?.let { entry ->
        AlertDialog(
            onDismissRequest = { deleting = null },
            title = { Text("Delete ${entry.name}?") },
            confirmButton = { TextButton({ deleting = null; model.delete(entry) }) { Text("Delete") } },
            dismissButton = { TextButton({ deleting = null }) { Text("Keep") } },
        )
    }
}

private suspend fun SnackbarHostState.show(outcome: Outcome, context: Context) {
    val name = outcome.transfer.name
    val saved = outcome.saved
    when {
        outcome.problem != null -> show("\u2717 $name: ${outcome.problem}")
        saved == null -> show("\u2713 $name is in the share")
        else -> {
            currentSnackbarData?.dismiss()
            if (showSnackbar("\u2713 $name is in Downloads", "Open", duration = SnackbarDuration.Long) != SnackbarResult.ActionPerformed) return
            try {
                context.startActivity(viewIntent(saved, name))
            } catch (e: ActivityNotFoundException) {
                show("No app on this phone opens $name")
            }
        }
    }
}

@Composable
private fun Crumbs(path: String, onOpen: (String) -> Unit) = FlowRow {
    TextButton({ onOpen("") }) { Text("rc-share /") }
    val names = path.split('/').filter { it.isNotEmpty() }
    names.forEachIndexed { n, name -> TextButton({ onOpen(names.take(n + 1).joinToString("/")) }) { Text("$name /") } }
}

@Composable
private fun SortBar(sort: Sort, onSort: (SortKey) -> Unit) = Row {
    for (key in SortKey.entries) {
        val arrow = if (key != sort.key) "" else if (sort.descending) " \u2193" else " \u2191"
        TextButton({ onSort(key) }) {
            Text(key.label + arrow, color = if (key == sort.key) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

@Composable
private fun EntryRow(entry: Entry, onOpen: () -> Unit, onDelete: () -> Unit) = Row(
    Modifier.fillMaxWidth().padding(vertical = 3.dp).clip(ROW).background(MaterialTheme.colorScheme.surfaceContainer)
        // the server deletes files only
        .combinedClickable(onLongClickLabel = "delete", onLongClick = onDelete.takeUnless { entry.isFolder }, onClick = onOpen)
        .heightIn(min = 52.dp).padding(horizontal = 14.dp, vertical = 8.dp),
    verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp),
) {
    Text(
        if (entry.isFolder) "${entry.name}/" else entry.name, Modifier.weight(1f),
        color = if (entry.isFolder) Dots.launcher else MaterialTheme.colorScheme.onSurface,
        fontFamily = FontFamily.Monospace, maxLines = 2, overflow = TextOverflow.Ellipsis,
    )
    Text(entry.details(ZoneId.systemDefault()), color = MaterialTheme.colorScheme.onSurfaceVariant, style = MaterialTheme.typography.labelSmall)
}

@Composable
private fun Progress(batch: Batch, onCancel: () -> Unit) = Column(
    Modifier.fillMaxWidth().background(MaterialTheme.colorScheme.surfaceContainerHigh).navigationBarsPadding(),
) {
    LinearProgressIndicator({ batch.percent / 100f }, Modifier.fillMaxWidth())
    Row(Modifier.padding(start = 16.dp), verticalAlignment = Alignment.CenterVertically) {
        val arrow = if (batch.current is Transfer.Down) "\u2193" else "\u2191"
        Text(
            listOf(arrow, batch.place, batch.current?.name.orEmpty(), "${batch.percent}%").filter { it.isNotEmpty() }.joinToString(" "),
            Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis,
        )
        TextButton(onCancel) { Text("cancel") }
    }
}
