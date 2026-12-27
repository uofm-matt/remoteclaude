package com.matt.rclauncher

import android.app.Application
import android.content.Context
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import com.matt.rclauncher.api.models.ProjectResult
import com.matt.rclauncher.api.models.Roots
import com.matt.rclauncher.api.models.SettingsRequest
import com.matt.rclauncher.api.models.Status
import com.matt.rclauncher.api.models.StopRequest
import java.io.IOException
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.receiveAsFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

internal data class LauncherState(
    /** The last answer, which stays on screen while later ones fail. */
    val status: Status? = null,
    val problem: ServerProblem? = null,
    /** The projects with a request on its way, and what it does. */
    val busy: Map<String, String> = emptyMap(),
    /** The model a launch asks for, or null for the server's default. Not kept: a costly one
     *  picked last week should not be used by accident. */
    val model: String? = null,
    /** The folders projects come from, once they were asked for. */
    val roots: Roots? = null,
)

/** The launcher screen: the status, asked every 5 seconds, and what a tap does. */
internal class LauncherViewModel(application: Application) : AndroidViewModel(application) {
    private val app = application as RcApp
    private val current = MutableStateFlow(LauncherState())
    val state: StateFlow<LauncherState> = current.asStateFlow()
    private val said = Channel<String>(Channel.BUFFERED)
    val messages = said.receiveAsFlow()

    // Requests for the status are numbered, and one numbered [shown] or less is too old to show.
    // Both are read and written on the main thread.
    private var asked = 0
    private var shown = 0

    init {
        viewModelScope.launch { app.server.collect { current.value = LauncherState() } }
    }

    /** Runs until it is cancelled, which is when the screen goes out of sight. */
    suspend fun poll() {
        while (true) {
            refresh()
            delay(POLL_MS)
        }
    }

    suspend fun refresh() {
        val server = app.server.value ?: return
        val mine = ++asked
        fun show(change: (LauncherState) -> LauncherState) {
            if (server !== app.server.value || mine <= shown) return
            shown = mine
            current.update(change)
        }
        try {
            val result = server.status()
            show { it.copy(status = result, problem = null) }
        } catch (e: ServerProblem) {
            show { it.copy(problem = e) }
        }
    }

    fun pick(model: String?) = current.update { it.copy(model = model) }

    fun launch(project: String) = act(project, "starting\u2026") { server -> start(server, project) }

    fun create(name: String) = act(name, "creating\u2026") { server ->
        show(server, server.create(name))
        start(server, name)
    }

    fun stop(project: String, kind: StopRequest.Kind) = act(project, "closing\u2026") { server ->
        val result = server.stop(project, kind)
        show(server, result)
        say(if (result.changed) "\u2715 closed $project" else "$project was already closed")
    }

    fun change(settings: SettingsRequest) = act(SETTINGS, "saving\u2026") { server ->
        server.change(settings)
        shown = asked
        refresh()
    }

    fun signInAgain(activity: Context) = act(SIGN_IN, "signing in\u2026") {
        app.signInAgain(activity)
        say("\u2713 signed in")
        shown = asked
        refresh()
    }

    fun readRoots() = changeRoots { }

    fun addRoot(path: String) = changeRoots { it.addRoot(path) }

    fun removeRoot(path: String) = changeRoots { it.removeRoot(path) }

    private fun changeRoots(change: suspend (Server) -> Unit) = act(ROOTS, "asking\u2026") { server ->
        try {
            change(server)
        } catch (e: ServerProblem) {
            if (e.status != null) showRoots(server)  // a refusal: the list was out of date
            throw e
        }
        showRoots(server)
    }

    private suspend fun showRoots(server: Server) {
        val roots = server.roots()
        if (server === app.server.value) current.update { it.copy(roots = roots) }
        shown = asked
        refresh()  // the projects in them come and go too
    }

    private suspend fun start(server: Server, project: String) {
        val model = current.value.model
        val result = server.launch(project, model)
        show(server, result)
        if (result.changed) {
            app.choices.update { it.launched(project) }
            val label = current.value.status?.models?.firstOrNull { it.id == model }?.label
            say("\u2713 launched $project" + label?.let { " on $it" }.orEmpty())
        } else {
            say("$project is already live" + if (model == null) "" else ", so its model stays as it is")
        }
    }

    /** One request per project at a time: a second tap while the first is out does nothing. */
    private fun act(project: String, doing: String, request: suspend (Server) -> Unit) {
        val server = app.server.value ?: return
        if (project in current.value.busy) return
        current.update { it.copy(busy = it.busy + (project to doing)) }
        viewModelScope.launch {
            try {
                request(server)
            } catch (e: IOException) {  // the server's side or the phone's
                if (server === app.server.value) say("\u2717 $project: ${e.message}")
            } finally {
                current.update { it.copy(busy = it.busy - project) }
            }
        }
    }

    private fun show(server: Server, result: ProjectResult) {
        if (server !== app.server.value) return
        shown = asked  // a status that was asked for before this answer may not know of it
        current.update { it.copy(status = it.status?.with(result.project)) }
    }

    private fun say(message: String) {
        said.trySend(message)
    }

    companion object {
        const val POLL_MS = 5000L
        // no project's name has a space
        const val SETTINGS = "the settings"
        const val ROOTS = "the project folders"
        const val SIGN_IN = "signing in"
    }
}
