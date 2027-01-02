// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

// Chats and projects transferred between this phone and a paired device
// (internal/projectsync). This phone's engine leads them, whichever way they
// go: the app asks it what would go, then follows it.

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONObject

/** Where a chat that was transferred is, or where its copy is (remoteapi.Away). */
data class Away(val device: String, val state: String, val folder: String = "", val chat: String = "", val peer: String = "") {
    /** It is there: not on its way. */
    val gone get() = state == "away"

    companion object {
        fun from(o: JSONObject) = Away(o.optString("device"), o.optString("state"), o.optString("folder"), o.optString("chat"), o.optString("peer"))
    }

    /** That device among the paired ones: by its certificate, as two can have the same name. */
    fun among(servers: List<Server>): Server? {
        val paired = servers.filter { !it.localPhone && it.token.isNotEmpty() }
        return paired.firstOrNull { peer.isNotEmpty() && it.fingerprint.replace(":", "").lowercase() == peer }
            ?: paired.firstOrNull { (peer.isEmpty() || it.fingerprint.isEmpty()) && it.name == device }
    }
}

/** What a transfer is offered for: a chat, a project with its chats ([chat] null), or every agent at work here ([working]). */
data class TransferOffer(val title: String, val project: String, val chat: String? = null, val from: Server? = null, val working: Boolean = false, val to: Server? = null) {
    val whole get() = chat == null && !working

    fun body(peer: Server, keep: Boolean, all: Boolean, recent: Boolean = false): JSONObject = JSONObject()
        .put("peer", JSONObject().put("url", peer.baseURL).put("token", peer.token).put("fingerprint", peer.fingerprint))
        .put("peerName", peer.name).put("direction", if (from == null) "push" else "pull").put("keep", keep).put("all", all).put("recent", recent).put("working", working)
        .put("items", JSONArray().apply {
            if (!working) put(JSONObject().put("project", project).put("title", title).put("chats", chat?.let { JSONArray().put(it) } ?: JSONObject.NULL))
        })
}

/** One transfer as this phone's engine tells it. */
data class TransferProgress(val id: String, val title: String, val to: String, val phase: String, val text: String, val finished: Boolean, val cancel: Boolean, val moved: Boolean, val again: Boolean = false)

data class Transfers(val list: List<TransferProgress> = emptyList(), val part: Float = 0f, val busy: Boolean = false, val working: Int = 0) {
    /** Some did not go: one that failed after its work moved did. */
    val stayed get() = list.any { it.phase != "done" && !it.moved }
    val headline: String get() {
        val last = list.lastOrNull() ?: return ""
        val failed = list.count { it.phase == "failed" && !it.moved }
        return when {
            busy && last.again -> "Synchronizing with ${last.to} · ${(part * 100).toInt()} %"
            busy -> "Transferring to ${last.to} · ${(part * 100).toInt()} %"
            failed == list.size -> "Not transferred"
            failed > 0 -> "${list.size - failed} of ${list.size} transferred to ${last.to}"
            last.again -> "Synchronized with ${last.to}"
            else -> "Transferred to ${last.to}"
        }
    }

    companion object {
        fun from(o: JSONObject): Transfers {
            val array = o.optJSONArray("transfers") ?: JSONArray()
            return Transfers((0 until array.length()).map { i ->
                val one = array.getJSONObject(i)
                val state = one.getJSONObject("state")
                TransferProgress(state.optString("id"), state.optString("title"), state.optString("to"), state.optString("phase"), one.optString("text"),
                    one.optBoolean("finished"), state.optBoolean("cancel"), state.optBoolean("moved"), state.optBoolean("again"))
            }, o.optDouble("part", 0.0).toFloat().coerceIn(0f, 1f), o.optBoolean("busy"), o.optInt("working"))
        }
    }
}

/**
 * What a transfer would do; [large] asks how much of a large chat goes, empty when none is; [conflict] whether what was
 * changed there since is overwritten, empty when nothing was. [again]: both had it already, and only what differs is sent.
 */
class TransferPreview(val id: String, val lines: List<String>, val problem: String, val large: String, val conflict: String = "", val again: Boolean = false) {
    companion object {
        fun from(o: JSONObject): TransferPreview {
            val lines = o.optJSONArray("lines") ?: JSONArray()
            val preview = o.optJSONObject("preview")
            return TransferPreview(
                o.optString("id"), (0 until lines.length()).map { lines.getString(it) }, preview?.optString("problem").orEmpty(), o.optString("large"),
                o.optString("conflict"), preview?.optBoolean("again") == true,
            )
        }
    }
}

class TransferStore(private val app: RemoteApp, private val scope: CoroutineScope) {
    var offer by mutableStateOf<TransferOffer?>(null)
    var shown by mutableStateOf(false)
    var now by mutableStateOf(Transfers())
        private set
    var allOfThem by mutableStateOf(false) // every agent at work here: this phone can then be turned off
        private set
    private var watching: Job? = null

