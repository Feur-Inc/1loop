// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Test

class CallStatusTest {
    private fun call(json: String, now: Long = 0) = Item.from(JSONObject("""{"kind":"tool","tool":"shell",$json}"""), now)

    @Test
    fun runningCallCountsOnThePhonesClock() {
        val item = call(""""state":"running","ran":4200""", now = 100_000) // the computer's clock plays no part
        assertEquals("4 s", callTime(item, 100_000))
        assertEquals("5 s", callTime(item, 100_800))
        assertEquals("1m 05s", callTime(item, 100_000 + 61_000))
    }

    @Test
    fun noTimeBeforeItBegins() {
        assertEquals("", callTime(call(""""state":"running""""), 100_000)) // held back, or an older computer
        assertEquals("", callTime(call(""""state":"running","ran":20""", now = 100_000), 100_500))
        assertEquals("", callTime(call(""""state":"pending","millis":40"""), 100_000))
    }

    @Test
    fun totalOnceOver() {
        assertEquals("2.3 s", callTime(call(""""state":"done","millis":2300"""), 100_000))
        assertEquals("12 s", callTime(call(""""state":"done","failed":"Stopped","millis":12000"""), 100_000))
        assertEquals("", callTime(call(""""state":"done""""), 100_000)) // saved before calls kept their time
    }
}
