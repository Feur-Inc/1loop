// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import org.junit.Assert.assertEquals
import org.junit.Test

class QueueTitleTest {
    private fun meta(running: Boolean) = Meta("c", "Chat", running, "", "", listOf("one", "two"), emptyList(), null, null, "", "", 0, 0, emptyList())

    /** After a stop or a restart nothing sends what waits: the tray says so. */
    @Test
    fun aPausedQueueSaysSo() {
        assertEquals("2 queued for the next turn", queueTitle(meta(running = true)))
        assertEquals("Queue paused · 2 waiting", queueTitle(meta(running = false)))
    }
}
