// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class TransferTest {
    private val desk = Server("Desk", "192.168.1.20", 47101, token = "t", fingerprint = "aa")

    @Test
    fun asksForAChatAProjectOrEveryAgentAtWork() {
        val chat = TransferOffer("One", "/p/app", "chat-1").body(desk, keep = true, all = false)
        assertEquals("push", chat.getString("direction"))
        assertEquals("https://192.168.1.20:47101", chat.getJSONObject("peer").getString("url"))
        assertEquals("chat-1", chat.getJSONArray("items").getJSONObject(0).getJSONArray("chats").getString(0))

        val project = TransferOffer("app", "/srv/app", from = desk).body(desk, keep = false, all = true)
        assertEquals("pull", project.getString("direction"))
        assertTrue(project.getJSONArray("items").getJSONObject(0).isNull("chats")) // null: with all its chats
        assertFalse(project.getBoolean("keep"))

        val working = TransferOffer("Running work", "", working = true).body(desk, keep = true, all = false)
        assertTrue(working.getBoolean("working"))
        assertEquals(0, working.getJSONArray("items").length())
    }

    @Test
    fun asksHowMuchOfALargeChatGoes() {
        val offer = TransferOffer("One", "/p/app", "chat-1")
        assertFalse(offer.body(desk, keep = true, all = false).getBoolean("recent"))
        assertTrue(offer.body(desk, keep = true, all = false, recent = true).getBoolean("recent"))
        val large = TransferPreview.from(JSONObject("""{"id":"a","preview":{"problem":""},"lines":["1 chat."],"large":"Large."}"""))
        assertEquals("Large.", large.large)
        assertEquals(listOf("1 chat."), large.lines)
        assertEquals("", TransferPreview.from(JSONObject("""{"id":"a","lines":[]}""")).large)
    }

    @Test
    fun saysHowTheTransfersGo() {
        fun one(id: String, phase: String, finished: Boolean) =
            """{"state":{"id":"$id","title":"$id","to":"Desk","phase":"$phase","cancel":${!finished}},"text":"…","finished":$finished}"""
        val going = Transfers.from(JSONObject("""{"transfers":[${one("a", "done", true)},${one("b", "sending", false)}],"part":0.5,"busy":true,"working":1}"""))
        assertEquals("Transferring to Desk · 50 %", going.headline)
        assertTrue(going.list[1].cancel)
        assertEquals("1 of 2 transferred to Desk", Transfers.from(JSONObject("""{"transfers":[${one("a", "done", true)},${one("b", "failed", true)}],"part":1}""")).headline)
        assertEquals("Transferred to Desk", Transfers.from(JSONObject("""{"transfers":[${one("a", "done", true)}],"part":1}""")).headline)
    }

    @Test
    fun oneThatFailedAfterItMovedDidNotStay() {
        fun failed(moved: Boolean) = Transfers.from(JSONObject("""{"transfers":[{"state":{"id":"a","to":"Desk","phase":"failed","moved":$moved},"text":"…","finished":true}],"part":1}"""))
        assertTrue(failed(false).stayed)
        assertFalse(failed(true).stayed)
    }

    @Test
    fun findsTheDeviceByItsCertificate() {
        val twin = desk.copy(host = "192.168.1.21", fingerprint = "BB")
        val servers = listOf(desk, twin)
        assertEquals(twin, Away("Desk", "away", peer = "bb").among(servers))
        assertEquals(twin, Away("Renamed", "away", peer = "bb").among(servers))
        assertNull(Away("Desk", "away", peer = "cc").among(servers)) // another one of that name
        assertEquals(desk, Away("Desk", "away").among(servers))
    }

    @Test
    fun theOpenChatSaysWhereItsCopyIs() {
        val phone = Server("This phone", "127.0.0.1", 47102, token = "t", fingerprint = "CC:DD", localPhone = true)
        val twin = Away("its old name", "away", "/srv/garden", "there", "aa")
        val note = copyNote(phone, listOf(phone, desk), phone, "/p/garden", "here", twin)
        assertEquals("This project is also on Desk. You are in the copy of this phone.", note.text)
        assertEquals(desk.key, note.target)
        assertEquals("there", note.chat)
        assertEquals(note.key, copyNote(phone, listOf(phone, desk), phone, "/p/garden", "another", twin).key) // muted with its project
        assertFalse(note.key == copyNote(phone, listOf(phone, desk), phone, "/p/other", "here", twin).key)

        val back = copyNote(desk, listOf(phone, desk), phone, "/srv/garden", "there", Away("phone", "away", "/p/garden", peer = "ccdd"))
        assertEquals("This project is also on this phone. You are in the copy of Desk.", back.text)
        assertEquals(PHONE_TARGET, back.target)
        assertEquals("there", back.chat)

        val unknown = copyNote(phone, listOf(phone, desk), phone, "/p", "c", twin.copy(peer = "ee"))
        assertEquals("This project is also on its old name. You are in the copy of this phone.", unknown.text)
        assertNull(unknown.target)
    }

    @Test
    fun anotherTransferIsASynchronization() {
        fun told(phase: String, busy: Boolean) = Transfers.from(JSONObject("""{"transfers":[{"state":{"id":"a","to":"Desk","phase":"$phase","again":true},"text":"…","finished":${!busy}}],"part":0.5,"busy":$busy}""")).headline
        assertEquals("Synchronizing with Desk · 50 %", told("sending", true))
        assertEquals("Synchronized with Desk", told("done", false))
        val preview = TransferPreview.from(JSONObject("""{"id":"a","preview":{"again":true},"lines":[],"conflict":"Desk was used."}"""))
        assertTrue(preview.again)
        assertEquals("Desk was used.", preview.conflict)
        assertEquals("", TransferPreview.from(JSONObject("""{"id":"a","lines":[]}""")).conflict)
    }
}
