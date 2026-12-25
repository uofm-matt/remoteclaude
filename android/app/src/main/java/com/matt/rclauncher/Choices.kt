package com.matt.rclauncher

import android.content.Context
import android.util.Log
import androidx.core.content.edit
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.Json

private const val MAX_PINNED = 20
private const val MAX_RECENT = 6

internal enum class Theme { Light, Auto, Dark }

/** What a person set on this phone. The server knows none of it. */
@Serializable
internal data class Choices(
    val pinned: List<String> = emptyList(),
    val recent: List<String> = emptyList(),
    val collapsed: Set<Band> = emptySet(),
    val theme: Theme = Theme.Auto,
    val sort: Sort = Sort(),
) {
    fun togglePin(project: String) =
        copy(pinned = if (project in pinned) pinned - project else (pinned + project).takeLast(MAX_PINNED))

    fun launched(project: String) = copy(recent = (listOf(project) + (recent - project)).take(MAX_RECENT))

    fun toggle(band: Band) = copy(collapsed = if (band in collapsed) collapsed - band else collapsed + band)
}

internal class ChoicesStore(context: Context) {
    private val prefs = context.getSharedPreferences("choices", Context.MODE_PRIVATE)
    private val json = Json { ignoreUnknownKeys = true }
    private val current = MutableStateFlow(load())
    val state: StateFlow<Choices> = current.asStateFlow()

    fun update(change: (Choices) -> Choices) {
        current.value = change(current.value)
        prefs.edit { putString("json", json.encodeToString(current.value)) }
    }

    private fun load(): Choices = try {
        prefs.getString("json", null)?.let { json.decodeFromString<Choices>(it) } ?: Choices()
    } catch (e: SerializationException) {  // written by a newer version of the app
        Log.w("rc-choices", "starting over", e)
        Choices()
    }
}
