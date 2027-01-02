// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import org.json.JSONObject

internal fun projectName(path: String) = path.trimEnd('/', '\\').substringAfterLast('/').substringAfterLast('\\')

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ProjectsSheet(app: RemoteApp, onDone: () -> Unit) {
    var requested by remember { mutableStateOf("") }
    var page by remember { mutableStateOf<JSONObject?>(null) }
    var name by remember { mutableStateOf("") }
    var problem by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    // Where the folder is: the target itself, or one of the server's SSH machines.
    var machine by remember { mutableStateOf<SshMachine?>(null) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(app.server, requested, machine) {
        problem = null
        page = null
        try { page = app.projectFolders(requested, machine?.id) }
        catch (cancelled: CancellationException) { throw cancelled }
        catch (failure: Exception) { problem = failure.message ?: "Could not load folders." }
    }
    fun choose(path: String, create: Boolean) {
        busy = true
        scope.launch {
            try { app.addProject(path, create, machine?.id); onDone() }
            catch (cancelled: CancellationException) { throw cancelled }
            catch (failure: Exception) { problem = failure.message ?: "Could not add the project." }
            finally { busy = false }
        }
    }
    GlassBackdrop()
    ModalBottomSheet(onDismissRequest = onDone, containerColor = Palette.surface, scrimColor = GlassScrim, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true)) {
        Column(Modifier.verticalScroll(rememberScrollState()).padding(20.dp).padding(bottom = 24.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Text("Choose a project folder", style = Type.title)
            if (app.machines.isNotEmpty()) {
                Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Pill(app.server?.name?.ifEmpty { null } ?: "This server", primary = machine == null, enabled = !busy, icon = Icons.computer) { machine = null; requested = "" }
                    for (option in app.machines) Pill(option.label, primary = machine == option, enabled = !busy, icon = Icons.terminal) { machine = option; requested = "" }
                }
            }
            Text(
                machine?.let { "Folders are on the SSH machine ${it.label}, in ${it.projects}. The agent's commands, files and terminals run there, as its user, without a sandbox." }
                    ?: "Folders are on the selected phone, desktop or server. Browsing stays within its authorized project area.",
                style = Type.small,
            )
            page?.let { folders ->
                val path = folders.getString("path")
                Text(path, style = Type.small)
                val parent = folders.optString("parent")
                if (parent.isNotEmpty()) Pill("Parent folder", enabled = !busy) { requested = parent }
                val array = folders.getJSONArray("folders")
                for (i in 0 until array.length()) {
                    val child = array.getString(i)
                    Text("▸ " + projectName(child), style = Type.body, modifier = Modifier.fillMaxWidth().clickable(enabled = !busy) { requested = child }.padding(10.dp))
                }
                Pill("Use this folder", primary = true, enabled = !busy && !(app.server?.localPhone == true && path == folders.getString("base"))) { choose(path, false) }
                Text("Create a project folder here", style = Type.headline)
                Field(name, { name = it }, "Folder name", KeyboardType.Text)
                Pill("Create project", enabled = !busy && name.isNotBlank() && name !in listOf(".", "..") && name.none { it == '/' || it == '\\' }) {
                    choose(path.trimEnd('/', '\\') + folders.getString("separator") + name.trim(), true)
                }
            } ?: Text("Loading folders…", style = Type.small)
            problem?.let { Text(it, style = Type.small.copy(color = Palette.danger)) }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun ProjectActionsSheet(app: RemoteApp, path: String, onNewWorktree: () -> Unit = {}, onNewChat: (() -> Unit)? = null, order: List<SideAction> = emptyList(), onDone: () -> Unit) {
    var action by remember(path) { mutableStateOf("") }
    var name by remember(path) { mutableStateOf(projectName(path)) }
    var busy by remember { mutableStateOf(false) }
    var problem by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    fun apply() {
        busy = true
        problem = null
        scope.launch {
            try {
                app.changeProject(path, if (action == "rename") name.trim() else null)
                onDone()
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (failure: Exception) {
                problem = failure.message ?: "Could not change the project."
            } finally {
                busy = false
            }
        }
    }
    GlassBackdrop()
    ModalBottomSheet(
        onDismissRequest = { if (!busy) onDone() },
        containerColor = Palette.surface, scrimColor = GlassScrim,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
    ) {
        Column(
            Modifier.verticalScroll(rememberScrollState()).padding(24.dp).padding(bottom = 24.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            Text(when (action) {
                "theme" -> "Theme"
                "rename" -> "Rename project"
                "env" -> "Environment variables"
                "model" -> "Default model"
                "memory" -> "Project memory"
                "delete" -> "Delete project?"
                else -> projectName(path)
            }, style = Type.title)
            Text(path, style = Type.small)
            when (action) {
                "theme" -> {
                    // A theme of the project's own (#704): its chats use it while on screen.
                    val context = androidx.compose.ui.platform.LocalContext.current
                    val key = "${app.server?.key}|$path"
                    val own = ThemeChoice.projectThemes[key]
                    Text("Its chats use this theme while they are on screen; the others keep the app's.", style = Type.body)
                    Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        Pill("As the app", primary = own == null) { ThemeChoice.setProject(context, key, null); onDone() }
                        for ((id, label) in listOf("dark" to "Dark", "light" to "Light") + ThemeFiles.themes.map { ThemeFiles.PREFIX + it.id to it.name }) {
                            Pill(label, primary = own == id) { ThemeChoice.setProject(context, key, id); onDone() }
                        }
                    }
                }
                "rename" -> {
                    Text("Renames this folder and keeps its contents and chats. Stop its agents and close its terminals first.", style = Type.body)
                    Field(name, { name = it }, "Folder name", KeyboardType.Text)
                    Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                        Pill("Cancel", enabled = !busy, onClick = onDone)
                        Pill("Rename", primary = true, enabled = !busy && name.isNotBlank() && name.trim() != projectName(path) && name.trim() !in listOf(".", "..") && name.none { it == '/' || it == '\\' }) { apply() }
                    }
                }
                "env" -> ProjectEnvEditor(app, path) { action = "" }
                "model" -> ProjectModelEditor(app, path) { action = "" }
                "memory" -> ProjectMemoryEditor(app, path) { action = "" }
                "delete" -> {
                    Text("Permanently deletes this folder, ALL its files and subfolders, and its chats. This cannot be undone. Stop its agents and close its terminals first.", style = Type.body)
                    Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                        Pill("Cancel", enabled = !busy, onClick = onDone)
                        Pill(if (busy) "Deleting…" else "Delete project and files", primary = true, enabled = !busy) { apply() }
                    }
                }
                else -> {
                    onNewChat?.let { Pill("New chat in ${projectName(path)}", primary = true, icon = Icons.plus) { onDone(); it() } }
                    // Its place in the drawer: pin, unpin, move (#699).
                    for (entry in order) Pill(entry.label, icon = entry.icon) { onDone(); entry.run() }
                    if (app.repositories[path]?.let { it.loaded && it.error == null } == true) {
                        Pill("New worktree", icon = Icons.branch) { onDone(); onNewWorktree() }
                        Pill("Repository", icon = Icons.branch) { onDone(); app.repositoryOpen = path }
                    }
                    // As in the desktop's project menu (#693, #694).
                    Pill("Environment variables", icon = Icons.terminal) { action = "env" }
                    Pill("Default model", icon = Icons.sliders) { action = "model" }
                    Pill("Project memory", icon = Icons.document) { action = "memory" }
                    val twin = copyOf(app.chats.filter { (app.worktrees[it.workspace] ?: it.workspace) == path })
                    for (one in transferActions(app, if (app.server?.localPhone == true) PHONE_TARGET else app.server?.key.orEmpty(), projectName(path), path, twin = twin)) {
                        Pill(one.label, icon = one.icon) { onDone(); one.run() }
                    }
                    if (app.projectActions) {
                        Pill("Rename") { action = "rename" }
                        Pill("Delete project") { action = "delete" }
                    }
                    Pill("Theme") { action = "theme" }
                }
            }
            problem?.let { Text(it, style = Type.small.copy(color = Palette.danger)) }
        }
    }
}

/**
 * A project's environment variables (#693, the desktop's #408): its chats'
 * commands, background tasks and terminals get them, on its target. One
 * NAME=value per line; Save replaces them all, none forgets them. They are
 * kept where the project is, never logged nor put in a prompt.
 */
@Composable
private fun ProjectEnvEditor(app: RemoteApp, path: String, onDone: () -> Unit) {
    var text by remember(path) { mutableStateOf<String?>(null) }
    var problem by remember(path) { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(path) {
        try {
            val env = app.projectEnv(path)
            text = env.keys().asSequence().sorted().joinToString("\n") { it + "=" + env.optString(it) }
        } catch (cancelled: CancellationException) { throw cancelled }
        catch (failure: Exception) { problem = failure.message ?: "Could not read the variables." }
    }
    Text("Its chats' commands, background tasks and terminals get them. One NAME=value per line.", style = Type.body)
    val current = text
    if (current == null) {
        if (problem == null) WorkRing("wait", 24.dp)
    } else {
        BasicTextField(
            current, { text = it },
            Modifier.fillMaxWidth().heightIn(min = 120.dp).background(Palette.code, RoundedCornerShape(10.dp))
                .border(1.dp, Palette.border, RoundedCornerShape(10.dp)).padding(12.dp),
            textStyle = Type.mono, cursorBrush = SolidColor(Palette.amber),
        )
    }
    Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        Pill("Back", enabled = !busy, onClick = onDone)
        Pill("Save", primary = true, enabled = !busy && current != null) {
            val env = JSONObject()
            for (line in current.orEmpty().lines()) {
                val at = line.indexOf('=')
                if (line.isBlank()) continue
                if (at <= 0) { problem = "Not NAME=value: ${line.trim()}"; return@Pill }
                env.put(line.substring(0, at).trim(), line.substring(at + 1))
            }
            busy = true
            problem = null
            scope.launch {
                try { app.saveProjectEnv(path, env); onDone() }
                catch (cancelled: CancellationException) { throw cancelled }
                catch (failure: Exception) { problem = failure.message ?: "Could not save the variables." }
                finally { busy = false }
            }
        }
    }
    problem?.let { Text(it, style = Type.small.copy(color = Palette.danger)) }
}

/**
 * A project's default model: its new chats start on that account, model
 * and effort, as on the desktop ("Default model…"). Chats already made keep
 * theirs; with none, a new chat takes the model last chosen.
 */
@OptIn(androidx.compose.foundation.layout.ExperimentalLayoutApi::class)
@Composable
private fun ProjectModelEditor(app: RemoteApp, path: String, onDone: () -> Unit) {
    var account by remember(path) { mutableStateOf("") }
    var model by remember(path) { mutableStateOf("") }
    var effort by remember(path) { mutableStateOf("") }
    var loaded by remember(path) { mutableStateOf(false) }
    var problem by remember(path) { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(path) {
        try {
            val reply = app.projectModel(path)
            account = reply.optString("account"); model = reply.optString("model"); effort = reply.optString("effort")
            loaded = true
        } catch (cancelled: CancellationException) { throw cancelled }
        catch (failure: Exception) { problem = failure.message ?: "Could not read the default model." }
    }
    Text("New chats of this project start on this model. Chats already made keep theirs. With none, a new chat takes the model last chosen.", style = Type.body)
    if (!loaded) {
        if (problem == null) WorkRing("wait", 24.dp)
    } else {
        val chosen = app.models.firstOrNull { it.account == account && it.id == model }
        FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Pill("None", primary = chosen == null) { account = ""; model = ""; effort = "" }
            for (option in app.models.sortedBy { it.label }) {
                Pill(option.label, primary = option == chosen) {
                    account = option.account; model = option.id
                    if (option.efforts.none { it.value == effort }) effort = ""
                }
            }
        }
        if (chosen != null && chosen.efforts.isNotEmpty()) {
            Text("Effort", style = Type.small)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Pill("The model's default", primary = effort.isEmpty()) { effort = "" }
                for (option in chosen.efforts) Pill(option.label, primary = option.value == effort) { effort = option.value }
            }
        }
    }
    Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        Pill("Back", enabled = !busy, onClick = onDone)
        Pill("Save", primary = true, enabled = !busy && loaded) {
            busy = true
            problem = null
            scope.launch {
                try { app.saveProjectModel(path, account, model, effort); onDone() }
                catch (cancelled: CancellationException) { throw cancelled }
                catch (failure: Exception) { problem = failure.message ?: "Could not save the default model." }
                finally { busy = false }
            }
        }
    }
    problem?.let { Text(it, style = Type.small.copy(color = Palette.danger)) }
}

