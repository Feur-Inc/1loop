// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

class TestEnvironmentsTest {
    @Test
    fun aChatsTurnsComeWithItsMeta() {
        val meta = Meta.from(JSONObject("""{"chat":"c","environments":[
            {"ticket":"1loop-a","name":"Windows","kind":"ssh","system":"Windows","state":"active","task":"installer","until":3900000},
            {"ticket":"1loop-b","name":"Pixel","kind":"android","state":"waiting","position":2,"ahead":"the chat “Login”","aheadUntil":60000}]}"""))
        val (windows, pixel) = meta.environments
        assertEquals("In use", environmentState(windows))
        assertEquals("1 h 05 min left · installer", environmentDetail(windows, 0))
        assertEquals("Waiting · #2", environmentState(pixel))
        assertEquals("Used by the chat “Login”, 1 min left at most", environmentDetail(pixel, 0))
        assertEquals("", environmentDetail(pixel, 0, withAhead = false))
        assertEquals("0 s left · installer", environmentDetail(windows, 5_000_000))
        // An older computer sends none.
        assertTrue(Meta.from(JSONObject("{}")).environments.isEmpty())
    }

    @Test
    fun theFormSaysWhatToSave() {
        val saved = JSONObject("""{"id":"abc","name":"Old"}""")
        val fields = mapOf("name" to " Windows 11 ", "host" to "vm.example", "user" to "tester", "port" to "", "minutes" to "20")
        val input = environmentInput(saved, "ssh", "password", true, false, "ssh-ed25519 SHA256:x", fields)
        val env = input.getJSONObject("environment")
        assertEquals("abc", env.getString("id"))
        assertEquals("Windows 11", env.getString("name"))
        assertEquals("ssh-ed25519 SHA256:x", env.getString("hostKey"))
        assertEquals(22, env.getInt("port"))
        assertEquals(20, env.getInt("minutes"))
        assertEquals(0, env.getInt("maxMinutes"))
        assertTrue("the saved password stays", input.getBoolean("keep"))
        assertFalse(environmentInput(saved, "ssh", "password", true, false, "", fields + ("password" to "new")).getBoolean("keep"))
        assertFalse("a new one has none to keep", environmentInput(null, "ssh", "password", true, false, "", fields).getBoolean("keep"))
    }

    @Test
    fun theFormSaysWhatToCorrect() {
        val wrong = assertThrows(IllegalArgumentException::class.java) { environmentInput(null, "ssh", "agent", true, false, "", mapOf("port" to "0")) }
        assertEquals("The port must be a whole number, 1 or more", wrong.message)
        assertThrows(IllegalArgumentException::class.java) { environmentInput(null, "docker", "", false, false, "", emptyMap()) }
        assertEquals("", environmentInput(null, "docker", "", true, false, "", mapOf("container" to "box")).getJSONObject("environment").getString("container"))
    }

    @Test
    fun aProjectIsNamedByItsFolder() {
        assertEquals("shop", environmentProject("/home/me/shop"))
        assertEquals("shop", environmentProject("""C:\work\shop"""))
    }
}
