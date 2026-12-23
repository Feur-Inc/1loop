// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import java.io.File
import org.json.JSONArray
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

// The same cases as the Go search's (internal/settings/testdata), on the
// list the app bundles.
class SettingsSearchTest {
    private val list = SettingsList.parse(File("src/main/assets/settings.json").readText())

    @Test
    fun sharedCases() {
        val cases = JSONArray(File("../../internal/settings/testdata/search_cases.json").readText())
        for (i in 0 until cases.length()) {
            val case = cases.getJSONObject(i)
            val query = case.getString("query")
            val first = case.optString("first")
            var platform = case.optString("platform", "desktop")
            if (platform == "desktop" && first.isNotEmpty() && list.onDesktop().none { it.key == first }) platform = "phone"
            val shown = if (platform == "phone") list.onPhone() else list.onDesktop()
            val keys = SettingsSearch.search(list, shown, query).map { it.key }
            val why = "\"$query\" (${case.optString("why")}): got $keys"
            if (case.optBoolean("none")) {
                assertTrue(why, keys.isEmpty())
                continue
            }
            assertEquals(why, first, keys.firstOrNull())
            case.optJSONArray("also")?.let { also -> for (j in 0 until also.length()) assertTrue(why, also.getString(j) in keys) }
        }
    }

    @Test
    fun editDistance() {
        assertEquals(0, SettingsSearch.editDistance("abc", "abc"))
        assertEquals(1, SettingsSearch.editDistance("permisions", "permissions"))
        assertEquals(1, SettingsSearch.editDistance("permissoins", "permissions"))
        assertEquals(3, SettingsSearch.editDistance("kitten", "sitting"))
        assertEquals(2, SettingsSearch.editDistance("ab", ""))
    }

    @Test
    fun everyPhoneSectionIsKnown() {
        for (setting in list.onPhone()) assertTrue(setting.key, list.sectionTitle(setting.section).isNotEmpty())
    }

    // Each part of a section is one card, as on the desktop, and everything remote is in one section (#443).
    @Test
    fun partsAreCards() {
        assertEquals(listOf("App", "Agent", "Loopy"), list.sections.map { it.head }.distinct())
        for (section in list.sections) {
            val groups = list.onPhone().filter { it.section == section.id }.map { it.group }
            val cards = groups.filterIndexed { i, group -> i == 0 || groups[i - 1] != group }
            assertEquals(section.title, cards.distinct(), cards)
        }
        val remote = list.onPhone().filter { it.section == "remote" }
        assertEquals(listOf("general.target", "phone.pairing", "phone.sharing", "phone.adb", "phone.work_profile", "phone.background"), remote.map { it.key })
        assertEquals(listOf("Computers and servers", "Paired devices", "This phone"), remote.map { it.group }.distinct())
        // Loopy's tabs are the sections of the list.
        assertEquals(list.sections.filter { it.head == "Loopy" }.associate { it.id to it.title }, LOOPY_TABS)
    }
}
