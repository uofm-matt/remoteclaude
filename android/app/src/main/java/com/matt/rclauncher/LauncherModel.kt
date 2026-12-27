package com.matt.rclauncher

import com.matt.rclauncher.api.models.Project
import com.matt.rclauncher.api.models.Session
import com.matt.rclauncher.api.models.SessionKind
import com.matt.rclauncher.api.models.SessionState
import com.matt.rclauncher.api.models.Status
import java.time.OffsetDateTime

/** The groups of the project list, in the order they are shown. */
internal enum class Band(val title: String) { Pinned("Pinned"), Live("Live"), Recent("Recent"), All("All projects") }

private val PROJECT_NAME = Regex("[A-Za-z0-9][A-Za-z0-9_-]*")

internal fun isProjectName(name: String) = PROJECT_NAME.matches(name)

/** The session a row shows. The server lists them launcher first, then desk, then external. */
internal val Project.session: Session? get() = sessions.firstOrNull()

private val Project.urgency: Int
    get() = when (session?.state) {
        SessionState.working -> 0
        SessionState.waiting -> 1
        else -> 2
    }

/**
 * The list as it is shown. A filter leaves only the matches, in one band. Without one, a
 * project can be both pinned and live, but Recent leaves out what is live now.
 */
internal fun bands(projects: List<Project>, choices: Choices, filter: String): Map<Band, List<Project>> {
    val wanted = filter.trim()
    if (wanted.isNotEmpty()) return mapOf(Band.All to projects.filter { it.id.contains(wanted, ignoreCase = true) })
    val byId = projects.associateBy { it.id }
    return mapOf(
        Band.Pinned to choices.pinned.mapNotNull(byId::get),
        Band.Live to projects.filter { it.session != null }.sortedBy { it.urgency },
        Band.Recent to choices.recent.mapNotNull(byId::get).filter { it.session == null },
        Band.All to projects,
    ).filterValues { it.isNotEmpty() }
}

/** The name a filter would create, or null when it is no name or is taken. */
internal fun newProjectName(filter: String, projects: List<Project>): String? =
    filter.trim().takeIf { name -> isProjectName(name) && projects.none { it.id == name } }

/** This status with one project as a later answer described it. */
internal fun Status.with(project: Project): Status =
    copy(projects = (projects.filter { it.id != project.id } + project).sortedBy { it.id })

/** When this phone has to sign in again, once that is less than 30 days away. */
internal fun Status.signInEnds(now: OffsetDateTime): OffsetDateTime? = tokenExpiresAt?.takeIf { it < now.plusDays(30) }

/** How a session reads in a row. Its place comes first, then the turn when it is known. */
internal fun Session.label(): String {
    val place = when (kind) {
        SessionKind.launcher -> "\uD83D\uDCF1"
        SessionKind.desk -> "\uD83D\uDDA5\uFE0F"
        else -> "\uD83D\uDCE1"
    }
    val turn = when (state) {
        SessionState.starting -> " starting\u2026"
        SessionState.working -> " working"
        SessionState.waiting -> " waiting"
        else -> ""
    }
    return place + turn
}