    private suspend fun <T> engine(ask: (Api) -> T): T = withContext(Dispatchers.IO) {
        ask(Api(app.local.activeServer.value ?: throw ApiError("Start the agent on this phone first (Local phone).")))
    }

    suspend fun preview(offer: TransferOffer, peer: Server, keep: Boolean, all: Boolean): TransferPreview =
        TransferPreview.from(engine { it.post("/api/local/transfers", offer.body(peer, keep, all).put("preview", true), readTimeout = 600_000) })

    suspend fun start(offer: TransferOffer, peer: Server, keep: Boolean, all: Boolean, recent: Boolean, preview: String) {
        now = Transfers.from(engine { it.post("/api/local/transfers", offer.body(peer, keep, all, recent).put("id", preview)) })
        allOfThem = offer.working
        shown = true
        watch()
    }

    /** Follows the transfers that go on, those taken up again after a restart too. */
    fun watch() {
        if (watching?.isActive == true) return
        watching = scope.launch {
            while (true) {
                try {
                    now = Transfers.from(engine { it.get("/api/local/transfers") })
                } catch (cancelled: CancellationException) {
                    throw cancelled
                } catch (_: Exception) { // the engine stopped: it takes them up again when it starts
                    if (app.local.activeServer.value == null) return@launch
                    delay(2000)
                    continue
                }
                if (!now.busy) return@launch
                delay(500)
            }
        }
    }

    fun change(action: String, which: (TransferProgress) -> Boolean) {
        val ids = now.list.filter(which).map { it.id }
        scope.launch {
            for (id in ids) runCatching { engine { it.post("/api/local/transfers/$id/$action", JSONObject()) } }.onSuccess { now = Transfers.from(it) }
            watch()
        }
    }

    fun close() {
        shown = false
        if (!now.busy) change("dismiss") { true }
    }
}