/**
 * Project memory (#694): the project's AGENTS.md, the instructions every
 * agent reads there and where the agent saves what it learns about the
 * project. A file of the project: written only with Save, and refused when
 * it changed since it was read.
 */
@Composable
private fun ProjectMemoryEditor(app: RemoteApp, path: String, onDone: () -> Unit) {
    var read by remember(path) { mutableStateOf<String?>(null) } // as read, for Save's check
    var text by remember(path) { mutableStateOf("") }
    var exists by remember(path) { mutableStateOf(true) }
    var problem by remember(path) { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(path) {
        try {
            val (memory, found) = app.projectMemory(path)
            read = memory
            text = memory
            exists = found
        } catch (cancelled: CancellationException) { throw cancelled }
        catch (failure: Exception) { problem = failure.message ?: "Could not read AGENTS.md." }
    }
    Text(
        if (exists) "AGENTS.md: what every agent reads in this project, and where it saves what it learns about it."
        else "No AGENTS.md yet: Save creates it. Every agent reads it in this project.",
        style = Type.body,
    )
    val before = read
    if (before == null) {
        if (problem == null) WorkRing("wait", 24.dp)
    } else {
        BasicTextField(
            text, { text = it },
            Modifier.fillMaxWidth().heightIn(min = 180.dp).background(Palette.code, RoundedCornerShape(10.dp))
                .border(1.dp, Palette.border, RoundedCornerShape(10.dp)).padding(12.dp),
            textStyle = Type.mono, cursorBrush = SolidColor(Palette.amber),
        )
    }
    Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        Pill("Back", enabled = !busy, onClick = onDone)
        Pill("Save", primary = true, enabled = !busy && before != null && text != before) {
            busy = true
            problem = null
            scope.launch {
                try { app.saveProjectMemory(path, before.orEmpty(), text); onDone() }
                catch (cancelled: CancellationException) { throw cancelled }
                catch (failure: Exception) { problem = failure.message ?: "Could not save AGENTS.md." }
                finally { busy = false }
            }
        }
    }
    problem?.let { Text(it, style = Type.small.copy(color = Palette.danger)) }
}
