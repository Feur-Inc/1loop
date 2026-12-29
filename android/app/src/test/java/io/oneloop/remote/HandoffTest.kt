// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import org.junit.Assert.assertEquals
import org.junit.Test

class HandoffTest {
    @Test
    fun aModelIsNamedWithItsAccount() {
        assertEquals("Opus 5.6 · Work", modelOnAccount("Opus 5.6 · Claude Code", "Work"))
        assertEquals("GPT-6.1 · Home", modelOnAccount("GPT-6.1", "Home"))
        assertEquals("Opus 5.6 · Claude Code", modelOnAccount("Opus 5.6 · Claude Code", "")) // an older server
    }
}
