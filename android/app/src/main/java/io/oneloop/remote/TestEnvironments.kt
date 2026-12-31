// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import java.net.URLEncoder
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import org.json.JSONArray
import org.json.JSONObject

// The test environments of the computer or server this app is paired with
// (docs/TEST-ENVIRONMENTS.md): what the open chat uses or waits for, the
// settings page, and the choice each project makes. The machines are reached
// from there, never from the phone.

/** A chat's turn on a test environment, or its place in the line; times in Unix milliseconds (0: none). */
data class EnvironmentTurn(
    val ticket: String, val name: String, val kind: String, val system: String, val title: String, val task: String,
    val state: String, val position: Int, val ahead: String, val aheadUntil: Long, val until: Long,
) {
    companion object {
        fun from(o: JSONObject) = EnvironmentTurn(
            o.optString("ticket"), o.optString("name"), o.optString("kind"), o.optString("system"), o.optString("title"), o.optString("task"),
            o.optString("state"), o.optInt("position"), o.optString("ahead"), o.optLong("aheadUntil"), o.optLong("until"),
        )

        fun list(array: JSONArray?): List<EnvironmentTurn> = (0 until (array?.length() ?: 0)).mapNotNull { i -> array!!.optJSONObject(i)?.let(::from) }
    }
}

/** A turn's state in a word or two, as on the desktop. */
internal fun environmentState(turn: EnvironmentTurn): String = when (turn.state) {
    "waiting" -> "Waiting · #${turn.position.coerceAtLeast(1)}"
    "preparing" -> "Getting ready"
    "cleaning" -> "Cleaning up"
    else -> "In use"
}

internal fun environmentTime(leftMillis: Long): String {
    val seconds = (leftMillis.coerceAtLeast(0) + 500) / 1000
    return when {
        seconds >= 3600 -> "%d h %02d min".format(seconds / 3600, seconds % 3600 / 60)
        seconds >= 60 -> "${seconds / 60} min"
        else -> "$seconds s"
    }
}

/** The rest: the time left, or who is ahead and until when, then what the agent does there. */
internal fun environmentDetail(turn: EnvironmentTurn, now: Long, withAhead: Boolean = true): String {
    val parts = mutableListOf<String>()
    if (turn.state == "active") parts += environmentTime(turn.until - now) + " left"
    if (turn.state == "waiting" && withAhead && turn.ahead.isNotEmpty()) {
        parts += "Used by " + turn.ahead + if (turn.aheadUntil > 0) ", " + environmentTime(turn.aheadUntil - now) + " left at most" else ""
    }
    if (turn.task.isNotEmpty()) parts += turn.task
    return parts.joinToString(" · ")
}

/** A project's name from its access key, a folder of the paired computer or of one of its machines. */
internal fun environmentProject(key: String): String = key.substring(key.lastIndexOfAny(charArrayOf('/', '\\')) + 1)

/**
 * The environment the editor describes, as the computer saves it; [original]
 * is the one it changes. An [IllegalArgumentException] says what to correct;
 * the computer checks the rest.
 */
internal fun environmentInput(original: JSONObject?, kind: String, auth: String, fresh: Boolean, noApproval: Boolean, hostKey: String, fields: Map<String, String>): JSONObject {
    val env = JSONObject()
    original?.optString("id")?.takeIf { it.isNotEmpty() }?.let { env.put("id", it) }
    env.put("kind", kind).put("auth", auth).put("hostKey", hostKey).put("noApproval", noApproval)
    for (key in listOf("name", "host", "user", "keyPath", "serial", "image", "memory", "cpus", "options", "command", "notes", "before", "after")) {
        env.put(key, fields[key].orEmpty().trim())
    }
    val container = fields["container"].orEmpty().trim()
    require(kind != "docker" || fresh || container.isNotEmpty()) { "Enter the container's name" }
    env.put("container", if (fresh) "" else container)
    for ((key, what) in listOf("port" to "The port", "slots" to "“At once”", "minutes" to "A turn", "maxMinutes" to "The limit")) {
        val text = fields[key].orEmpty().trim()
        val value = if (text.isEmpty()) (if (key == "port") 22 else 0) else text.toIntOrNull()?.takeIf { it > 0 }
        env.put(key, requireNotNull(value) { "$what must be a whole number, 1 or more" })
    }
    val password = fields["password"].orEmpty()
    val passphrase = fields["passphrase"].orEmpty()
    return JSONObject().put("environment", env)
        .put("secrets", JSONObject().put("password", password).put("passphrase", passphrase))
        .put("keep", original != null && password.isEmpty() && passphrase.isEmpty())
}

