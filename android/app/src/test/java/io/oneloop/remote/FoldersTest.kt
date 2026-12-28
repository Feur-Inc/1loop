// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class FoldersTest {
    private val app = SidebarOrder.projectKey("/p/app")
    private val order = SidebarOrder.from(JSONObject("""{"pinned":["chat:c"],"rank":{"chat:b":-5},
        "folders":[{"id":"f1","project":"project:/p/app","name":"Bugs","color":"red"},{"id":"f2","project":"project:/p/web","name":"Web","color":"blue"},{"id":"f3","project":"project:/p/app","name":"Ideas","color":"mauve"}],
        "filed":{"chat:a":"f1","chat:b":"gone","chat:c":"f1","chat:d":"f2"},"sorts":{"project:/p/web":"name"}}"""))

    private fun chat(id: String, title: String = id) = ChatSummary(id, title, "/p/app", false)

    private fun groups(sort: String, active: Boolean = true): List<DrawerGroup> {
        val folders = order.folders!!.copy(sorts = mapOf(app to sort))
        val target = TargetGroup(LinkedTarget("t", "T", TargetKind.Desktop), Reach.Online, active, listOf("/p/app"),
            listOf(chat("a", "Part 10"), chat("b", "part 2"), chat("c", "Zoo"), chat("d", "Étude")), true, folders = folders)
        return orderedGroups(drawerGroups(listOf(target), noFolderSelected = false), order.copy(folders = folders))
    }

    private fun ids(chats: List<TargetChat>) = chats.map { it.chat.id }

    @Test
    fun aTargetTooOldKeepsNoFolders() {
        assertNull(SidebarOrder.from(JSONObject("""{"pinned":[],"rank":{}}""")).folders)
        assertNull(SidebarOrder.from(null).folders)
    }

    // A chat whose folder is gone, or is another project's, is in none.
    @Test
    fun splitsAProjectsChats() {
        val (filed, loose) = order.folders!!.split(app, listOf("a", "b", "c", "d").map { TargetChat("t", chat(it)) })
        assertEquals(listOf("Bugs" to listOf("a", "c"), "Ideas" to emptyList()), filed.map { it.folder.name to ids(it.chats) })
        assertEquals(listOf("b", "d"), ids(loose))
    }

    // A new chat goes in a folder only while it is one of its project's.
    @Test
    fun findsAProjectsFolder() {
        assertEquals("Bugs", order.folders!!.folderIn(app, "f1")?.name)
        assertNull(order.folders!!.folderIn(app, "f2"))
        assertNull(order.folders!!.folderIn(app, "gone"))
    }

    // Whatever the sort, the pinned chats come first on the open target.
    @Test
    fun sortsAProjectsChats() {
        assertEquals(listOf("c", "b", "a", "d"), ids(groups(SORT_RECENT).single().chats))
        assertEquals(listOf("c", "d", "b", "a"), ids(groups(SORT_NAME).single().chats))
        assertEquals(listOf("c", "a", "b", "d"), ids(groups(SORT_CREATED).single().chats))
        assertEquals(listOf("d", "b", "a", "c"), ids(groups(SORT_NAME, active = false).single().chats))
    }

    // The same order as the desktop's (chat_folders_test.go).
    @Test
    fun comparesTitlesAsAReader() {
        assertEquals(listOf("", "eta", "Étude", "part 2", "Part 02 b", "Part 10", "zebra"),
            listOf("zebra", "Part 10", "Étude", "part 2", "eta", "Part 02 b", "").sortedWith(::compareTitles))
    }

    @Test
    fun offersAColourNotTakenYet() {
        assertEquals("blue", freeColor(emptyList()))
        assertEquals("green", freeColor(listOf(ChatFolder("f", app, "F", "blue"))))
        assertEquals("blue", freeColor(folderColors.keys.map { ChatFolder(it, app, it, it) }))
    }
}