/** The transfer being offered, and the progress of those that go on: over any page. */
@Composable
internal fun TransferSheets(app: RemoteApp) {
    val store = app.transfers
    val engine by app.local.activeServer.collectAsState()
    LaunchedEffect(engine?.port) { if (engine != null) store.watch() }
    store.offer?.let { OfferSheet(app, it) { store.offer = null } }
    if (store.shown && store.now.list.isNotEmpty()) ProgressSheet(store)
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun OfferSheet(app: RemoteApp, offer: TransferOffer, onDone: () -> Unit) {
    val peers = remember(offer) { offer.from?.let { listOf(it) } ?: app.servers.filter { !it.localPhone && it.token.isNotEmpty() } }
    var peer by remember(offer) { mutableStateOf(peers.firstOrNull { it.key == offer.to?.key } ?: peers.firstOrNull()) }
    var keep by remember(offer) { mutableStateOf(true) }
    var all by remember(offer) { mutableStateOf(false) }
    var preview by remember(offer) { mutableStateOf<TransferPreview?>(null) }
    var problem by remember(offer) { mutableStateOf<String?>(null) }
    var busy by remember(offer) { mutableStateOf(false) }
    var conflict by remember(offer) { mutableStateOf(false) } // asking whether what changed there is overwritten
    var large by remember(offer) { mutableStateOf(false) } // asking how much of a large chat goes
    val scope = rememberCoroutineScope()
    val source = offer.from?.name ?: "this phone"
    val target = if (offer.from != null) "this phone" else peer?.name.orEmpty()
    LaunchedEffect(offer, peer, keep, all) {
        preview = null
        problem = null
        val to = peer ?: return@LaunchedEffect
        try { preview = app.transfers.preview(offer, to, keep, all) }
        catch (cancelled: CancellationException) { throw cancelled }
        catch (failure: Exception) { problem = failure.message ?: "Could not compare both devices." }
    }
    fun start(recent: Boolean) {
        val to = peer ?: return
        val from = preview ?: return
        busy = true
        scope.launch {
            try { app.transfers.start(offer, to, keep, all, recent, from.id); onDone() }
            catch (cancelled: CancellationException) { throw cancelled }
            catch (failure: Exception) { problem = failure.message; large = false; conflict = false }
            finally { busy = false }
        }
    }
    fun next() = if (preview?.large.isNullOrEmpty()) start(recent = false) else large = true
    GlassBackdrop()
    ModalBottomSheet(
        onDismissRequest = { if (!busy) onDone() }, containerColor = Palette.surface, scrimColor = GlassScrim,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
    ) {
        Column(Modifier.verticalScroll(rememberScrollState()).padding(horizontal = 24.dp).padding(bottom = 24.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            preview?.takeIf { large }?.let { about ->
                Text("Large chat", style = Type.title)
                for (part in about.large.split("\n\n")) Text(part, style = Type.small)
                FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp, Alignment.End), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Pill("Cancel", enabled = !busy) { large = false }
                    Pill("Recent part only", enabled = !busy) { start(recent = true) }
                    Pill(if (busy) "Starting…" else "Transfer everything", primary = true, enabled = !busy) { start(recent = false) }
                }
                return@Column
            }
            preview?.takeIf { conflict }?.let { about ->
                Text("Overwrite what is there?", style = Type.title)
                for (part in about.conflict.split("\n\n")) Text(part, style = Type.small)
                FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp, Alignment.End), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Pill("Cancel", enabled = !busy) { conflict = false }
                    Pill(if (busy) "Starting…" else "Overwrite everything", primary = true, enabled = !busy) { next() }
                }
                return@Column
            }
            Text(if (offer.working) "Transfer running work" else "Transfer “${offer.title}”", style = Type.title)
            if (offer.working) Text("Every agent at work on this phone goes on there: you can then turn this phone off.", style = Type.body)
            else if (offer.whole) Text("The project with all its chats.", style = Type.body)
            if (peer == null) {
                Text("Pair a desktop or a server first: it then appears here.", style = Type.small.copy(color = Palette.danger))
            } else if (offer.from == null) {
                FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    for (one in peers) Pill(one.name, primary = one.key == peer?.key, enabled = !busy) { peer = one }
                }
            }
            if (peer != null) {
                val told = preview?.let { it.lines + listOfNotNull(it.problem.takeIf(String::isNotEmpty)) }
                for (line in told ?: listOfNotNull("Comparing both devices…".takeIf { problem == null })) Text(line, style = Type.small)
                problem?.let { Text(it, style = Type.small.copy(color = Palette.danger)) }
                if (!offer.working) {
                    val here = if (offer.from == null) "here" else "there"
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        Pill("Keep a copy $here", primary = keep, enabled = !busy) { keep = true }
                        Pill(if (offer.whole) "Free the space $here" else "Remove the chat from $here", primary = !keep, enabled = !busy) { keep = false }
                    }
                }
                Text(
                    when {
                        keep && offer.whole -> "Two separate projects: the one on $source stays exactly as it is, and the same one is on $target. Later, only what changed travels."
                        keep -> "Two separate chats: the one on $source stays exactly as it is, and the same one is on $target. Later, only what changed travels."
                        offer.whole -> "For good: once every file was read again on $target, the project and its chats are removed from $source. Ignored files and secrets go too."
                        else -> "The conversation is removed from $source once it is on $target. The project's files stay: they may serve other chats."
                    },
                    style = Type.small,
                )
                if (offer.whole && keep) Pill(if (all) "Ignored files and secrets go too" else "Add ignored files and secrets", primary = all, enabled = !busy) { all = !all }
            }
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                Pill("Cancel", enabled = !busy, onClick = onDone)
                Spacer(Modifier.width(10.dp))
                val verb = if (preview?.again == true && keep) "Synchronize" else "Transfer"
                Pill(if (busy) "Starting…" else verb, primary = true, enabled = !busy && preview?.problem?.isEmpty() == true) {
                    if (preview?.conflict.isNullOrEmpty()) next() else conflict = true
                }
            }
        }
    }
}

@Composable
private fun ProgressBar(part: Float) {
    Box(Modifier.fillMaxWidth().height(6.dp).clip(RoundedCornerShape(3.dp)).background(Palette.raised)) {
        Box(Modifier.fillMaxWidth(part).fillMaxHeight().background(Palette.amber))
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun ProgressSheet(store: TransferStore) {
    val now = store.now
    GlassBackdrop()
    ModalBottomSheet(
        onDismissRequest = store::close, containerColor = Palette.surface, scrimColor = GlassScrim,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
    ) {
        Column(Modifier.verticalScroll(rememberScrollState()).padding(horizontal = 24.dp).padding(bottom = 24.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Text(now.headline, style = Type.title)
            ProgressBar(if (now.busy) now.part else 1f)
            for (one in now.list) Text("${one.title}: ${one.text}", style = Type.small)
            val waiting = now.list.any { it.phase == "waiting" }
            val hint = when {
                waiting -> "Each agent ends its current step first, so nothing is cut in the middle. “Interrupt now” stops the step at once: the agent checks it again there."
                now.busy -> "This can go on while you do something else. Leave both devices on."
                now.stayed -> "What was not transferred goes on where it was, as before."
                store.allOfThem && now.working == 0 -> "No agent works on this phone any more: you can turn it off."
                store.allOfThem -> "Agents that still work on this phone: ${now.working}. They stop if you turn it off."
                else -> null
            }
            hint?.let { Text(it, style = Type.small) }
            FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp, Alignment.End), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                if (now.list.any { it.cancel }) Pill("Cancel transfer") { store.change("cancel") { it.cancel } }
                if (waiting) Pill("Interrupt now") { store.change("hurry") { !it.finished } }
                Pill(if (now.busy) "Hide" else "Close", primary = !now.busy, onClick = store::close)
            }
        }
    }
}

/** The transfers that go on, at the bottom of the drawer; a tap shows them. */
@Composable
internal fun TransferStrip(app: RemoteApp) {
    val now = app.transfers.now
    if (now.list.isEmpty()) return
    Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(8.dp)).clickable { app.transfers.shown = true }.padding(horizontal = 10.dp, vertical = 10.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Text(now.headline, style = Type.body, maxLines = 1, overflow = TextOverflow.Ellipsis)
        ProgressBar(if (now.busy) now.part else 1f)
    }
}

