// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class ActivityLineTest {
    @Test
    fun timeIsApartFromTheActivity() {
        assertEquals("Running make…" to "9 s", splitActivity("Running make… 9 s"))
        assertEquals("Running make…" to "1 min 27 s", splitActivity("Running make… 1 min 27 s"))
        assertEquals("Running sleep 5 s…" to "", splitActivity("Running sleep 5 s…"))
        assertEquals("Done" to "", splitActivity("Done"))
    }

    @Test
    fun aTimeThatMovesIsNoNewActivity() {
        val limit = "Waiting for usage to come back: 2 h 21 min 05 s left…"
        assertEquals(activityKey(limit), activityKey("Waiting for usage to come back: 59 s left…"))
        assertNotEquals(activityKey("Running make…"), activityKey("Running make test…"))
    }

    @Test
    fun onlyWhatGoesOnIsLit() {
        assertTrue(lastingActivity("Waiting for 2 background tasks…"))
        assertFalse(lastingActivity("Waiting for your approval: Run a command…"))
        assertFalse(lastingActivity("Done"))
    }
}