private fun environmentIcon(kind: String, system: String) = when {
    kind == "android" || system == "Android" -> Icons.phone
    kind == "docker" -> Icons.server
    kind == "command" -> Icons.terminal
    else -> Icons.computer
}

@Composable
private fun stateInk(state: String): Color = when (state) {
    "active" -> Palette.added
    "waiting" -> Palette.amber
    else -> Palette.muted
}

/** The time, read each second while something counts down. */
@Composable
private fun ticking(on: Boolean): Long {
    var now by remember { mutableLongStateOf(System.currentTimeMillis()) }
    LaunchedEffect(on) {
        while (on) {
            now = System.currentTimeMillis()
            delay(1000 - now % 1000)
        }
    }
    return now
}

/** What the open chat uses or waits for, above the composer, with the button that gives it back. */
@Composable
internal fun EnvironmentTray(app: RemoteApp, turns: List<EnvironmentTurn>) {
    val now = ticking(turns.isNotEmpty())
    Column(
        Modifier.padding(bottom = 6.dp).widthIn(max = 760.dp).fillMaxWidth().background(Palette.popover, RoundedCornerShape(12.dp))
            .border(1.dp, Palette.borderSoft, RoundedCornerShape(12.dp)).padding(start = 12.dp, end = 6.dp, top = 4.dp, bottom = 4.dp),
        verticalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        for (turn in turns) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Icon(environmentIcon(turn.kind, turn.system), null, tint = Palette.muted, modifier = Modifier.size(16.dp))
                Spacer(Modifier.width(8.dp))
                Column(Modifier.weight(1f).padding(vertical = 4.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(turn.name, style = Type.small.copy(color = Palette.text, fontWeight = FontWeight.SemiBold), maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
                        Spacer(Modifier.width(8.dp))
                        stateInk(turn.state).let { Tag(environmentState(turn), it, it.copy(alpha = 0.16f)) }
                    }
                    environmentDetail(turn, now).takeIf { it.isNotEmpty() }?.let {
                        Text(it, style = Type.caption.copy(color = Palette.muted), maxLines = 2, overflow = TextOverflow.Ellipsis)
                    }
                }
                if (turn.state != "cleaning") {
                    Spacer(Modifier.width(8.dp))
                    Pill(if (turn.state == "waiting") "Leave" else "Return", enabled = app.connected) { app.endEnvironment(turn.ticket) }
                }
            }
        }
    }
}

