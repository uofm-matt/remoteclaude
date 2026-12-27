package com.matt.rclauncher

import com.matt.rclauncher.api.models.LoginState
import com.matt.rclauncher.api.models.Project
import com.matt.rclauncher.api.models.Session
import com.matt.rclauncher.api.models.SessionKind
import com.matt.rclauncher.api.models.SessionState
import com.matt.rclauncher.api.models.Settings
import com.matt.rclauncher.api.models.Status
import java.time.OffsetDateTime
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class LauncherModelTest {
    private fun project(id: String, state: SessionState? = null) =
        Project(id, listOfNotNull(state?.let { Session(SessionKind.launcher, it) }))

    private val projects = listOf(
        project("a"), project("b", SessionState.starting), project("c", SessionState.waiting),
        project("d", SessionState.working), project("e"),
    )

    private fun shown(choices: Choices = Choices(), filter: String = "") =
        bands(projects, choices, filter).mapValues { (_, members) -> members.joinToString("") { it.id } }

    @Test fun liveOnesComeWorkingFirstThenWaiting() {
        assertEquals(mapOf(Band.Live to "dcb", Band.All to "abcde"), shown())
    }

    @Test fun pinnedAndRecentKeepTheirOwnOrder() {
        val choices = Choices(pinned = listOf("e", "gone", "c"), recent = listOf("e", "d", "a"))
        assertEquals(mapOf(Band.Pinned to "ec", Band.Live to "dcb", Band.Recent to "ea", Band.All to "abcde"), shown(choices))
        assertEquals(Band.entries, bands(projects, choices, "").keys.toList())
    }

    @Test fun aFilterLeavesOneBand() {
        assertEquals(mapOf(Band.All to "c"), shown(Choices(pinned = listOf("a")), " C "))
        assertEquals(mapOf(Band.All to ""), shown(filter = "zz"))
    }

    @Test fun onlyAFreeAndProperNameCanBeCreated() {
        assertEquals("new-1", newProjectName(" new-1 ", projects))
        for (bad in listOf("a", "", "-x", "a b", "../up", "grp/x", "é")) assertNull(bad, newProjectName(bad, projects))
    }

    private val status = Status(
        api = 1, build = "v", host = "box", login = LoginState.ok, projects = projects,
        models = emptyList(), defaultModel = "m", settings = Settings(fork = false, worktree = false),
    )

    @Test fun signingInAgainIsOfferedInTheLastThirtyDays() {
        val now = OffsetDateTime.parse("2027-02-01T12:00:00Z")
        fun ends(at: String) = status.copy(tokenExpiresAt = OffsetDateTime.parse(at)).signInEnds(now)?.toString()
        assertNull(ends("2027-03-03T12:00:00Z"))
        assertEquals("2027-03-03T11:59:59Z", ends("2027-03-03T11:59:59Z"))
        assertEquals("2027-01-31T00:00Z", ends("2027-01-31T00:00:00Z"))
        assertNull(status.signInEnds(now))  // a server from before tokens ended
    }

    @Test fun aLaterAnswerReplacesItsProjectAndANewOneFindsItsPlace() {
        assertNull(status.with(project("d")).projects.single { it.id == "d" }.session)
        assertEquals(listOf("a", "b", "bb", "c", "d", "e"), status.with(project("bb")).projects.map { it.id })
    }

    @Test fun choicesHoldAFewAndTheNewestFirst() {
        val many = (1..25).fold(Choices()) { choices, n -> choices.togglePin("p$n").launched("p$n") }
        assertEquals(20, many.pinned.size)
        assertTrue("p25" in many.pinned)
        assertFalse("p1" in many.pinned)
        assertEquals(listOf("p25", "p24", "p23", "p22", "p21", "p20"), many.recent)
        assertEquals(listOf("p23", "p25", "p24"), many.launched("p23").recent.take(3))
        assertFalse("p25" in many.togglePin("p25").pinned)
        assertEquals(emptySet<Band>(), Choices().toggle(Band.All).toggle(Band.All).collapsed)
    }
}
