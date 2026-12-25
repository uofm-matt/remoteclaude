package com.matt.rclauncher

import com.matt.rclauncher.api.models.Entry
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale
import kotlinx.serialization.Serializable

internal enum class SortKey(val label: String) { Name("name"), Size("size"), Date("date") }

@Serializable
internal data class Sort(val key: SortKey = SortKey.Date, val descending: Boolean = true) {
    /** A tap on the key in use turns the order around. Names start at A, the rest at the top. */
    fun tapped(key: SortKey) =
        if (key == this.key) copy(descending = !descending) else Sort(key, descending = key != SortKey.Name)
}

private val byName = compareBy<Entry, String>(String.CASE_INSENSITIVE_ORDER) { it.name }.thenBy { it.name }

/** Folders first, whatever the order, and names from A where the key says nothing. */
internal fun List<Entry>.sorted(sort: Sort): List<Entry> {
    val key: Comparator<Entry> = when (sort.key) {
        SortKey.Name -> byName
        SortKey.Size -> compareBy { it.sizeBytes ?: 0 }
        SortKey.Date -> compareBy { it.modifiedAt }
    }
    return sortedWith(compareByDescending<Entry> { it.isFolder }.then(if (sort.descending) key.reversed() else key).then(byName))
}

/** [name] in [folder], both as the share writes them: "" is the top. */
internal fun join(folder: String, name: String) = if (folder.isEmpty()) name else "$folder/$name"

internal fun parent(folder: String) = folder.substringBeforeLast('/', "")

internal fun humanSize(bytes: Long): String {
    if (bytes < 1000) return "$bytes B"
    var value = bytes.toDouble()
    var unit = -1
    while (value >= 999.95 && unit < 3) { value /= 1000; unit++ }
    return String.format(Locale.ROOT, "%.1f %s", value, listOf("kB", "MB", "GB", "TB")[unit])
}

private val DAY = DateTimeFormatter.ofPattern("MMM d, HH:mm", Locale.US)

internal fun Entry.details(zone: ZoneId): String =
    listOfNotNull(sizeBytes?.let(::humanSize), modifiedAt.atZoneSameInstant(zone).format(DAY)).joinToString("  ")
