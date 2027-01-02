// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import org.json.JSONObject
import java.text.Normalizer

// The chat folders of a project (remoteapi/chat_folders.go): the user groups
// its chats in named, coloured folders and chooses how they sort. The target
// keeps them, so the desktop shows the same ones (internal/ui/sidebar_folders.go).
// Only the open target's can be changed; the others' are listed, and a new
// chat can be started in them.

const val SORT_RECENT = "recent"
const val SORT_NAME = "name"
const val SORT_CREATED = "created"

/** A folder of a project's chats; project is its key (SidebarOrder.projectKey). */
data class ChatFolder(val id: String, val project: String, val name: String, val color: String)

/** A folder with its chats, as the drawer lists it. */
data class FolderChats(val folder: ChatFolder, val chats: List<TargetChat>)

/** A target's chat folders in order, the folder of each chat by its key, and how each project's chats sort. */
data class ChatFolders(val folders: List<ChatFolder> = emptyList(), val filed: Map<String, String> = emptyMap(), val sorts: Map<String, String> = emptyMap()) {
    fun of(project: String) = folders.filter { it.project == project }

    fun sortOf(project: String) = sorts[project] ?: SORT_RECENT

    /** The folder of that ID, when it is one of the project's. */
    fun folderIn(project: String, id: String): ChatFolder? = folders.firstOrNull { it.id == id && it.project == project }

    /** The project's folder a chat is in, null for none. */
    fun folderOf(project: String, chat: String): ChatFolder? = filed[chat]?.let { folderIn(project, it) }

    /** A project's chats split: those of each folder, then those in none, in the order they come. */
    fun split(project: String, chats: List<TargetChat>): Pair<List<FolderChats>, List<TargetChat>> {
        val by = chats.groupBy { folderOf(project, SidebarOrder.chatKey(it.chat.id))?.id }
        return of(project).map { FolderChats(it, by[it.id].orEmpty()) } to by[null].orEmpty()
    }

    companion object {
        /** The folders a sidebar order carries; null from a target too old to keep any. */
        fun from(sidebar: JSONObject?): ChatFolders? {
            val list = sidebar?.optJSONArray("folders") ?: return null
            return ChatFolders(
                (0 until list.length()).mapNotNull { list.optJSONObject(it) }
                    .map { ChatFolder(it.optString("id"), it.optString("project"), it.optString("name"), it.optString("color")) },
                strings(sidebar.optJSONObject("filed")), strings(sidebar.optJSONObject("sorts")),
            )
        }

        private fun strings(o: JSONObject?) = o?.keys()?.asSequence()?.associateWith { o.optString(it) }.orEmpty()
    }
}

private val marks = Regex("\\p{Mn}+")

private fun titleKey(title: String) = marks.replace(Normalizer.normalize(title, Normalizer.Form.NFD), "").lowercase()

/** Two titles as a reader orders them (remoteapi.CompareTitles): no case, no accents, "Part 2" before "Part 10". */
fun compareTitles(a: String, b: String): Int {
    val left = titleKey(a)
    val right = titleKey(b)
    var i = 0
    var j = 0
    while (i < left.length && j < right.length) {
        if (left[i] in '0'..'9' && right[j] in '0'..'9') {
            val x = left.drop(i).takeWhile { it in '0'..'9' }
            val y = right.drop(j).takeWhile { it in '0'..'9' }
            i += x.length
            j += y.length
            val order = compareValuesBy(x.trimStart('0'), y.trimStart('0'), { it.length }, { it })
            if (order != 0) return order
        } else {
            val order = left[i].compareTo(right[j])
            if (order != 0) return order
            i++
            j++
        }
    }
    return (left.length - i).compareTo(right.length - j)
}

/** The folder colours in the order they are offered: their name, on a dark theme and on a light one (folderHues on the desktop). */
internal val folderColors = linkedMapOf(
    "blue" to (Color(0xFF5FA8F5) to Color(0xFF2470C8)),
    "green" to (Color(0xFF62BF7C) to Color(0xFF2B8649)),
    "orange" to (Color(0xFFF0944D) to Color(0xFFC26315)),
    "purple" to (Color(0xFFA98BF5) to Color(0xFF7852D6)),
    "red" to (Color(0xFFF07167) to Color(0xFFCC4338)),
    "yellow" to (Color(0xFFE3BD4A) to Color(0xFF9C7500)),
    "pink" to (Color(0xFFEE82B8) to Color(0xFFC43F85)),
    "gray" to (Color(0xFF9AA0A8) to Color(0xFF6B7280)),
)

/** A folder's colour in the theme shown; one this version does not know is grey. */
internal fun folderHue(name: String): Color = (folderColors[name] ?: folderColors.getValue("gray")).let { if (Palette.dark) it.first else it.second }

/** The first colour none of the folders has, for the next one. */
internal fun freeColor(folders: List<ChatFolder>): String = folderColors.keys.firstOrNull { color -> folders.none { it.color == color } } ?: folderColors.keys.first()

/** The key a folder folds by, beside the groups'. */
internal fun folderKey(id: String) = "folder:$id"

private fun change(action: String) = JSONObject().put("action", action)

