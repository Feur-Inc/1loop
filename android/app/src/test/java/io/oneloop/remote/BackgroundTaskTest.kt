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

    @Test
    fun openedTasksAreFollowed() {
        fun task(json: String) = BackgroundTask.from(JSONObject(json))
        val opened = listOf(task("""{"id":"1","title":"Dev","running":true}"""), task("""{"id":"2","title":"Tests","running":true}"""))
        val now = followed(opened, listOf(task("""{"id":"1","title":"Dev server","running":true}""")))
        assertEquals(listOf("Dev server" to true, "Tests" to false), now.map { it.title to it.running }) // 2 ended and left the list
    }

    @Test
    fun taskOfACall() {
        val tasks = listOf(
            """{"id":"1","command":"npm run dev"}""", """{"id":"b1","command":"make"}""", """{"id":"agy","command":"sleep 9","silent":true}""",
        ).map { BackgroundTask.from(JSONObject(it)) }
        fun task(tool: String, args: String, text: String) =
            listedTask(tasks, Item.from(JSONObject().put("tool", tool).put("args", args).put("text", text)))?.id
        assertEquals("1", task("shell", """{"command":"npm run dev"}""", "Started background task 1: $ npm run dev\nIt has no time limit."))
        assertEquals("b1", task("shell", """{"command":"make"}""", "Command running in background with ID: b1. Output is being written"))
        assertEquals("1", task("background_task", """{"id":"1","action":"output"}""", "ready"))
        assertEquals("agy", task("shell", """{"command":"sleep 9"}""", ""))
        assertEquals(null, task("shell", """{"command":"make"}""", "done"))
        assertEquals(null, task("shell", """{"command":"npm run dev"}""", "Started background task 7: $ npm run dev"))
        assertEquals(null, task("read_file", """{"path":"a"}""", "Started background task 1: x"))
    }
}
