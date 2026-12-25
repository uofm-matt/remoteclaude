package com.matt.rclauncher

import com.matt.rclauncher.api.models.Entry
import java.time.OffsetDateTime
import java.time.ZoneId
import org.junit.Assert.assertEquals
import org.junit.Test

class FilesModelTest {
    private fun entry(name: String, size: Long?, day: Int) =
        Entry(name, size == null, OffsetDateTime.parse("2026-01-%02dT12:00:00Z".format(day)), size)

    private val entries = listOf(
        entry("b.txt", 5, 3), entry("A.txt", 5, 1), entry("zdir", null, 1), entry("adir", null, 1), entry("c.txt", 9, 2),
    )

    private fun order(key: SortKey, descending: Boolean) = entries.sorted(Sort(key, descending)).map { it.name }

    @Test fun foldersStayOnTopAndTiesGoByName() {
        assertEquals(listOf("adir", "zdir", "b.txt", "c.txt", "A.txt"), order(SortKey.Date, true))
        assertEquals(listOf("adir", "zdir", "A.txt", "c.txt", "b.txt"), order(SortKey.Date, false))
        assertEquals(listOf("adir", "zdir", "c.txt", "A.txt", "b.txt"), order(SortKey.Size, true))
        assertEquals(listOf("adir", "zdir", "A.txt", "b.txt", "c.txt"), order(SortKey.Size, false))
        assertEquals(listOf("zdir", "adir", "c.txt", "b.txt", "A.txt"), order(SortKey.Name, true))
    }

    @Test fun aTapTurnsTheOrderOrTakesTheKeysOwn() {
        assertEquals(Sort(SortKey.Date, false), Sort().tapped(SortKey.Date))
        assertEquals(Sort(SortKey.Name, false), Sort().tapped(SortKey.Name))
        assertEquals(Sort(SortKey.Size, true), Sort(SortKey.Name, false).tapped(SortKey.Size))
    }

    @Test fun pathsOfTheShareHaveNoSlashInFront() {
        assertEquals("a.txt", join("", "a.txt"))
        assertEquals("x/y/a.txt", join("x/y", "a.txt"))
        assertEquals("x", parent("x/y"))
        assertEquals("", parent("x"))
    }

    @Test fun sizesReadTheWayTheWebPageShowsThem() {
        assertEquals("999 B", humanSize(999))
        assertEquals("1.0 kB", humanSize(1000))
        assertEquals("1.0 MB", humanSize(999_999))
        assertEquals("2.5 GB", humanSize(2_500_000_000))
        assertEquals("5000.0 TB", humanSize(5_000_000_000_000_000))
    }

    @Test fun aTimeIsShownWhereThePhoneIs() {
        val zone = ZoneId.of("America/Denver")
        assertEquals("5 B  Jan 3, 05:00", entries[0].details(zone))
        assertEquals("Jan 1, 05:00", entries[2].details(zone))
    }
}