/** The project's menu entries for its chats: a new folder, and how they sort; none on a target too old. */
internal fun folderProjectActions(app: RemoteApp, onNew: () -> Unit, onSort: () -> Unit): List<SideAction> =
    if (app.sidebar.folders == null) emptyList()
    else listOf(SideAction("New chat folder", Icons.folderAdd, run = onNew), SideAction("Sort chats by", Icons.sort, run = onSort))

/** How a project's chats sort. */
@Composable
internal fun SortSheet(app: RemoteApp, project: String, onDone: () -> Unit) {
    val key = SidebarOrder.projectKey(project)
    val now = app.sidebar.folders?.sortOf(key)
    SideMenuSheet("Sort chats by", listOf(SORT_RECENT to "Last used", SORT_NAME to "Name", SORT_CREATED to "Date created").map { (id, label) ->
        SideAction(label, Icons.sort, checked = id == now) { app.changeSidebar(change("sort").put("key", key).put("sort", id)) }
    }, onDone)
}

/** The folder to put a chat in, or none. */
@Composable
internal fun FileChatSheet(app: RemoteApp, project: String, chat: ChatSummary, onNew: () -> Unit, onDone: () -> Unit) {
    val folders = app.sidebar.folders ?: ChatFolders()
    val key = SidebarOrder.chatKey(chat.id)
    val now = folders.folderOf(SidebarOrder.projectKey(project), key)
    fun file(folder: String) = app.changeSidebar(change("file").put("key", key).put("folder", folder))
    SideMenuSheet("Move to folder", folders.of(SidebarOrder.projectKey(project)).map { folder ->
        SideAction(folder.name, Icons.folder, tint = folderHue(folder.color), checked = folder == now) { file(folder.id) }
    } + listOfNotNull(
        if (now != null) SideAction("No folder", Icons.close) { file("") } else null,
        SideAction("New folder", Icons.plus, run = onNew),
    ), onDone)
}

/** A folder's menu: a new chat in it, its name and colour, its place among the project's, and its removal. */
@Composable
internal fun FolderMenuSheet(app: RemoteApp, folder: ChatFolder, onOpenTarget: Boolean, onNewChat: () -> Unit, onEdit: () -> Unit, onDone: () -> Unit) {
    val newChat = SideAction("New chat in ${folder.name}", Icons.plus, run = onNewChat)
    if (!onOpenTarget) return SideMenuSheet(folder.name, listOf(newChat), onDone) // the rest is changed on the open target only
    val siblings = app.sidebar.folders?.of(folder.project).orEmpty()
    val at = siblings.indexOfFirst { it.id == folder.id }
    fun move(to: Int) = app.changeSidebar(change("moveFolder").put("folder", folder.id).put("to", to))
    SideMenuSheet(folder.name, listOfNotNull(
        newChat,
        SideAction("Name and colour", Icons.pencil, run = onEdit),
        if (at > 0) SideAction("Move up", Icons.chevronUp) { move(at - 1) } else null,
        if (at >= 0 && at < siblings.size - 1) SideAction("Move down", Icons.chevron) { move(at + 1) } else null,
        // Its chats are kept, in the project.
        SideAction("Remove folder, keep its chats", Icons.trash, danger = true) { app.changeSidebar(change("removeFolder").put("folder", folder.id)) },
    ), onDone)
}

/** What the folder editor works on: a folder, or a new one of a project, with a chat in it when given. */
internal class FolderEdit(val project: String, val folder: ChatFolder? = null, val chat: String? = null)

/** Asks for a folder's name and colour. */
@OptIn(ExperimentalMaterial3Api::class, ExperimentalLayoutApi::class)
@Composable
internal fun FolderSheet(app: RemoteApp, edit: FolderEdit, onDone: () -> Unit) {
    var name by remember(edit) { mutableStateOf(edit.folder?.name.orEmpty()) }
    var color by remember(edit) { mutableStateOf(edit.folder?.color ?: freeColor(app.sidebar.folders?.of(edit.project).orEmpty())) }
    GlassBackdrop()
    ModalBottomSheet(
        onDismissRequest = onDone, containerColor = Palette.surface, scrimColor = GlassScrim,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
    ) {
        Column(Modifier.padding(horizontal = 24.dp).padding(bottom = 24.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
            Text(if (edit.folder == null) "New chat folder" else "Chat folder", style = Type.title)
            Field(name, { name = it }, "Name", KeyboardType.Text, Modifier.fillMaxWidth())
            FlowRow {
                for (id in folderColors.keys) {
                    Box(
                        Modifier.size(40.dp).clip(CircleShape).clickable { color = id }
                            .semantics { contentDescription = id; selected = id == color }
                            .padding(5.dp).border(2.dp, if (id == color) Palette.text else Color.Transparent, CircleShape)
                            .padding(5.dp).background(folderHue(id), CircleShape),
                    )
                }
            }
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                Pill("Cancel", onClick = onDone)
                Spacer(Modifier.width(10.dp))
                Pill(if (edit.folder == null) "Create" else "Save", primary = true, enabled = name.isNotBlank()) {
                    val body = change(if (edit.folder == null) "addFolder" else "editFolder").put("name", name.trim()).put("color", color)
                    if (edit.folder == null) body.put("key", edit.project).put("chat", edit.chat.orEmpty()) else body.put("folder", edit.folder.id)
                    app.changeSidebar(body)
                    onDone()
                }
            }
        }
    }
}
