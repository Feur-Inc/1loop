// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import org.junit.Assert.assertEquals
import org.junit.Test

class WaitNoteTest {
    private fun note(text: String, until: Long) = Item("note", text, 0, "", "", "", false, "", "", "done", "", "", 0, "", until = until)

    @Test
    fun limitWaitCountsDown() {
        val item = note("Rate limit reached on opus. Waiting 2 h 42 min before continuing.", 10_000_000)
        assertEquals("Rate limit reached on opus. Waiting 2 h 21 min 05 s before continuing.",
            liveNoteText(item, 10_000_000 - (2 * 3600 + 21 * 60 + 5) * 1000L))
        assertEquals("Rate limit reached on opus. Waiting 45 s before continuing.", liveNoteText(item, 10_000_000 - 44_200))
        assertEquals("Rate limit reached on opus. Usage came back at 21:40.", liveNoteText(item, 10_000_001) { "21:40" })
    }

    @Test
    fun otherNotesStayAsTheyAre() {
        assertEquals("Context compacted", liveNoteText(note("Context compacted", 10_000_000), 0))
        assertEquals("Rate limit reached on opus. Waiting 2 h before continuing.",
            liveNoteText(note("Rate limit reached on opus. Waiting 2 h before continuing.", 0), 0))
    }
}
