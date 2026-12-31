// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AutoResumeTest {
    @Test
    fun aPlanIsSavedBackAsItWasRead() {
        val text = """{"enabled":true,"steps":[{"action":"switch","connectionId":"z","model":"other","handoff":"as_is"},{"action":"wait"}],
            "plan":{"accounts":["b","a"],"share":true,"early":10,"patience":60,"maxWait":300,"stay":true}}"""
        val draft = ResumeDraft.of(JSONObject(text))
        assertEquals(ResumeAccounts.Share, draft.accounts)
        assertEquals(listOf("b", "a"), draft.used)
        assertNull(draft.problem())
        val again = ResumeDraft.of(draft.policy())
        assertEquals(draft.copy(models = emptyList()), again.copy(models = emptyList()))
        assertEquals("other", again.models.single().getString("model"))
    }

    @Test
    fun anOlderListOfWaitsIsOneWait() {
        val draft = ResumeDraft.of(JSONObject("""{"enabled":true,"steps":[{"action":"wait"},{"action":"wait"},{"action":"wait"}]}"""))
        assertTrue(draft.waits)
        assertEquals(1, draft.policy().getJSONArray("steps").length())
        assertFalse(draft.policy().getJSONObject("plan").has("accounts"))
    }

    @Test
    fun aWaitThatCameFirstStaysFirst() { // an older server follows the steps in their order
        val draft = ResumeDraft.of(JSONObject("""{"enabled":true,"steps":[{"action":"wait"},{"action":"switch","connectionId":"c","model":"other","handoff":"as_is"}]}"""))
        assertEquals("wait", draft.policy().getJSONArray("steps").getJSONObject(0).getString("action"))
    }

    @Test
    fun anAccountThatIsGoneLeavesTheList() {
        val draft = ResumeDraft(accounts = ResumeAccounts.Order, used = listOf("gone", "a"))
        assertEquals(listOf("a"), draft.among(listOf("a", "b")).used)
        assertNotNull(draft.among(listOf("a", "b")).problem())
        assertEquals(draft, draft.among(listOf("a"))) // the choice is not shown: as it was
    }

    @Test
    fun aSettingWithNothingToDoIsRefused() {
        assertNotNull(ResumeDraft(waits = false).problem())
        assertNotNull(ResumeDraft(accounts = ResumeAccounts.Order, used = listOf("a")).problem())
        assertNull(ResumeDraft(enabled = false, waits = false).problem())
    }

    @Test
    fun onlyAccountsWithTheSameModelOfOneProviderTakeOver() {
        fun account(id: String, provider: String) = Account(id, id, provider, provider, "")
        val accounts = listOf(account("a", "claudecode"), account("b", "claudecode"), account("c", "openai"), account("d", "claudecode"))
        val models = listOf("a" to "opus", "b" to "opus", "c" to "opus", "d" to "haiku", "a" to "default", "d" to "default")
        assertEquals(listOf("a", "b"), interchangeable(accounts, models).map { it.id })
    }
}