/** Settings → Test environments: those of the paired computer, who uses each, and the editor of one. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun TestEnvironmentsSection(app: RemoteApp) {
    val scope = rememberCoroutineScope()
    var view by remember(app.server) { mutableStateOf<JSONObject?>(null) }
    var problem by remember(app.server) { mutableStateOf<String?>(null) }
    var notice by remember(app.server) { mutableStateOf<String?>(null) }
    var busy by remember(app.server) { mutableStateOf(false) }
    var editing by remember(app.server) { mutableStateOf<JSONObject?>(null) } // {} for a new one
    var removing by remember(app.server) { mutableStateOf("") }
    // What the last action was on: its answer shows there, in reach of the finger.
    var about by remember(app.server) { mutableStateOf("") }
    // A machine never met: its key waits for the user's trust, then what follows runs.
    var trust by remember(app.server) { mutableStateOf<Pair<String, () -> Unit>?>(null) }

    fun run(id: String, block: suspend () -> Unit) {
        about = id
        busy = true
        problem = null
        notice = null
        scope.launch {
            try {
                block()
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (failure: Exception) {
                problem = failure.message ?: "Could not reach the test environments."
            } finally {
                busy = false
            }
        }
    }
    suspend fun post(action: String, body: JSONObject) { view = app.extensionsCall("/api/environments/$action", body, 40000) }
    fun test(id: String, input: JSONObject, tested: suspend (JSONObject) -> Unit): Unit = run(id) {
        val result = app.extensionsCall("/api/environments/test", input, 75000)
        val key = result.optString("hostKey")
        if (key.isEmpty()) {
            result.optString("system").takeIf { it.isNotEmpty() }?.let { input.getJSONObject("environment").put("system", it) }
            tested(input)
            notice = result.optString("detail")
        } else {
            trust = key to {
                input.getJSONObject("environment").put("hostKey", key)
                test(id, input, tested)
            }
        }
    }

    LaunchedEffect(app.server, app.connected) {
        while (app.connected) { // the line moves
            try {
                view = app.extensionsCall("/api/environments")
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (failure: Exception) {
                if (view == null) problem = failure.message ?: "Could not read the test environments."
            }
            delay(4000)
        }
    }

    Text("Test environments", style = Type.title)
    Text("Machines your agents can test on, reached from the paired computer: a PC or VM over SSH, an Android device, a container… They take turns, and 1loop cleans up in between. No project uses one until you choose it in the project's menu.", style = Type.small)

    @Composable
    fun answer() {
        problem?.let { Text(it, style = Type.small.copy(color = Palette.danger)) }
        notice?.let { Text(it, style = Type.small) }
        trust?.let { (key, next) ->
            Text("Trust this machine?", style = Type.body)
            Text("1loop never connected to it. Its host key is $key. Trust it if it is the machine's, as ssh asks.", style = Type.small)
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Pill("Cancel") { trust = null }
                Pill("Trust", primary = true, enabled = app.connected && !busy) { trust = null; next() }
            }
        }
    }
    if (view == null) answer()
    val current = view ?: return
    current.optString("problem").takeIf { it.isNotEmpty() }?.let {
        Text("The saved environments are unreadable: $it", style = Type.small.copy(color = Palette.danger))
        return
    }
    val draft = editing
    if (draft != null) {
        EnvironmentEditor(
            app, draft, current.optJSONArray("kinds"), busy, onProblem = { problem = it },
            onTest = { input, answered -> test("", input) { answered(it.getJSONObject("environment")) } },
            onSave = { input -> run("") { post("save", input); editing = null } },
            onCancel = { editing = null; problem = null; notice = null; trust = null },
        ) { answer() }
        return
    }
    Row { Pill("Add environment", icon = Icons.plus, enabled = app.connected && !busy) { editing = JSONObject(); problem = null; notice = null; trust = null } }
    val environments = current.optJSONArray("environments") ?: JSONArray()
    if ((0 until environments.length()).none { environments.optJSONObject(it)?.optString("id") == about }) answer()
    if (environments.length() == 0) Text("No test environment yet.", style = Type.small)
    val now = ticking(environments.length() > 0)
    for (i in 0 until environments.length()) {
        val env = environments.optJSONObject(i) ?: continue
        val id = env.optString("id")
        val line = EnvironmentTurn.list(env.optJSONArray("line"))
        EnvironmentCard {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Icon(environmentIcon(env.optString("kind"), env.optString("system")), null, tint = Palette.muted, modifier = Modifier.size(18.dp))
                Spacer(Modifier.width(8.dp))
                Text(env.optString("name"), style = Type.body)
            }
            Text(listOf(kindLabel(current, env.optString("kind")), env.optString("address"), env.optString("system")).filter { it.isNotEmpty() }.distinct().joinToString(" · "), style = Type.small)
            val projects = env.optJSONArray("projects") ?: JSONArray()
            Text(if (projects.length() == 0) "No project uses it yet" else "Used by " + (0 until projects.length()).joinToString(", ") { environmentProject(projects.optString(it)) }, style = Type.small)
            env.optString("trouble").takeIf { it.isNotEmpty() }?.let { Text("Not fully cleaned: $it. 1loop tries again before the next turn.", style = Type.small.copy(color = Palette.danger)) }
            env.optString("busy").takeIf { it.isNotEmpty() }?.let { Text("Used now by $it", style = Type.small) }
            for (turn in line) Row(verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    stateInk(turn.state).let { Tag(environmentState(turn), it, it.copy(alpha = 0.16f)) }
                    Text(listOf(turn.title.ifEmpty { "A chat" }, environmentDetail(turn, now, withAhead = false)).filter { it.isNotEmpty() }.joinToString(" · "), style = Type.small)
                }
                if (turn.state != "cleaning") Pill(if (turn.state == "waiting") "Remove" else "Take back", enabled = app.connected && !busy) {
                    run(id) { post("end", JSONObject().put("ticket", turn.ticket)) }
                }
            }
            if (removing == id) {
                Text("1loop forgets how to reach it. The machine itself is not touched." + if (line.isEmpty()) "" else " The chats that use it or wait for it lose their turn.", style = Type.small)
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Pill("Cancel") { removing = "" }
                    Pill("Remove it", primary = true, enabled = app.connected && !busy) { run(id) { post("delete", JSONObject().put("id", id)); removing = "" } }
                }
            } else {
                FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Pill("Test", enabled = app.connected && !busy) {
                        val known = env.optString("hostKey") to env.optString("system")
                        test(id, JSONObject().put("environment", savedEnvironment(env)).put("secrets", JSONObject()).put("keep", true)) { input ->
                            if (input.getJSONObject("environment").let { it.optString("hostKey") to it.optString("system") } != known) post("save", input)
                        }
                    }
                    Pill("Edit", enabled = app.connected && !busy) { editing = env; problem = null; notice = null; trust = null }
                    Pill("Remove", enabled = app.connected && !busy) { removing = id }
                }
            }
            if (about == id) answer()
        }
    }
}

/** What a settings page got, without what only the page shows. */
private fun savedEnvironment(view: JSONObject): JSONObject = JSONObject(view.toString()).also { copy ->
    for (key in listOf("address", "hasPassword", "hasPassphrase", "projects", "line", "busy", "trouble")) copy.remove(key)
}

