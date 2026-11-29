// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class ToolQuestionsTest {
    // A tool row as the server sends it (agent.AskedQuestion): read into the sheet's questions.
    private val row = JSONObject(
        """{"kind":"tool","tool":"AskUserQuestion","questions":[
          {"header":"Scope","question":"What should it include?","multiSelect":true,"answered":true,
           "options":[{"label":"Dark mode","description":"Follows the system."},{"label":"Font size","description":""}],
           "picked":["Dark mode"],"own":"and a reset button"},
          {"question":"Name?","options":[{"label":"Appearance","description":""}]}]}""",
    )

    @Test
    fun aRowCarriesItsQuestionsAndAnswers() {
        val item = Item.from(row)
        assertEquals(2, item.questions.size)
        val scope = item.questions[0]
        assertTrue(scope.multiSelect && scope.answered)
        assertEquals(listOf("Dark mode"), scope.picked)
        assertEquals("and a reset button", scope.own)
        assertEquals("Follows the system.", scope.options[0].description)
        assertEquals("Answered", askedStatus(scope, running = false))
        assertEquals("Not answered", askedStatus(item.questions[1], running = false))
        assertEquals("Waiting for the answer", askedStatus(item.questions[1], running = true))
        assertEquals("Answered in their own words", askedStatus(scope.copy(picked = emptyList()), running = false))
    }

    @Test
    fun anotherCallHasNoQuestions() {
        assertTrue(Item.from(JSONObject("""{"kind":"tool","tool":"shell","args":"{}"}""")).questions.isEmpty())
    }
}
