// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Test

class BackgroundTaskTest {
    private fun title(json: String) = BackgroundTask.from(JSONObject(json)).title

    @Test
    fun titleOrCommand() {
        assertEquals("Dev server", title("""{"id":"1","title":"Dev server","command":"cd shop && npm run dev"}"""))
        // An older server gives no title.
        assertEquals("cd shop && npm test", title("""{"id":"1","command":"cd shop &&\n  npm test\n"}"""))
        assertEquals("Background task", title("""{"id":"1"}"""))
    }
}