private fun kindLabel(view: JSONObject, kind: String): String {
    val kinds = view.optJSONArray("kinds") ?: return kind
    return (0 until kinds.length()).mapNotNull { kinds.optJSONObject(it) }.firstOrNull { it.optString("id") == kind }?.optString("label") ?: kind
}

@Composable
private fun EnvironmentCard(content: @Composable () -> Unit) {
    Column(
        Modifier.fillMaxWidth().border(1.dp, Palette.borderSoft, RoundedCornerShape(12.dp)).padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) { content() }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun EnvironmentEditor(
    app: RemoteApp, original: JSONObject, kinds: JSONArray?, busy: Boolean, onProblem: (String?) -> Unit,
    onTest: (JSONObject, (JSONObject) -> Unit) -> Unit, onSave: (JSONObject) -> Unit, onCancel: () -> Unit, answer: @Composable () -> Unit,
) {
    val saved = original.optString("id").isNotEmpty()
    val scope = rememberCoroutineScope()
    val fields = remember(original) {
        mutableStateMapOf<String, String>().also { map ->
            for (key in listOf("name", "host", "user", "keyPath", "serial", "image", "container", "memory", "cpus", "options", "command", "notes", "before", "after")) map[key] = original.optString(key)
            for (key in listOf("port", "slots", "minutes", "maxMinutes")) map[key] = original.optInt(key).takeIf { it > 0 }?.toString().orEmpty()
        }
    }
    var kind by remember(original) { mutableStateOf(original.optString("kind").ifEmpty { "ssh" }) }
    var auth by remember(original) { mutableStateOf(original.optString("auth").ifEmpty { "password" }) }
    var fresh by remember(original) { mutableStateOf(original.optString("container").isEmpty()) }
    var noApproval by remember(original) { mutableStateOf(original.optBoolean("noApproval")) }
    var hostKey by remember(original) { mutableStateOf(original.optString("hostKey")) }
    var system by remember(original) { mutableStateOf(original.optString("system")) }
    var devices by remember(original) { mutableStateOf<List<String>>(emptyList()) }

    @Composable
    fun field(key: String, title: String, hint: String = "", keyboard: KeyboardType = KeyboardType.Text, password: Boolean = false) {
        Text(title, style = Type.small)
        Field(fields[key].orEmpty(), { fields[key] = it }, hint, keyboard, password = password)
    }

    @Composable
    fun choice(options: List<Pair<String, String>>, chosen: String, choose: (String) -> Unit) {
        FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            for ((id, label) in options) Pill(label, primary = id == chosen, enabled = !busy) { choose(id) }
        }
    }

    fun input(use: (JSONObject) -> Unit) {
        try {
            val made = environmentInput(original.takeIf { saved }, kind, auth, fresh, noApproval, hostKey, fields)
            made.getJSONObject("environment").put("system", system)
            onProblem(null)
            use(made)
        } catch (wrong: IllegalArgumentException) {
            onProblem(wrong.message)
        }
    }

    EnvironmentCard {
        Text(if (saved) "Edit “${original.optString("name")}”" else "Add test environment", style = Type.body)
        field("name", "Name", "Windows 11, Pixel, Debian…")
        choice((0 until (kinds?.length() ?: 0)).mapNotNull { kinds!!.optJSONObject(it) }.map { it.optString("id") to it.optString("label") }, kind) { kind = it }
        when (kind) {
            "ssh" -> {
                field("host", "Address", "Host name or IP address", KeyboardType.Uri)
                field("port", "Port", "22", KeyboardType.Number)
                field("user", "User")
                choice(listOf("password" to "Password", "key" to "Private key", "agent" to "SSH agent"), auth) { auth = it }
                if (auth == "password") field("password", "Password", if (original.optBoolean("hasPassword")) "Saved · leave empty to keep it" else "", KeyboardType.Password, password = true)
                if (auth == "key") {
                    field("keyPath", "Private key, a file of the paired computer", "/home/me/.ssh/id_ed25519", KeyboardType.Uri)
                    field("passphrase", "Key passphrase", if (original.optBoolean("hasPassphrase")) "Saved · leave empty to keep it" else "Only for a protected key", KeyboardType.Password, password = true)
                }
            }
            "android" -> {
                field("serial", "Device, by its network address or its USB serial number", "192.168.1.20:5555", KeyboardType.Uri)
                Pill("Find devices", enabled = app.connected && !busy) {
                    scope.launch {
                        try {
                            val found = app.extensionsCall("/api/environments/devices").optJSONArray("devices")
                            devices = (0 until (found?.length() ?: 0)).map { found!!.optString(it) }
                            onProblem(if (devices.isEmpty()) "adb sees no device on the paired computer." else null)
                        } catch (cancelled: CancellationException) {
                            throw cancelled
                        } catch (failure: Exception) {
                            onProblem(failure.message ?: "Could not list the devices.")
                        }
                    }
                }
                choice(devices.map { it to it }, fields["serial"].orEmpty()) { fields["serial"] = it }
            }
            "docker" -> {
                choice(listOf("fresh" to "A new container each turn", "there" to "One that already runs"), if (fresh) "fresh" else "there") { fresh = it == "fresh" }
                if (fresh) {
                    field("image", "Image", "debian:stable")
                    field("memory", "Memory at most", "2g")
                    field("cpus", "CPUs at most", "2")
                    field("slots", "Containers at once", "1", KeyboardType.Number)
                    field("options", "More docker run options")
                } else field("container", "Container")
            }
            else -> field("command", "Command to put before a program to run it there", "podman exec -i box")
        }
        field("minutes", "Minutes a turn lasts", "30", KeyboardType.Number)
        field("maxMinutes", "Most minutes an agent can ask for", "120", KeyboardType.Number)
        field("notes", "Notes for the agent", "Installed tools, quirks, what not to touch")
        field("before", "Command run on the paired computer before each turn")
        field("after", "And after it")
        Row(verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f).padding(end = 12.dp)) {
                Text("Run without asking", style = Type.body)
                Text("The agent's commands there skip the chat's approval mode. For a machine you can lose.", style = Type.small)
            }
            Toggle(noApproval, enabled = !busy) { noApproval = it }
        }
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Pill("Cancel", enabled = !busy, onClick = onCancel)
            Pill(if (busy) "Wait…" else "Test", enabled = app.connected && !busy) { input { onTest(it) { answered -> hostKey = answered.optString("hostKey"); system = answered.optString("system") } } }
            Pill("Save", primary = true, enabled = app.connected && !busy) { input(onSave) }
        }
        answer()
    }
}

