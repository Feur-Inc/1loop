// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import org.junit.Assert.assertEquals
import org.junit.Test

class TodoTimeTest {
    @Test
    fun countsOnlyWhileTheAgentWorks() {
        val still = TodoTime(751.0, 0)
        assertEquals(751_000L, still.spentMillis(10_000_000))
        val running = TodoTime(751.0, 10_000_000)
        assertEquals(780_000L, running.spentMillis(10_029_000))
        assertEquals(751_000L, running.spentMillis(9_000_000)) // the phone's clock is behind
    }
}
