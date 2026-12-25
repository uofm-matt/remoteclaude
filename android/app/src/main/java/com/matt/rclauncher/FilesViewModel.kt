package com.matt.rclauncher

import android.app.Application
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.SavedStateHandle
import androidx.lifecycle.viewModelScope
import com.matt.rclauncher.api.models.Entry
import com.matt.rclauncher.api.models.Folder
import kotlinx.coroutines.Job
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.drop
import kotlinx.coroutines.flow.receiveAsFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

internal data class FilesState(
    val path: String = "",
    val folder: Folder? = null,
    val problem: ServerProblem? = null,
    val loading: Boolean = false,
)

/** The files screen: one folder of the share. */
internal class FilesViewModel(application: Application, private val saved: SavedStateHandle) : AndroidViewModel(application) {
    private val app = application as RcApp
    // Kept when Android ends the app behind the file picker: the picked files go to this folder.
    private val current = MutableStateFlow(FilesState(saved[PATH] ?: ""))
    val state: StateFlow<FilesState> = current.asStateFlow()
    private val said = Channel<String>(Channel.BUFFERED)
    val messages = said.receiveAsFlow()
    private var reading: Job? = null

    init {
        viewModelScope.launch { app.server.drop(1).collect { open("") } }
    }

    fun open(path: String) {
        saved[PATH] = path
        current.value = FilesState(path)
        refresh()
    }

    /** The newest one wins: an answer about a folder that was left, or an older one, is dropped. */
    fun refresh() {
        reading?.cancel()
        val server = app.server.value ?: return
        reading = viewModelScope.launch {
            current.update { it.copy(loading = true) }
            try {
                val folder = server.folder(current.value.path)
                current.update { it.copy(folder = folder, problem = null, loading = false) }
            } catch (e: ServerProblem) {
                current.update { it.copy(problem = e, loading = false) }
            }
        }
    }

    fun delete(entry: Entry) {
        val server = app.server.value ?: return
        val path = join(current.value.path, entry.name)
        viewModelScope.launch {
            try {
                server.delete(path)
                said.send("deleted ${entry.name}")
            } catch (e: ServerProblem) {
                // the answer to a delete that worked can get lost, and OkHttp then asks again
                said.send(if (e.status == 404) "${entry.name} was already gone" else "\u2717 ${entry.name}: ${e.message}")
            }
            refresh()
        }
    }

    private companion object {
        const val PATH = "path"
    }
}
