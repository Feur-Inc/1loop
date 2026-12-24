// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class NamingModelTest {
    private val models = listOf(
        ModelOption("Small · Own", "Small", "Own", "own", emptyList(), id = "small"),
        ModelOption("old", "Old", "", "own", emptyList()), // an older computer sends no id
    )

    @Test
    fun theChosenModelIsAlwaysAmongTheOptions() {
        assertEquals(listOf("None", "Small · Own"), namingModelOptions(models, "").map { it.second })
        assertEquals(listOf("None", "Small · Own"), namingModelOptions(models, "own\u0000small").map { it.second })
        assertEquals("own\u0000gone" to "gone (unavailable)", namingModelOptions(models, "own\u0000gone").last())
    }

    @Test
    fun aServerWithEveryProgramHasNothingToInstall() {
        assertTrue(serverLacksPrograms(JSONObject().put("browser", true).put("claudeCode", false)))
        assertFalse(serverLacksPrograms(JSONObject().put("browser", true).put("claudeCode", true)))
        assertFalse(serverLacksPrograms(JSONObject())) // a computer says nothing of them
    }
}
