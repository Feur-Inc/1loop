// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import org.junit.Assert.assertEquals
import org.junit.Test

class ShownAccountTest {
    private val job = Account("job", "Job", "vllm", "", "", projects = listOf("/work"))
    private val own = Account("own", "Own", "vllm", "", "")
    private val all = listOf(job, own)

    @Test
    fun theModelsAccountThenTheOneTapped() {
        assertEquals("job", shownAccount(null, "job", all, all))
        assertEquals("own", shownAccount("own", "job", all, all))
        assertEquals("job", shownAccount(null, null, all, all))
    }

    @Test
    fun notOneLimitedToOtherProjects() {
        assertEquals("own", shownAccount(null, "job", all, listOf(own)))
        assertEquals("", shownAccount(null, "job", listOf(job), emptyList()))
    }

    @Test
    fun anAccountTheComputerDoesNotListKeepsItsModels() {
        assertEquals("gone", shownAccount(null, "gone", all, listOf(own)))
    }
}