/** Over the composer while the open chat is on another device. */
@Composable
internal fun AwayTray(app: RemoteApp, chat: String, away: Away) {
    var asked by remember(chat) { mutableStateOf(false) }
    var problem by remember(chat) { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    val onPhone = app.server?.localPhone == true
    val there = if (onPhone) away.among(app.servers) else null
    Column(
        Modifier.widthIn(max = 728.dp).fillMaxWidth().background(Palette.popover, RoundedCornerShape(12.dp)).border(1.dp, Palette.borderSoft, RoundedCornerShape(12.dp)).padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(
            when {
                away.state == "leaving" -> "This chat is leaving for ${away.device}…"
                away.state == "arriving" -> "This chat is arriving from ${away.device}…"
                asked -> "It goes on here from where it left. What was done on ${away.device} since then stays there: to have it here, copy it back instead."
                else -> "This chat is now on ${away.device}."
            },
            style = Type.small,
        )
        problem?.let { Text(it, style = Type.small.copy(color = Palette.danger)) }
        if (away.gone) FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            val id = away.chat.ifEmpty { chat }
            if (there != null && !asked) {
                Pill("Open it there", primary = true) { app.openOn(there.key, chat = id) }
                if (away.folder.isNotEmpty()) Pill("Copy it back") {
                    app.transfers.offer = TransferOffer(app.chats.firstOrNull { it.id == chat }?.title ?: "chat", away.folder, id, from = there)
                }
            }
            if (asked) Pill("Cancel") { asked = false }
            Pill(if (onPhone) "Continue here" else "Continue on ${app.server?.name.orEmpty()}", primary = asked) {
                if (!asked) { asked = true; return@Pill }
                asked = false
                scope.launch {
                    try { app.continueChat(chat) }
                    catch (cancelled: CancellationException) { throw cancelled }
                    catch (failure: Exception) { problem = failure.message }
                }
            }
        }
    }
}

/** What the open chat says of its project's copy on another device. */
internal data class CopyNote(val key: String, val text: String, val target: String?, val chat: String)

/**
 * The note for [chat] of [project], open on [server]: [twin] is where its copy is, [phone] this phone's engine when it
 * runs. [CopyNote.target] is the device to open it on, null when it is not paired here.
 */
internal fun copyNote(server: Server, servers: List<Server>, phone: Server?, project: String, chat: String, twin: Away): CopyNote {
    val onThisPhone = phone != null && twin.peer.isNotEmpty() && phone.fingerprint.replace(":", "").lowercase() == twin.peer
    val there = if (onThisPhone) phone else twin.among(servers.filter { it.key != server.key })
    val here = if (server.localPhone) "this phone" else server.name
    val name = if (onThisPhone) "this phone" else there?.name ?: twin.device
    return CopyNote(
        "${server.key}|$project|${twin.peer.ifEmpty { twin.device }}", "This project is also on $name. You are in the copy of $here.",
        there?.let { if (onThisPhone) PHONE_TARGET else it.key }, twin.chat.ifEmpty { chat },
    )
}

/** Over the composer while the open chat has a copy on another device: it is only said, the chat works as any other. */
@Composable
internal fun CopyTray(app: RemoteApp, chat: String, twin: Away) {
    val server = app.server ?: return
    val phone by app.local.activeServer.collectAsState()
    val folder = app.chats.firstOrNull { it.id == chat }?.workspace.orEmpty()
    val note = copyNote(server, app.servers, phone, app.worktrees[folder] ?: folder, chat, twin)
    if (note.key in app.copiesMuted) return
    Column(
        Modifier.widthIn(max = 728.dp).fillMaxWidth().background(Palette.popover, RoundedCornerShape(12.dp)).border(1.dp, Palette.borderSoft, RoundedCornerShape(12.dp)).padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(note.text, style = Type.small)
        FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            note.target?.let { target -> Pill("Open it there", primary = true) { app.openOn(target, chat = note.chat) } }
            Pill("Don't remind me for this project") { app.muteCopy(note.key) }
        }
    }
    Spacer(Modifier.height(8.dp))
}