/** The project sheet's choice: which test environments its agents may use. */
@Composable
internal fun ProjectEnvironmentsEditor(app: RemoteApp, path: String, onDone: () -> Unit) {
    val route = "/api/projects/environments?path=" + URLEncoder.encode(path, "UTF-8")
    var overview by remember(path) { mutableStateOf<JSONObject?>(null) }
    var chosen by remember(path) { mutableStateOf<List<String>>(emptyList()) }
    var problem by remember(path) { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(path) {
        try {
            val access = app.extensionsCall(route).optJSONArray("environments")
            chosen = (0 until (access?.length() ?: 0)).map { access!!.optString(it) }
            overview = app.extensionsCall("/api/environments")
        } catch (cancelled: CancellationException) { throw cancelled }
        catch (failure: Exception) { problem = failure.message ?: "Could not read the test environments." }
    }
    Text("What this project's agents may test on. They do not hear of the others.", style = Type.body)
    val view = overview
    val environments = view?.optJSONArray("environments") ?: JSONArray()
    if (view == null) {
        if (problem == null) WorkRing("wait", 24.dp)
    } else if (environments.length() == 0) {
        Text("No test environment yet. Add a PC, a phone or a container in Settings first.", style = Type.small)
    }
    for (i in 0 until environments.length()) {
        val env = environments.optJSONObject(i) ?: continue
        val id = env.optString("id")
        Row(verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f).padding(end = 12.dp)) {
                Text(env.optString("name"), style = Type.body)
                Text(listOf(kindLabel(view!!, env.optString("kind")), env.optString("system"), if (env.optBoolean("noApproval")) "runs commands without asking" else "").filter { it.isNotEmpty() }.distinct().joinToString(" · "), style = Type.small)
            }
            Toggle(id in chosen, enabled = !busy) { on -> chosen = if (on) chosen + id else chosen - id }
        }
    }
    Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        Pill("Back", enabled = !busy, onClick = onDone)
        if (environments.length() > 0) Pill("Save", primary = true, enabled = !busy) {
            busy = true
            problem = null
            scope.launch {
                try { app.extensionsCall(route, JSONObject().put("environments", JSONArray(chosen))); onDone() }
                catch (cancelled: CancellationException) { throw cancelled }
                catch (failure: Exception) { problem = failure.message ?: "Could not save the choice." }
                finally { busy = false }
            }
        }
    }
    problem?.let { Text(it, style = Type.small.copy(color = Palette.danger)) }
}
