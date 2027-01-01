// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** Several Google accounts for a server's Antigravity connections. */
class AntigravityLoginTest {
    private val system = """{"connection":{"id":"a","name":"Gemini","provider":"antigravity"},"ownLogin":false}"""
    private val own = """{"connection":{"id":"b","name":"Gemini 2","provider":"antigravity","agyLogin":"own"},"ownLogin":true,"signedIn":true,
        "email":"b@example.com","login":{"state":"pending","url":"","plans":["Google AI Pro","Team"]}}"""

    private fun reply(vararg rows: String, signIn: Boolean = true) =
        ConnectionsReply(JSONObject("""{"connections":[${rows.joinToString()}],"agySignIn":$signIn}"""))

    @Test
    fun readsTheAccountAndItsSignIn() {
        val second = reply(system, own).list[1]
        assertTrue(second.ownLogin && second.signedIn)
        assertEquals("b@example.com", second.email)
        assertEquals(LocalLogin("pending", "", "", listOf("Google AI Pro", "Team")), second.login)
    }

    @Test
    fun theFirstUsesTheServersSignInAndTheNextTheirOwn() {
        assertFalse(reply().agyOwnLogin(null))
        assertTrue(reply(system).agyOwnLogin(null))
        val both = reply(system, own)
        assertFalse(both.agyOwnLogin(both.list[0]))
        assertTrue(both.agyOwnLogin(both.list[1]))
        // Another type of connection, turned into an Antigravity one.
        assertTrue(both.agyOwnLogin(reply("""{"connection":{"id":"c","provider":"vllm"}}""").list[0]))
    }

    @Test
    fun anOlderServerKeepsItsOneSignIn() {
        assertFalse(reply(system, signIn = false).agyOwnLogin(null))
        assertFalse(ConnectionsReply(JSONObject("{}")).agySignIn)
    }
}
