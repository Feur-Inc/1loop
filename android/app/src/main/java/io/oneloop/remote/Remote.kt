// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import androidx.core.content.edit
import android.content.Context
import android.os.Build
import android.provider.Settings
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONObject

/**
 * scratch: a chat without a folder, in one 1loop made for it; it shows as "No folder", never its path.
 * parent: a subchat's parent chat, listed above it.
 * status and blocked come from the chat's last wrap_up: its recap's first sentence, and whether it waits on the user.
 */
data class ChatSummary(val id: String, val title: String, val workspace: String, val running: Boolean, val scratch: Boolean = false, val parent: String = "", val status: String = "", val blocked: Boolean = false)

/** The chats under the chat [id]: its subchats at every level, parents first (agent.SubchatSubtree). */
fun chatSubtree(chats: List<ChatSummary>, id: String): List<String> {
    val children = chats.filter { it.parent.isNotEmpty() && it.parent != it.id }.groupBy({ it.parent }, { it.id })
    val seen = mutableSetOf(id)
    val out = mutableListOf<String>()
    val queue = ArrayDeque(listOf(id))
    while (queue.isNotEmpty()) {
        for (child in children[queue.removeFirst()].orEmpty().sorted()) {
            if (seen.add(child)) {
                out += child
                queue += child
            }
        }
    }
    return out
}

/** What deleting a chat with [count] chats under it says about them (agent.SubtreeNote). */
fun subtreeNote(count: Int) = when (count) {
    0 -> ""
    1 -> " Its subchat will be deleted with it."
    else -> " Its $count subchats, at every level, will be deleted with it."
}

/** A subchat as its parent's meta lists it; state is working, waiting, done, failed or stopped. */
data class Subchat(val id: String, val title: String, val state: String, val branch: String, val used: Int) {
    val active get() = state == "working" || state == "waiting"
    companion object {
        fun from(o: JSONObject) = Subchat(o.optString("id"), o.optString("title"), o.optString("state"), o.optString("branch"), o.optInt("used"))
    }
}

/** The project choice that starts a chat in a folder 1loop makes for it (#258). */
const val NO_FOLDER = "\u0000no-folder"

/** A file picked for the next message: sending, then the engine's copy (ready) or a problem. */
data class Attachment(
    val key: String, val uri: android.net.Uri, val name: String, val size: Long, val image: Boolean,
    val folder: String, // the workspace it was sent to
    val draft: String, // the draft it joins (RemoteApp.draftKey): other chats never show or send it
    val ready: JSONObject? = null, val problem: String? = null,
) {
    val sending get() = ready == null && problem == null

    /** Whether a message to this workspace can carry it (the engine's resolved path counts too). */
    fun belongsTo(workspace: String) = workspace == folder || workspace == ready?.optString("workspace")
}

private const val MAX_ATTACHMENT = 64L shl 20

/** The versions of a message (its wordings) or of its reply (its retries); current is 1-based. */
data class MessageVersions(val anchor: String, val current: Int, val total: Int)

data class Item(
    val kind: String, val text: String, val images: Int,
    val tool: String, val verb: String, val target: String, val mono: Boolean,
    val meta: String, val tone: String, val state: String,
    val args: String, val diff: String, val millis: Long, val failed: String,
    val id: String = "", val versions: MessageVersions? = null,
    val files: List<String> = emptyList(), // a prompt's attached files not shown as images
    // Another chat's message or report: the chat that sent it, shown under its title rather than as the user's.
    val fromId: String = "", val fromTitle: String = "",
    // A question call's questions and answers, read by the server: shown instead of the JSON.
    val questions: List<AskedQuestion> = emptyList(),
    // A usage limit wait's note: when the wait ends, Unix ms, to count it down (liveNoteText).
    val until: Long = 0,
    // A wrap_up whose next-step card the user closed without a reply (#869): drawn no more.
    val dismissed: Boolean = false,
) {
    companion object {
        fun from(o: JSONObject) = Item(
            o.optString("kind"), o.optString("text"), o.optInt("images"),
            o.optString("tool"), o.optString("verb"), o.optString("target"), o.optBoolean("mono"),
            o.optString("meta"), o.optString("tone"), o.optString("state", "done"),
            o.optString("args"), o.optString("diff"), o.optLong("millis"), o.optString("failed"),
            o.optString("id"), o.optJSONObject("versions")?.let { MessageVersions(it.optString("anchor"), it.optInt("current"), it.optInt("total")) },
            o.optJSONArray("files")?.let { names -> List(names.length()) { names.optString(it) } } ?: emptyList(),
            o.optJSONObject("from")?.optString("id").orEmpty(), o.optJSONObject("from")?.optString("title").orEmpty(),
            AskedQuestion.list(o.optJSONArray("questions")),
            o.optLong("until"),
            o.optBoolean("dismissed"),
        )
    }
}

data class Task(val id: String, val text: String, val status: String, val started: Long, val completed: Long)

/**
 * The chat's /goal (#444, agent/goal.go): its objective and state, and what it
 * used. [seconds] is the time spent, the running turn apart: that one counts
 * from [running], Unix milliseconds, while the agent works on it.
 */
data class Goal(
    val id: String, val objective: String, val status: String, val label: String, val by: String, val reason: String, val idle: Boolean,
    val tokensUsed: Int, val tokenBudget: Int, val turns: Int, val maxTurns: Int, val timeBudget: Int, val seconds: Double, val running: Long,
) {
    fun spentMillis(now: Long): Long = (seconds * 1000).toLong() + if (running > 0) (now - running).coerceAtLeast(0) else 0

    companion object {
        fun from(o: JSONObject) = Goal(
            o.optString("id"), o.optString("objective"), o.optString("status"), o.optString("label"), o.optString("by"),
            o.optString("reason"), o.optBoolean("idle"), o.optInt("tokensUsed"), o.optInt("tokenBudget"), o.optInt("turns"),
            o.optInt("maxTurns"), o.optInt("timeBudget"), o.optDouble("seconds", 0.0), o.optLong("running"),
        )
    }
}

/** A tab of the chat's side panel on the computer. */
data class PanelTab(val key: String, val kind: String, val title: String, val url: String, val index: Int)

/** review: an edit whose files can be read and changed before approving it (GET /api/review, Review.kt). */
data class Approval(val chat: String, val id: String, val title: String, val preview: String, val review: Boolean = false)

data class QuestionOption(val label: String, val description: String)

/** multiSelect: several options may be picked (Claude Code); the answer lists them, joined by ", ". */
data class Question(val id: String, val header: String, val text: String, val options: List<QuestionOption>, val multiSelect: Boolean = false)

/** The model's questions (request_user_input); answered with POST /api/answer. */
data class Questions(val chat: String, val id: String, val questions: List<Question>) {
    companion object {
        /** Prefixes an answer written rather than picked, as the computer expects. */
        const val OTHER = "Other: "

        fun from(o: JSONObject) = Questions(o.optString("chat"), o.optString("id"), o.optJSONArray("questions").let { array ->
            (0 until (array?.length() ?: 0)).map { i ->
                array!!.getJSONObject(i).let { q ->
                    val options = q.optJSONArray("options")
                    Question(q.optString("id"), q.optString("header"), q.optString("question"), (0 until (options?.length() ?: 0)).map { j ->
                        options!!.getJSONObject(j).let { QuestionOption(it.optString("label"), it.optString("description")) }
                    }, q.optBoolean("multiSelect"))
                }
            }
        })
    }
}

/**
 * What the user has picked or written for a request's questions, kept while
 * its sheet is set aside. The answers are as the computer's own dialog sends
 * them: an option's label, the user's words after [Questions.OTHER], or on a
 * multi-select everything chosen, joined by ", ".
 */
class QuestionDraft {
    val picked = mutableStateMapOf<String, Set<String>>() // option labels, by question
    val others = mutableStateMapOf<String, String>() // the "Other" fields, by question
    var page by mutableStateOf(0) // the question shown

    /** An option: the answer on a single choice, one more (or one less) on a multi-select. */
    fun pick(question: Question, label: String) {
        val chosen = picked[question.id].orEmpty()
        if (question.multiSelect) {
            picked[question.id] = if (label in chosen) chosen - label else chosen + label
        } else {
            picked[question.id] = setOf(label)
            others.remove(question.id)
        }
    }

    /** The user's own words: on a single choice they take the place of the option picked. */
    fun write(question: Question, text: String) {
        others[question.id] = text
        if (text.isNotBlank() && !question.multiSelect) picked.remove(question.id)
    }

    fun answer(question: Question): String {
        val chosen = picked[question.id].orEmpty()
        val parts = question.options.map { it.label }.filter { it in chosen }
        val own = others[question.id].orEmpty().trim()
        return when {
            own.isEmpty() -> parts.joinToString(", ")
            parts.isEmpty() -> Questions.OTHER + own
            else -> (parts + own).joinToString(", ")
        }
    }

    fun answers(request: Questions) = request.questions.associate { it.id to answer(it) }.filterValues { it.isNotEmpty() }

    /** The first question without an answer, -1 when none. */
    fun firstMissing(request: Questions) = request.questions.indexOfFirst { answer(it).isEmpty() }

    /** The send button: what is still missing, until nothing is. */
    fun sendLabel(request: Questions): String {
        val missing = request.questions.count { answer(it).isEmpty() }
        val total = request.questions.size
        return when {
            missing == 0 && total == 1 -> "Send answer"
            missing == 0 -> "Send answers"
            total == 1 -> "Choose an answer"
            missing == 1 -> "Answer 1 more question"
            else -> "Answer $missing more questions"
        }
    }
}

/** An option's label without the "(Recommended)" the model adds, and whether it had it: a badge shows it instead. */
fun recommendedLabel(label: String): Pair<String, Boolean> {
    val mark = "(recommended)"
    val trimmed = label.trim()
    return if (trimmed.length > mark.length && trimmed.endsWith(mark, ignoreCase = true)) trimmed.dropLast(mark.length).trim() to true
    else label to false
}

data class Effort(val value: String, val label: String, val about: String)

/** A speed the ChatGPT plan offers for a model (Fast, Ultrafast…). */
data class ServiceTier(val id: String, val name: String, val description: String)

/**
 * account: the ID of its connection (empty from a computer older than this app).
 * tiers: the plan's speeds for it, none on most plans; defaultTier is used unless told.
 * family: its line (GPT, Claude Opus…); the computer sends models by family, newest first.
 */
data class ModelOption(
    val label: String, val name: String, val detail: String, val account: String, val efforts: List<Effort>,
    val tiers: List<ServiceTier> = emptyList(), val defaultTier: String = "", val family: String = "",
    val id: String = "",
    val compactAt: Int = 0, val compactDefault: Int = 0, val compactSupported: Boolean = false, val compactHelp: String = "",
    val defaultEffort: String = "",
)

/**
 * An account's models under their family's caption, in the computer's order.
 * One untitled group when they are all of one family, or the computer is
 * older than this app and sends none.
 */
fun modelFamilies(options: List<ModelOption>): List<Pair<String, List<ModelOption>>> {
    val groups = options.groupBy { it.family }
    return if (groups.size < 2) listOf("" to options) else groups.toList()
}

/** A connection of the model picker; problem says why its models are missing. */
data class Account(val id: String, val name: String, val provider: String, val kind: String, val problem: String, val defaultModels: Map<String, String> = emptyMap())

/** How much of a usage window is left, in percent; reset in Unix milliseconds (0: unknown). */
data class LimitWindow(val label: String, val left: Float, val reset: Long)

data class AccountLimits(val note: String, val windows: List<LimitWindow>)

data class Meta(
    val chat: String, val title: String, val running: Boolean, val label: String, val mark: String,
    val queue: List<String>, val steer: List<String>, val approval: Approval?, val question: Questions?,
    val model: String, val effort: String, val used: Int, val window: Int,
    val todo: List<Task>, val tier: String = "", val contextStatus: String = "",
    val background: List<BackgroundTask> = emptyList(),
    val provider: String = "", // the chat's account type
    val tool: String = "", // executing now, whatever the label says (an approval replaces it)
    val contextUsage: ContextUsage? = null, // the window by category, without the MCP tools' list
    val parent: String = "", val parentTitle: String = "", // a subchat's parent
    val subchats: List<Subchat> = emptyList(), // the chat's own, newest first
    val spent: String = "", // what the chat and its subchats spent (Usage.kt)
    val goal: Goal? = null, // its /goal
) {
    companion object {
        fun from(o: JSONObject) = Meta(
            o.optString("chat"), o.optString("title"), o.optBoolean("running"),
            o.optString("label"), o.optString("mark"), strings(o.optJSONArray("queue")), strings(o.optJSONArray("steer")),
            o.optJSONObject("approval")?.let { Approval(it.optString("chat"), it.optString("id"), it.optString("title"), it.optString("preview"), it.optBoolean("review")) },
            o.optJSONObject("question")?.let { Questions.from(it) },
            o.optString("model"), o.optString("effort"), o.optInt("used"), o.optInt("window"),
            o.optJSONArray("todo").let { array ->
                (0 until (array?.length() ?: 0)).map { i ->
                    array!!.getJSONObject(i).let { Task(it.optString("id"), it.optString("text"), it.optString("status"), it.optLong("started"), it.optLong("completed")) }
                }
            },
            o.optString("tier"), o.optString("contextStatus"),
            o.optJSONArray("tasks").let { array ->
                (0 until (array?.length() ?: 0)).map { i -> BackgroundTask.from(array!!.getJSONObject(i)) }
            },
            o.optString("provider"),
            o.optString("tool"),
            o.optJSONObject("contextUsage")?.let { ContextUsage.from(it) },
            o.optString("parent"), o.optString("parentTitle"),
            o.optJSONArray("subchats").let { array ->
                (0 until (array?.length() ?: 0)).map { i -> Subchat.from(array!!.getJSONObject(i)) }
            },
            spentText(o.optJSONObject("spent")),
            o.optJSONObject("goal")?.let { Goal.from(it) },
        )
    }
}

/** What the agent runs in the background, under its title; times in Unix milliseconds (0: none). */
data class BackgroundTask(val id: String, val title: String, val command: String, val running: Boolean, val stopped: Boolean, val exitCode: Int, val started: Long, val ended: Long, val described: Boolean = false, val silent: Boolean = false) {
    companion object {
        private fun millis(text: String): Long =
            runCatching { java.time.OffsetDateTime.parse(text).toInstant().toEpochMilli() }.getOrDefault(0L).coerceAtLeast(0L)

        fun from(o: JSONObject) = BackgroundTask(
            // An older server gives no title: the command's lines in one.
            o.optString("id"), o.optString("title").ifBlank { o.optString("command").trim().replace(Regex("\\s+"), " ") }.ifEmpty { "Background task" },
            o.optString("command"), o.optBoolean("running"), o.optBoolean("stopped"),
            o.optInt("exitCode"), millis(o.optString("started")), millis(o.optString("ended")),
            o.optBoolean("described"), o.optBoolean("silent"),
        )
    }
}

private val startedTask = Regex("^(?:Started background task ([^ \\n:]+):|Command running in background with ID: ([^ \\n.]+)\\.)")

/** The listed task a call of the chat started or followed, as agent.ListedTask finds it; null when none. */
fun listedTask(tasks: List<BackgroundTask>, item: Item): BackgroundTask? {
    if (item.tool != "shell" && item.tool != "background_task") return null
    val args = runCatching { JSONObject(item.args) }.getOrDefault(JSONObject())
    val id = if (item.tool == "background_task") args.optString("id")
    else startedTask.find(item.text)?.groupValues?.drop(1)?.firstOrNull { it.isNotEmpty() }.orEmpty()
    val command = args.optString("command")
    return tasks.lastOrNull { it.id == id || id.isEmpty() && it.silent && command.isNotEmpty() && it.command == command }
}

/** The tasks opened, as listed now; one that left the list while it ran has ended. */
fun followed(opened: List<BackgroundTask>, listed: List<BackgroundTask>) =
    opened.map { task -> listed.firstOrNull { it.id == task.id } ?: task.copy(running = false) }

private fun strings(array: JSONArray?) = (0 until (array?.length() ?: 0)).map { array!!.optString(it) }

sealed interface Screen {
    data object Launch : Screen
    data object Mode : Screen // where 1loop works: server, desktop or this phone
    data object Servers : Screen
    data object LocalSetup : Screen
    data class Pair(val server: Server, val pairing: String, val consoleCode: String = "", val phone: Boolean = false, val command: String = "") : Screen {
        /** What approves it on the server's machine: the server's own command (docker exec in a container), or the console's for an older server. */
        val serverCommand get() = command.ifEmpty { "pair $pairing $consoleCode" }
    }
    data object Chat : Screen
}

/**
 * Everything the app shows. Network calls run on IO; state changes happen on
 * the main thread, in the order the computer sent them.
 */
private const val PAGE = 80 // items a chat opens with, and each earlier page

class RemoteApp(private val context: Context, private val scope: CoroutineScope) {
    private val prefs = context.getSharedPreferences("1loop", Context.MODE_PRIVATE)
    private val notifier = Notifier(context)
    val drafts = PromptDrafts(context)
    val updates = Updates(context)

    init { AgentStatus.attach(this) } // Stop from the badge or the Live Update

    /** The release page, checked at most every six hours; a notification for a new version. */
    suspend fun checkUpdates() = updates.checkInBackground(notifier)

    /** The connected server runs an older version than the release page's (GET /api/update). */
    var serverUpdate by mutableStateOf<JSONObject?>(null)
        private set

    private suspend fun refreshServerUpdate(target: Server, generation: Long) {
        val status = runCatching { onConnection(target, generation) { it.get("/api/update") } }.getOrNull() ?: return // an older server
        if (generation != connectionGeneration) return
        serverUpdate = status.takeIf { it.optBoolean("available") }
        val latest = status.optString("latest")
        if (status.optBoolean("available") && prefs.getString("server-update:${target.key}", null) != latest) {
            prefs.edit { putString("server-update:${target.key}", latest) }
            notifier.show("server-update", "${target.name} can update to $latest", "Open 1loop → Settings → Updates to update the server.")
        }
    }

    /** Has the connected server update itself and restart; the app reconnects by itself. */
    suspend fun updateServer(): String {
        val target = server ?: throw ApiError("Connect first.")
        val reply = onConnection(target, connectionGeneration) { it.post("/api/update", JSONObject(), readTimeout = 30 * 60_000) }
        serverUpdate = null
        return reply.optString("version")
    }
    var draftRevision by mutableIntStateOf(0) // a draft changed outside the prompt (a failed send)
        private set
    private val running = mutableMapOf<String, Boolean>() // by chat, to tell when a run ends

    /** The app is on screen; notifications are only for when it is not. */
    var foreground = true

    var screen by mutableStateOf<Screen>(Screen.Launch)
    var target by mutableStateOf<ExecutionTarget?>(null) // the kind of target being linked
    var fileFocus by mutableStateOf<Citation?>(null) // a citation to show in the panel's Files tab
    var panelFocus by mutableStateOf<String?>(null) // a tab the panel opens on, once
    val local = AndroidLocalRuntime.get(context)
    var starting by mutableStateOf(false) // the local engine is starting
    private var localStartGeneration = -1L
    var messageVersions by mutableStateOf(false) // the computer can edit, retry and switch versions
    var attachmentsEnabled by mutableStateOf(false) // the computer takes files with a message
    val attachments = mutableStateListOf<Attachment>()
    private val uploads = mutableMapOf<String, Job>()
    var connectionsOpen by mutableStateOf(false) // this phone's connections (ConnectionsSheet)
    val servers = mutableStateListOf<Server>()
    val online = mutableStateListOf<String>() // keys of the servers that answered the last scan
    var scanning by mutableStateOf(false)
    var problem by mutableStateOf<String?>(null)

    var server by mutableStateOf<Server?>(null) // the target open now
    var connected by mutableStateOf(false)

    // -- linked targets (Targets.kt) ----------------------------------------
    // Before targets were linked, the phone was the one execution target once picked.
    var phoneLinked by mutableStateOf(prefs.getBoolean("phoneLinked", prefs.getString("target", null) == ExecutionTarget.LocalPhone.name))
        private set
    val listings = mutableStateMapOf<String, TargetListing>() // what the other targets last answered, by key
    val reaches = mutableStateMapOf<String, Reach>()
    private var remembered by mutableStateOf(parseRemembered(prefs.getString("targetProjects", null)))
    private var liveLoaded by mutableStateOf(false) // the open target's own listing was read
    var returnTo by mutableStateOf<String?>(null) // the target open before linking another: Back goes there
        private set
    private var pendingNew = false // a new chat was asked for: the target's current chat is not opened
    private val targetsRead = Mutex()

    val linked: List<LinkedTarget> get() = linkedTargets(phoneLinked, "This phone", servers)

    /** Every linked target as the drawer lists it. */
    fun drawerTargets(): List<TargetGroup> = targetGroups(
        linked, server?.key, if (liveLoaded) TargetListing(projects, chats.toList(), worktrees) else null,
        listings, reaches, remembered,
    )

    private fun remember(key: String, list: List<String>) {
        if (remembered[key] == list) return
        remembered = remembered + (key to list)
        prefs.edit { putString("targetProjects", rememberedText(remembered)) }
    }

    /** The open target's listing, kept for the drawer while another one opens. */
    private fun keepListing() {
        val open = server ?: return
        if (liveLoaded) listings[open.key] = TargetListing(projects, chats.toList(), worktrees)
        liveLoaded = false
    }

    /** Reads what every other linked target lists, for the drawer: an offline one keeps its remembered projects. */
    private suspend fun readTargets() = targetsRead.withLock {
        for (linkedTarget in linked) {
            val key = linkedTarget.key
            if (key == server?.key) continue
            val reached = if (linkedTarget.kind == TargetKind.Phone) local.activeServer.value else servers.firstOrNull { it.key == key && it.paired }
            if (reached == null) { // this phone's engine is stopped
                reaches[key] = Reach.Offline
                listings.remove(key)
                continue
            }
            try {
                val state = withContext(Dispatchers.IO) { Api(reached).get("/api/state") }
                if (key == server?.key) continue // opened meanwhile: its own listing counts
                val listing = TargetListing(strings(state.optJSONArray("projects")), parseChats(state.optJSONArray("chats")), stringMap(state.optJSONObject("worktrees")))
                listings[key] = listing
                reaches[key] = Reach.Online
                remember(key, listing.projects)
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (_: Exception) {
                if (key == server?.key) continue
                reaches[key] = Reach.Offline
                listings.remove(key)
            }
        }
    }

    /** Reads the other targets now, and again every 15 seconds while the chats are on screen. */
    private fun watchTargets() {
        scope.launch {
            while (true) {
                if (foreground && screen == Screen.Chat) runCatching { readTargets() }.onFailure { if (it is CancellationException) throw it }
                delay(15_000)
            }
        }
    }

    fun readTargetsNow() {
        scope.launch { runCatching { readTargets() }.onFailure { if (it is CancellationException) throw it } }
    }

    /**
     * Opens a target's project (a new chat in it), one of its chats, or a new
     * chat with no folder ([NO_FOLDER]): the target opens first when it is not
     * the open one.
     */
    fun openOn(key: String, project: String? = null, chat: String? = null) {
        if (key == server?.key) {
            when {
                chat != null -> open(chat)
                project != null -> selectProject(project)
                else -> open(null)
            }
            return
        }
        project?.let { prefs.edit { putString("project:$key", it) } }
        pendingChat = chat
        pendingNew = chat == null
        if (key == PHONE_TARGET) {
            local.activeServer.value?.let { return connect(it) }
            returnTo = server?.key
            keepListing()
            disconnect()
            openLocal()
            return
        }
        servers.firstOrNull { it.key == key && it.paired }?.let { connect(it) }
    }

    /** Where a new chat with no folder runs (noFolderTarget): opened there, with no folder. */
    fun newChatWithNoFolder() {
        val key = noFolderTarget(linked, server?.key) ?: return
        if (key == server?.key) selectProject(NO_FOLDER) else openOn(key, NO_FOLDER)
    }

    /** Unlinks a target that is not the open one: a computer is forgotten, this phone's projects leave the drawer. */
    fun unlink(key: String) {
        if (key == server?.key) return
        if (key == PHONE_TARGET) {
            phoneLinked = false
            prefs.edit { putBoolean("phoneLinked", false) }
        } else servers.firstOrNull { it.key == key }?.let { forget(it) }
        listings.remove(key)
        reaches.remove(key)
        remembered = remembered - key
        prefs.edit { putString("targetProjects", rememberedText(remembered)) }
    }
    val chats = mutableStateListOf<ChatSummary>()
    var projects by mutableStateOf(listOf<String>())
    // The target's worktrees, folder → project: their chats belong to the project (Worktrees.kt).
    var worktrees by mutableStateOf(mapOf<String, String>())
    /** The open target's sidebar order: its pinned projects and chats, and their ranks (#699). */
    var sidebar by mutableStateOf(SidebarOrder())
    // The headless server's SSH machines, and the projects that are folders of one (Machines.kt).
    var machines by mutableStateOf(listOf<SshMachine>())
    var projectMachines by mutableStateOf(mapOf<String, String>())
    val repositories = mutableStateMapOf<String, Repository>() // by project
    var repositoryOpen by mutableStateOf<String?>(null) // the project the Repository screen shows
    /** The target's chat naming model (agent.NamingModel: connectionId and model), null for none (#695). */
    var namingModel by mutableStateOf<JSONObject?>(null)
    /** A server's subchats at once: 0 automatic (defaultMaxSubchats); null when the target has no such setting (#696). */
    var maxSubchats by mutableStateOf<Int?>(null)
    var defaultMaxSubchats by mutableStateOf(0)
    /** Dynamic compaction on the target; null for one too old to say (#705). */
    var dynamicCompaction by mutableStateOf<Boolean?>(null)
    var worktreeSort by mutableStateOf(prefs.getString("worktreeSort", null) ?: "recent")
        private set

    fun chooseWorktreeSort(id: String) {
        worktreeSort = id
        prefs.edit { putString("worktreeSort", id) }
    }
    // The drawer's project groups that were folded, as "server key, group": kept for the next start, as the desktop keeps its own.
    private val foldedGroups = mutableStateListOf<String>().apply { addAll(prefs.getStringSet("folded", emptySet()).orEmpty()) }

    // A group's fold, by its target's key and its own (the key it had before targets: kept).
    fun folded(target: String?, group: String) = "$target\u0000$group" in foldedGroups

    fun fold(target: String?, group: String, on: Boolean) {
        val key = "$target\u0000$group"
        if (on) { if (key !in foldedGroups) foldedGroups.add(key) } else foldedGroups.remove(key)
        prefs.edit { putStringSet("folded", foldedGroups.toSet()) }
    }

    var workspace by mutableStateOf("")
    var selectedProject by mutableStateOf<String?>(null)
    var projectManagement by mutableStateOf(false)
    var projectActions by mutableStateOf(false)
    var projectsOpen by mutableStateOf(false)
    var searchOpen by mutableStateOf(false) // the search over chats and settings (Search.kt)
    var settingsOpen by mutableStateOf(false)
    var settingsReveal by mutableStateOf<String?>(null) // the setting a search opened Settings on (its key)
    var settingsSection by mutableStateOf<String?>(null) // the section open in Settings (its id): kept while Extensions or Linux covers it
    var extensionsOpen by mutableStateOf(false) // Settings → Extensions (Extensions.kt)
    var linuxOpen by mutableStateOf(false) // Settings → Linux (LinuxScreen.kt)
    var usageOpen by mutableStateOf(false) // Settings → Usage (Usage.kt)
    // Its work outlives the screen: a reset stops the agent, which leaves the chat screen.
    var linuxBusy by mutableStateOf<String?>(null)
    var linuxNotice by mutableStateOf<Pair<String, Boolean>?>(null) // text, failed
    var linuxRevision by mutableIntStateOf(0) // Debian changed: what it holds is read again

    fun linuxWork(label: String, action: suspend () -> String) {
        linuxBusy = label
        linuxNotice = null
        scope.launch {
            try { linuxNotice = action() to false }
            catch (e: CancellationException) { throw e }
            catch (e: Exception) { linuxNotice = (e.message ?: "$label failed.") to true }
            finally { linuxBusy = null; linuxRevision++ }
        }
    }
    var extensionsRevision by mutableIntStateOf(0) // something was installed, removed or switched
    var updateAsked by mutableStateOf(false) // the update dialog, over any screen
    var crashReport by mutableStateOf<CrashReport?>(null) // the last run's crash, offered once
    var updateOffered: Int? = null // one automatic dialog per release while this app instance runs
    var updateLater by mutableStateOf(false) // the update card was put away until the next start
    var userPreferences by mutableStateOf("")
    var preferencesEditable by mutableStateOf(false)
    /** Whether the agent may save memories to the preferences; null when the target cannot say. */
    var memoryEnabled by mutableStateOf<Boolean?>(null)
    var wrapUpEnabled by mutableStateOf<Boolean?>(null) // the next-step card; null: the computer has no such setting
    var defaultAutoResume by mutableStateOf<JSONObject?>(null)
    val models = mutableStateListOf<ModelOption>()
    val accounts = mutableStateListOf<Account>()
    val limits = mutableStateMapOf<String, AccountLimits>() // by account
    var modelsLoading by mutableStateOf(false)
    var defaultModel by mutableStateOf("") // the model a new chat starts with
    var defaultPresets by mutableStateOf(false)
    var defaultEffort by mutableStateOf("")
    var defaultTier by mutableStateOf("")
    var approvalMode by mutableStateOf("approval")
    var autoMode by mutableStateOf(false) // the computer offers Auto mode
    var current by mutableStateOf<String?>(null) // null: a new chat
    val items = mutableStateListOf<Item>()
    /** The index of items[0] in the chat: a long chat opens on its last page. */
    var firstItem by mutableStateOf(0)
    private var loadingEarlier = false
    /** Where the open chat's transcript is, and whether it follows the end. Kept here, not in the
     *  composition, so Settings, a rotation or a reconnect leave the reader where they were (#686). */
    var transcript by mutableStateOf(LazyListState())
        private set
    var followEnd by mutableStateOf(true)
    var meta by mutableStateOf<Meta?>(null)
    val approvals = mutableStateMapOf<String, Approval>() // by chat
    val questions = mutableStateMapOf<String, Questions>() // by chat
    // A question waits in a card above the composer, as on the desktop (#703);
    // its sheet opens from there, and closing it unanswered puts it back.
    val questionsOpen = mutableStateListOf<String>()
    private val questionDrafts = mutableMapOf<String, QuestionDraft>() // by request

    fun questionDraft(request: Questions) = questionDrafts.getOrPut(request.id) { QuestionDraft() }

    private fun forgetQuestion(request: Questions?) {
        if (request == null) return
        questionsOpen.remove(request.id)
        questionDrafts.remove(request.id)
    }
    var busy by mutableStateOf(false)
    var sharing by mutableStateOf<SharingState?>(null) // local mode: this phone shared on the network
    var serverPairings by mutableStateOf<List<PendingPairing>>(emptyList()) // devices asking to use a headless server

    private var events: Job? = null
    @Volatile private var connectionGeneration = 0L // Address equality cannot distinguish reconnects.

    private suspend fun <T> onConnection(target: Server, generation: Long, call: (Api) -> T): T {
        if (generation != connectionGeneration) throw CancellationException("Connection changed")
        val result = withContext(Dispatchers.IO) { call(Api(target)) }
        if (generation != connectionGeneration) throw CancellationException("Connection changed")
        return result
    }

    private fun actionFailed(generation: Long, failure: Throwable) {
        if (failure is CancellationException) throw failure
        if (generation == connectionGeneration) problem = failure.message
    }

    init {
        servers.addAll(saved())
        watchTargets()
        // The local engine stopped (from its notification, or on its own): back to its setup.
        scope.launch {
            local.activeServer.collect { active ->
                if (active == null && server?.localPhone == true && screen == Screen.Chat) {
                    if (local.stoppedWhenIdle) prefs.edit { putString("resumeChat", current) } // opened again with the engine
                    disconnect()
                    screen = Screen.LocalSetup
                    if (foreground) resumeLocal() // shown again before this stop reached the app
                }
            }
        }
    }

    // -- known computers --------------------------------------------------

    // Desktops paired over plain HTTP before HTTPS are dropped: they pair again.
    private fun saved(): List<Server> = runCatching {
        val array = JSONArray(prefs.getString("servers", "[]"))
        (0 until array.length()).map { i ->
            array.getJSONObject(i).let { Server(it.getString("name"), it.getString("host"), it.getInt("port"), it.optString("token"), it.optString("scheme", "http"), it.optString("fingerprint"), desktop = it.optBoolean("desktop")) }
        }.filter { it.scheme == "https" }
    }.getOrDefault(emptyList())

    private fun store() {
        val array = JSONArray()
        servers.filter { it.paired }.forEach {
            array.put(JSONObject().put("name", it.name).put("host", it.host).put("port", it.port).put("token", it.token).put("scheme", it.scheme).put("fingerprint", it.fingerprint).put("desktop", it.desktop))
        }
        prefs.edit { putString("servers", array.toString()) }
    }

    private fun upsert(server: Server) {
        val serverIndex = servers.indexOfFirst { it.key == server.key }
        if (serverIndex >= 0) servers[serverIndex] = server.copy(token = server.token.ifEmpty { if (server.fingerprint == servers[serverIndex].fingerprint) servers[serverIndex].token else "" }) else servers.add(server)
        store()
    }

    fun forget(server: Server) {
        servers.removeAll { it.key == server.key }
        store()
        listings.remove(server.key)
        reaches.remove(server.key)
    }

    /** After the launch animation: back to the last target open, else the device in use; first-time setup when nothing is linked. */
    fun started() {
        val phoneReady = local.activeServer.value != null || local.stoppedWhenIdle || local.status.value.ready
        when (val start = startTarget(linked, prefs.getString("last", null), phoneReady)) {
            null -> screen = Screen.Mode
            PHONE_TARGET -> local.activeServer.value?.let { connect(it) } ?: openLocal()
            else -> servers.firstOrNull { it.key == start }?.let { connect(it) } ?: run { screen = Screen.Mode }
        }
    }

    // -- where 1loop works -----------------------------------------------------

    /** Links another target: this phone, a desktop or a server. The ones already linked stay listed. */
    fun chooseTarget(chosen: ExecutionTarget) {
        connectionGeneration++
        target = chosen
        problem = null
        when (chosen) {
            ExecutionTarget.LocalPhone -> openLocal()
            ExecutionTarget.RemoteDesktop -> { screen = Screen.Servers; scan() }
            ExecutionTarget.RemoteServer -> screen = Screen.Servers
        }
    }

    /** Back to the choice of a target to link; a local engine keeps running until stopped from its notification. */
    fun switchTarget() {
        keepListing()
        disconnect()
        problem = null
        screen = Screen.Mode
    }

    /** Link a target, from the drawer or Settings: Back on the choice comes back to the one open now. */
    fun linkTarget() {
        returnTo = server?.key
        switchTarget()
    }

    /** Back from the choice of a target to link: the target open before, when still linked. */
    fun backFromLinking(): (() -> Unit)? {
        val back = returnTo?.takeIf { key -> linked.any { it.key == key } } ?: return null
        return { returnTo = null; openOn(back) }
    }

    /** Shown again after the engine stopped while idle: it starts again, on the same chat. */
    fun resumeLocal() {
        if (local.stoppedWhenIdle && server == null && screen == Screen.LocalSetup) openLocal()
    }

    /** The running engine, or a start when nothing is missing, or the setup. */
    private fun openLocal() {
        local.activeServer.value?.let { return connect(it) }
        screen = Screen.LocalSetup
        val status = local.status.value
        if (status.ready) startLocal()
    }

    fun startLocal() {
        val generation = connectionGeneration
        if (starting && localStartGeneration == generation) return
        localStartGeneration = generation
        starting = true
        problem = null
        scope.launch {
            try {
                val active = local.start()
                if (generation == connectionGeneration) {
                    connect(active)
                    prefs.getString("resumeChat", null)?.let { open(it) }
                    prefs.edit { remove("resumeChat") }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                actionFailed(generation, e)
            } finally {
                if (localStartGeneration == generation) starting = false
            }
        }
    }

    /** Ends a pending Claude sign-in; called when its editor is closed on purpose. */
    fun cancelClaudeLogin() {
        val target = server?.takeIf { it.localPhone } ?: return
        scope.launch { runCatching { withContext(Dispatchers.IO) { Api(target).post("/api/local/claude/login", JSONObject().put("cancel", true)) } } }
    }

    fun prepareLocal(step: String) {
        problem = null
        // A failure shows on its step (LocalStatus); nothing else to report here.
        scope.launch { try { local.prepare(step) } catch (e: CancellationException) { throw e } catch (_: Exception) {} }
    }

    // In Approval mode every phone action would wait for the user: ADB is turned off.
    private fun revokeAdbInApprovalMode() {
        if (approvalMode == "approval" && server?.localPhone == true && local.adb.value.allowed) setAdbAllowed(false)
    }

    // Local ADB: LocalAdbState carries the problem of a failed action.
    fun setAdbAllowed(allowed: Boolean) {
        scope.launch { try { local.setAdbAllowed(allowed) } catch (e: CancellationException) { throw e } catch (_: Exception) {} }
    }

    fun scan() {
        if (scanning) return
        scanning = true
        scope.launch {
            val found = runCatching { discover(context) }.getOrDefault(emptyList())
            online.clear()
            for (s in found) {
                // A known computer keeps its token when its address changed, by its certificate only.
                val known = carriedToken(servers, s)
                if (known != null && known.key != s.key) servers.removeAll { it.key == known.key }
                upsert(s.copy(token = known?.token.orEmpty()))
                online.add(s.key)
            }
            scanning = false
        }
    }

    fun addManually(address: String, fingerprint: String = "") {
        val generation = connectionGeneration
        scope.launch {
            if (generation != connectionGeneration) return@launch
            problem = null
            try {
                val text = address.trim().trimEnd('/').let { if (it.contains("://")) it else "https://$it" }
                val url = java.net.URL(text)
                require(url.protocol == "https" && url.userInfo == null && url.path.isEmpty() && url.query == null && url.ref == null) { "Enter an https:// address without a path." }
                var pin = fingerprint.trim().replace(":", "").lowercase()
                require(pin.isEmpty() || pin.matches(Regex("[0-9a-f]{64}"))) { "Enter the complete SHA-256 fingerprint from the server console." }
                val port = if (url.port > 0) url.port else if (address.trim().contains("://")) url.defaultPort else DEFAULT_PORT
                // A desktop has its own certificate: the user checks its start on both screens while pairing.
                val desktop = target == ExecutionTarget.RemoteDesktop
                if (desktop && pin.isEmpty()) pin = withContext(Dispatchers.IO) { presentedFingerprint(url.host, port) }
                val probe = Server(url.host, url.host, port, scheme = url.protocol, fingerprint = pin, desktop = desktop)
                val info = onConnection(probe, generation) { it.get("/api/info") }
                val target = probe.copy(name = info.optString("name", url.host))
                upsert(target)
                online.add(target.key)
                choose(servers.first { it.key == target.key })
            } catch (e: Exception) { actionFailed(generation, e) }
        }
    }

    // -- pairing -------------------------------------------------------------

    fun choose(server: Server) {
        problem = null
        if (server.paired) connect(server) else pair(server)
    }

    private fun deviceName(): String =
        Settings.Global.getString(context.contentResolver, "device_name") ?: "${Build.MANUFACTURER} ${Build.MODEL}"

    fun pair(server: Server) {
        val generation = connectionGeneration
        scope.launch {
            if (generation != connectionGeneration) return@launch
            busy = true
            try {
                val reply = onConnection(server, generation) { it.post("/api/pair", JSONObject().put("device", deviceName())) }
                screen = Screen.Pair(server, reply.getString("pairing"), reply.optString("code").takeIf { reply.optBoolean("console") }.orEmpty(), reply.optBoolean("phone"), reply.optString("command"))
            } catch (e: Exception) {
                actionFailed(generation, e)
            } finally {
                if (generation == connectionGeneration) busy = false
            }
        }
    }

    fun confirm(pair: Screen.Pair, code: String) {
        val generation = connectionGeneration
        scope.launch {
            if (generation != connectionGeneration) return@launch
            busy = true
            problem = null
            try {
                val reply = onConnection(pair.server, generation) {
                    it.post("/api/pair/confirm", JSONObject().put("pairing", pair.pairing).put("code", code).put("device", deviceName()))
                }
                val server = pair.server.copy(token = reply.getString("token"))
                upsert(server)
                connect(server)
            } catch (e: Exception) {
                actionFailed(generation, e)
            } finally {
                if (generation == connectionGeneration) busy = false
            }
        }
    }

    /** Asks whether the pairing was approved: true once connected, false while it still waits (409). */
    suspend fun awaitApproval(pair: Screen.Pair): Boolean {
        val generation = connectionGeneration
        val reply = try {
            onConnection(pair.server, generation) {
                it.post("/api/pair/confirm", JSONObject().put("pairing", pair.pairing).put("code", pair.consoleCode).put("device", deviceName()))
            }
        } catch (waiting: ApiError) {
            if (waiting.status == 409) return false
            throw waiting
        }
        val server = pair.server.copy(token = reply.getString("token"))
        upsert(server)
        connect(server)
        return true
    }

    /** A desktop's pairing QR code: its addresses are tried in turn, its certificate pinned. */
    fun pairFromLink(text: String) {
        val generation = connectionGeneration
        val link = parsePairingLink(text) ?: run { problem = "This is not a 1loop pairing code."; return }
        scope.launch {
            if (generation != connectionGeneration) return@launch
            busy = true
            problem = null
            try {
                var reached: Server? = null
                for (host in link.hosts) {
                    val probe = Server(link.name, host, link.port, fingerprint = link.fingerprint, desktop = true)
                    if (runCatching { onConnection(probe, generation) { it.get("/api/info") } }.isSuccess) { reached = probe; break }
                }
                val found = reached ?: throw ApiError("Cannot reach ${link.name}. Check that the phone is on the same network.")
                val reply = onConnection(found, generation) {
                    it.post("/api/pair/confirm", JSONObject().put("pairing", link.pairing).put("code", link.secret).put("device", deviceName()))
                }
                val paired = found.copy(token = reply.getString("token"))
                servers.removeAll { it.desktop && it.fingerprint == paired.fingerprint }
                upsert(paired)
                connect(paired)
            } catch (e: Exception) {
                actionFailed(generation, e)
            } finally {
                if (generation == connectionGeneration) busy = false
            }
        }
    }

    // -- connection ----------------------------------------------------------

    fun connect(target: Server) {
        clearAttachments() // picked for the previous target
        connectionsOpen = false
        settingsOpen = false
        settingsSection = null
        settingsReveal = null
        searchOpen = false
        extensionsOpen = false
        linuxOpen = false
        usageOpen = false
        sharing = null
        projectsOpen = false
        events?.cancel()
        keepListing()
        if (target.localPhone && !phoneLinked) {
            phoneLinked = true // its engine ran: this phone is a linked target
            prefs.edit { putBoolean("phoneLinked", true) }
        }
        returnTo = null
        val generation = ++connectionGeneration
        server = target
        connected = false
        busy = false
        approvalMode = "approval"
        autoMode = false
        loadingEarlier = false
        scrolls.clear()
        projects = emptyList()
        machines = emptyList()
        projectMachines = emptyMap()
        workspace = ""
        models.clear()
        accounts.clear()
        limitsLoading = false
        limits.clear()
        runCatching { JSONArray(prefs.getString("limits:${target.key}", "[]")) }.getOrNull()?.let { restoreLimits(it) }
        selectedProject = prefs.getString("project:${target.key}", null)
        projectManagement = false
        projectActions = false
        preferencesEditable = false
        memoryEnabled = null
        wrapUpEnabled = null
        namingModel = null
        maxSubchats = null
        dynamicCompaction = null
        userPreferences = ""
        running.clear()
        AgentStatus.clear(context)
        defaultModel = ""
        defaultEffort = ""
        defaultTier = ""
        messageVersions = false
        attachmentsEnabled = false
        chats.clear()
        items.clear()
        meta = null
        current = null
        approvals.clear()
        questions.clear()
        questionsOpen.clear()
        questionDrafts.clear()
        loopy.reset()
        loopyStaged.clear()
        prefs.edit { putString("last", target.key) }
        screen = Screen.Chat
        readTargetsNow() // the target open before is read as the others now
        events = scope.launch {
            val eventScope = this
            var wait = 500L
            while (true) {
                try {
                    Api(target).events(
                        onOpen = {
                            wait = 500L
                            eventScope.launch(Dispatchers.Main) {
                                if (generation == connectionGeneration) { connected = true; refresh(target, generation) }
                            }
                        },
                        onEvent = { name, data -> eventScope.launch(Dispatchers.Main) {
                            if (generation == connectionGeneration) handle(name, data)
                        } },
                    )
                } catch (e: CancellationException) {
                    throw e
                } catch (e: ApiError) {
                    if (generation != connectionGeneration) return@launch
                    if (e.status == 401 && target.localPhone) { // the local engine restarted with a new token
                        withContext(Dispatchers.Main) {
                            disconnect()
                            openLocal()
                        }
                        return@launch
                    }
                    if (e.status == 401) { // the computer removed this phone
                        withContext(Dispatchers.Main) {
                            forget(target)
                            upsert(target.copy(token = ""))
                            problem = "${target.name} no longer knows this phone. Pair it again."
                            leave()
                        }
                        return@launch
                    }
                } catch (_: Exception) {
                }
                if (generation != connectionGeneration) return@launch
                connected = false
                delay(wait)
                wait = (wait * 2).coerceAtMost(8000)
            }
        }
    }

    fun leave() {
        disconnect()
        screen = Screen.Servers
        scan()
    }

    private fun disconnect() {
        handoffAsk?.cancel?.invoke()
        keepListing()
        connectionGeneration++
        server = null
        sharing = null
        busy = false
        scrolls.clear()
        clearAttachments()
        connectionsOpen = false // this target's sheet; also when the local engine stops
        events?.cancel()
        events = null
        connected = false
        prefs.edit { remove("last") }
        AgentStatus.clear(context) // its runs no longer report here
    }

    /** A chat to open from the badge or the Live Update: now, or once connected (refresh). */
    private var pendingChat: String? = null

    fun openFromStatus(chat: String) {
        if (server != null && connected) open(chat) else pendingChat = chat
    }

    private suspend fun refresh(target: Server, generation: Long) {
        try {
            val state = onConnection(target, generation) { it.get("/api/state") }
            chats.clear()
            chats.addAll(parseChats(state.optJSONArray("chats")))
            sidebar = SidebarOrder.from(state.optJSONObject("sidebar"))
            projects = strings(state.optJSONArray("projects"))
            worktrees = stringMap(state.optJSONObject("worktrees"))
            machines = parseMachines(state.optJSONArray("machines"))
            projectMachines = stringMap(state.optJSONObject("projectMachines"))
            workspace = state.optString("workspace")
            projectManagement = state.optBoolean("projectManagement")
            projectActions = state.optBoolean("projectActions")
            if (selectedProject !in projects && selectedProject !in worktrees && selectedProject != NO_FOLDER) selectedProject = workspace
            state.optJSONObject("settings")?.let { applySettings(it) }
            // Open or Talk to the agent started this activity: its chat, now that it is known.
            pendingChat?.let { chat -> if (chats.any { it.id == chat }) current = chat }
            pendingChat = null
            // Opened for a new chat (a project's, or one with no folder): none of its chats is opened.
            if (current == null && !pendingNew) current = state.optString("current").ifEmpty { null } ?: chats.firstOrNull { it.workspace == selectedProject }?.id
            pendingNew = false
            liveLoaded = true
            reaches[target.key] = Reach.Online
            listings.remove(target.key)
            remember(target.key, projects)
            chats.firstOrNull { it.id == current }?.let { selectedProject = if (it.scratch) NO_FOLDER else it.workspace }
            current?.let { load(it, target, generation) }
            if (target.localPhone) refreshSharing() else scope.launch { refreshServerUpdate(target, generation) }
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (_: Exception) { }
    }

    private fun parseChats(array: JSONArray?) = (0 until (array?.length() ?: 0)).map { i ->
        array!!.getJSONObject(i).let { ChatSummary(it.getString("id"), it.optString("title"), it.optString("workspace"), it.optBoolean("running"), it.optBoolean("scratch"), it.optString("parent"), it.optString("status"), it.optBoolean("blocked")) }
    }

    private suspend fun load(id: String, target: Server, generation: Long) {
        val chat = try { onConnection(target, generation) { it.get("/api/chats/$id?limit=$PAGE") } }
        catch (cancelled: CancellationException) { throw cancelled }
        catch (_: Exception) { return }
        if (current != id) return
        val array = chat.optJSONArray("items")
        items.clear()
        items.addAll((0 until (array?.length() ?: 0)).map { Item.from(array!!.getJSONObject(it)) })
        firstItem = chat.optInt("first", 0)
        chat.optJSONObject("meta")?.let { applyMeta(Meta.from(it)) }
    }

    /** A chat's last compactions, to compare one (#697). */
    suspend fun compactions(chat: String): List<CompactionRecord> {
        val target = server ?: error("Connect first.")
        val reply = onConnection(target, connectionGeneration) { it.get("/api/chats/$chat/compactions") }
        val array = reply.optJSONArray("records") ?: return emptyList()
        return (0 until array.length()).map { CompactionRecord.from(array.getJSONObject(it)) }
    }

    /** Loads the page before the first item shown; returns how many came. */
    suspend fun loadEarlier(): Int {
        val target = server ?: return 0
        val generation = connectionGeneration
        val id = current ?: return 0
        if (firstItem <= 0 || loadingEarlier) return 0
        loadingEarlier = true
        try {
            val chat = onConnection(target, generation) { it.get("/api/chats/$id?limit=$PAGE&before=$firstItem") }
            if (current != id) return 0
            val array = chat.optJSONArray("items") ?: return 0
            val earlier = (0 until array.length()).map { Item.from(array.getJSONObject(it)) }
            items.addAll(0, earlier)
            firstItem = chat.optInt("first", 0)
            return earlier.size
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (_: Exception) {
            return 0
        } finally {
            if (generation == connectionGeneration) loadingEarlier = false
        }
    }

    /**
     * Pins or unpins a project or chat of the open target, or moves it to index
     * to among siblings, the keys of its list in the drawer's order (#699).
     */
    fun changeSidebar(action: String, key: String, siblings: List<String> = emptyList(), to: Int = 0) {
        val generation = connectionGeneration
        val target = server ?: return
        scope.launch {
            try {
                val body = JSONObject().put("action", action).put("key", key).put("siblings", JSONArray(siblings)).put("to", to)
                val reply = onConnection(target, generation) { it.post("/api/sidebar", body) }
                if (generation == connectionGeneration) sidebar = SidebarOrder.from(reply.optJSONObject("sidebar"))
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                actionFailed(generation, e)
            }
        }
    }

    /** Gives a chat a new title; the server keeps it on one line, 80 characters at most. */
    suspend fun renameChat(id: String, title: String) {
        val generation = connectionGeneration
        val target = server ?: error("Connect first.")
        val reply = onConnection(target, generation) { it.post("/api/chats/$id/rename", JSONObject().put("title", title)) }
        if (generation != connectionGeneration) return
        val kept = reply.optString("title").ifEmpty { title }
        val index = chats.indexOfFirst { it.id == id }
        if (index >= 0) chats[index] = chats[index].copy(title = kept)
    }

    /** An issue's or pull request's whole page, read by the target from GitHub (#698); ref: #12, owner/name#12 or its address. */
    suspend fun githubItem(project: String, ref: String): JSONObject {
        val target = server ?: error("Connect first.")
        fun encode(value: String) = java.net.URLEncoder.encode(value, "UTF-8")
        return onConnection(target, connectionGeneration) { it.get("/api/git/github/item?project=${encode(project)}&ref=${encode(ref)}&detail=1") }
    }

    fun deleteChat(id: String) {
        val generation = connectionGeneration
        val target = server ?: return
        problem = null
        scope.launch {
            try {
                val subtree = chatSubtree(chats, id)
                val reply = onConnection(target, generation) { it.post("/api/chats/$id/delete", JSONObject()) }
                if (generation != connectionGeneration) return@launch
                // The chat and its subchats at every level: the server says which went.
                val gone = reply.optJSONArray("deleted")?.let { list -> (0 until list.length()).map { list.optString(it) } }
                    ?.takeIf { it.isNotEmpty() } ?: (listOf(id) + subtree)
                chats.removeAll { it.id in gone }
                for (each in gone) {
                    approvals.remove(each)
                    forgetQuestion(questions.remove(each))
                }
                if (current in gone) open(null)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                actionFailed(generation, e)
            }
        }
    }

    fun open(id: String?) {
        if (id != current) {
            transcript = LazyListState()
            followEnd = true
        }
        current = id
        chats.firstOrNull { it.id == id }?.let { if (it.scratch) NO_FOLDER else it.workspace }?.let {
            selectedProject = it
            server?.let { target -> prefs.edit { putString("project:${target.key}", it) } }
        }
        items.clear()
        firstItem = 0
        meta = null
        val target = server ?: return
        val generation = connectionGeneration
        if (id != null) scope.launch { load(id, target, generation) }
    }

    /** The target's chats found by their title or messages (#700): ids and, for a match in the messages, the words around it. */
    suspend fun searchChats(query: String): List<Pair<String, String>> {
        val target = server ?: error("Connect first.")
        val reply = onConnection(target, connectionGeneration) { it.get("/api/search?q=" + java.net.URLEncoder.encode(query, "UTF-8")) }
        val array = reply.optJSONArray("chats") ?: return emptyList()
        return (0 until array.length()).map { array.getJSONObject(it).let { hit -> hit.optString("id") to hit.optString("snippet") } }
    }

    private fun applySettings(settings: JSONObject) {
        defaultAutoResume = settings.optJSONObject("autoResume")
        userPreferences = settings.optString("userPreferences")
        preferencesEditable = settings.optBoolean("preferencesEditable")
        memoryEnabled = if (settings.has("memory")) settings.optBoolean("memory") else null
        wrapUpEnabled = if (settings.has("wrapUp")) settings.optBoolean("wrapUp") else null
        namingModel = settings.optJSONObject("namingModel")
        maxSubchats = if (settings.has("maxSubchats")) settings.optInt("maxSubchats") else null
        defaultMaxSubchats = settings.optInt("defaultMaxSubchats")
        dynamicCompaction = if (settings.has("dynamicCompaction")) settings.optBoolean("dynamicCompaction") else null
        messageVersions = settings.optBoolean("messageVersions")
        attachmentsEnabled = settings.optBoolean("attachments")
        val array = settings.optJSONArray("models")
        models.clear()
        for (modelIndex in 0 until (array?.length() ?: 0)) {
            val model = array!!.getJSONObject(modelIndex)
            val efforts = model.optJSONArray("efforts")
            val tiers = model.optJSONArray("serviceTiers")
            models.add(ModelOption(
                model.optString("label"), model.optString("name"), model.optString("detail"), model.optString("account"),
                (0 until (efforts?.length() ?: 0)).map {
                    efforts!!.getJSONObject(it).let { effort -> Effort(effort.optString("value"), effort.optString("label"), effort.optString("about")) }
                },
                (0 until (tiers?.length() ?: 0)).map {
                    tiers!!.getJSONObject(it).let { tier -> ServiceTier(tier.optString("id"), tier.optString("name"), tier.optString("description")) }
                },
                model.optString("defaultServiceTier"), model.optString("family"), model.optString("id"),
                model.optInt("compactAt"), model.optInt("compactDefault"), model.optBoolean("compactSupported"), model.optString("compactHelp"), model.optString("defaultEffort"),
            ))
        }
        val accountArray = settings.optJSONArray("accounts")
        accounts.clear()
        accounts.addAll((0 until (accountArray?.length() ?: 0)).map { i ->
            accountArray!!.getJSONObject(i).let {
                val defaults = it.optJSONObject("defaultModels")
                Account(it.optString("id"), it.optString("name"), it.optString("provider"), it.optString("kind"), it.optString("problem"),
                    defaults?.keys()?.asSequence()?.associateWith { level -> defaults.optString(level) } ?: emptyMap())
            }
        })
        defaultPresets = settings.optBoolean("defaultPresets")
        defaultModel = settings.optString("model")
        defaultEffort = settings.optString("effort")
        defaultTier = settings.optString("tier")
        approvalMode = settings.optString("approvalMode", "approval")
        revokeAdbInApprovalMode()
        autoMode = settings.optBoolean("autoMode")
        modelsLoading = settings.optBoolean("loading")
    }

    /** The model of the chat on screen (or of a new chat), with its effort. */
    val chatModel: ModelOption? get() = models.firstOrNull { it.label == (meta?.model?.takeIf { current != null } ?: defaultModel) }
    val chatEffort: String get() = meta?.effort?.takeIf { current != null } ?: defaultEffort
    val chatTier: String get() = meta?.tier?.takeIf { current != null } ?: defaultTier

    private fun applyMeta(m: Meta) {
        val wasRunning = running.put(m.chat, m.running)
        AgentStatus.update(context, m)
        // On this phone, LocalRuntimeService notifies: it runs even without the app.
        val notify = !foreground && server?.localPhone != true
        if (notify && wasRunning == true && !m.running) notifier.showChat(m.chat, m.title, "Done.")
        if (!foreground && wasRunning == true && !m.running) loadNextStep(m.chat)
        if (notify) {
            if (m.approval != null && approvals[m.chat]?.id != m.approval.id) notifier.showChat(m.chat, m.title, "Waiting for your approval: " + m.approval.title)
            if (m.question != null && questions[m.chat]?.id != m.question.id) notifier.showChat(m.chat, m.title, m.question.questions.firstOrNull()?.text ?: "1loop has a question")
        }
        if (m.approval != null) approvals[m.chat] = m.approval else approvals.remove(m.chat)
        val previous = if (m.question != null) questions.put(m.chat, m.question) else questions.remove(m.chat)
        if (previous?.id != m.question?.id) forgetQuestion(previous)
        if (m.chat == current) meta = m
    }

    private fun handle(name: String, data: JSONObject) {
        val target = server ?: return
        val generation = connectionGeneration
        when (name) {
            "projects" -> applyProjects(data)
            "chats" -> {
                val list = parseChats(data.optJSONArray("chats"))
                chats.clear()
                chats.addAll(list)
                data.optJSONObject("sidebar")?.let { sidebar = SidebarOrder.from(it) }
                if (current != null && chats.none { it.id == current }) open(null)
            }
            "item" -> {
                if (data.optString("chat") != current) return
                val index = data.optInt("index") - firstItem
                val item = Item.from(data.getJSONObject("item"))
                when {
                    index < 0 -> {} // an item above the loaded page
                    index < items.size -> items[index] = item
                    index == items.size -> items.add(item)
                    else -> current?.let { scope.launch { load(it, target, generation) } } // missed some: reload
                }
            }
            "meta" -> applyMeta(Meta.from(data))
            "replace" -> if (data.optString("chat") == current) {
                current?.let { scope.launch { load(it, target, generation) } }
            }
            "settings" -> applySettings(data)
            "extensions" -> extensionsRevision++
            "loopy" -> loopy.apply(data)
            "loopy_notice" -> if (!foreground && !target.localPhone) notifyLoopy(context, target, data.optString("title"), data.optString("text"), data.optJSONObject("message"), data.optString("level"), data.optString("picture"))
            "sharing" -> if (target.localPhone) scope.launch {
                try {
                    refreshSharing(true)
                } catch (failure: Exception) {
                    actionFailed(generation, failure)
                }
            }
            "pairing" -> if (!target.localPhone) {
                val pending = pendingPairings(data)
                val asked = pending.firstOrNull()
                if (!foreground && asked != null && serverPairings.none { it.id == asked.id }) {
                    notifier.show("sharing", "1loop", "“${asked.device}” asks to use ${target.name}. Open 1loop to type its code.")
                }
                serverPairings = pending
            }
        }
    }

    // -- actions -------------------------------------------------------------

    /** The prompt's draft: the open chat's, or the start screen's for a project, on this target. */
    fun draftKey(project: String?): String =
        "${server?.key.orEmpty()}|${current ?: "new:" + (project ?: selectedProject ?: workspace)}"

    /** The server asks how the chat's new model receives the conversation (Handoff.kt). */
    class HandoffAsk(val plan: JSONObject, val choose: (JSONObject) -> Unit, val cancel: () -> Unit)
    var handoffAsk by mutableStateOf<HandoffAsk?>(null)

    fun send(text: String, mode: String = "send", project: String? = null, handoff: JSONObject? = null) {
        val generation = connectionGeneration
        val target = server ?: return
        val draft = draftKey(project)
        // What this message carries, as it is now: files added meanwhile stay for the next one.
        val sent = attachments.filter { it.ready != null && it.draft == draft }
        val body = JSONObject().put("chat", current.orEmpty()).put("text", text).put("mode", mode)
            .put("workspace", project ?: chats.firstOrNull { it.id == current }?.workspace ?: selectedProject ?: workspace)
        if (current == null && body.optString("workspace") == NO_FOLDER) body.put("workspace", "").put("noFolder", true)
        if (sent.isNotEmpty()) body.put("attachments", JSONArray(sent.map { it.ready }))
        handoff?.let { body.put("handoff", it) }
        val pending = "sending:${java.util.UUID.randomUUID()}|$draft"
        drafts.save(pending, text)
        problem = null
        followEnd = true // sending a message returns to the live answer, as on the desktop (#685)
        sendRequest(target, generation, draft, text, body, sent, pending)
    }

    private fun sendRequest(target: Server, generation: Long, draft: String, text: String, body: JSONObject, sent: List<Attachment>, pending: String) {
        fun restore() {
            drafts.restore(draft, text)
            drafts.save(pending, "")
            draftRevision++
        }
        scope.launch {
            try {
                val reply = onConnection(target, generation) { it.post("/api/send", body) }
                if (generation != connectionGeneration) return@launch // another target since: nothing of this one to touch
                drafts.save(pending, "")
                val keys = sent.map { it.key }.toSet()
                attachments.removeAll { it.key in keys }
                val id = reply.optString("chat")
                if (current == null && body.optString("chat").isEmpty() && id.isNotEmpty()) open(id)
            } catch (e: CancellationException) {
                restore()
                throw e
            } catch (e: ApiError) {
                val plan = e.body?.optJSONObject("handoff")
                if (plan != null && e.status == 409 && generation == connectionGeneration) {
                    handoffAsk = HandoffAsk(plan, choose = { choice ->
                        handoffAsk = null
                        if (generation == connectionGeneration) {
                            body.put("handoff", choice)
                            sendRequest(target, generation, draft, text, body, sent, pending)
                        } else restore()
                    }, cancel = {
                        handoffAsk = null
                        restore()
                    })
                    return@launch
                }
                restore()
                actionFailed(generation, e)
            } catch (e: Exception) {
                restore()
                actionFailed(generation, e)
            }
        }
    }

    fun setModel(label: String? = null, effort: String? = null, tier: String? = null) {
        val generation = connectionGeneration
        val target = server ?: return
        val chat = current.orEmpty()
        // Shown at once; the computer confirms through its events.
        if (current == null) {
            label?.let { defaultModel = it }
            effort?.let { defaultEffort = it }
            tier?.let { defaultTier = it }
        } else meta = meta?.let { it.copy(model = label ?: it.model, effort = effort ?: it.effort, tier = tier ?: it.tier) }
        scope.launch {
            runCatching {
                val body = JSONObject().put("chat", chat).put("label", label.orEmpty()).put("effort", effort.orEmpty())
                tier?.let { body.put("tier", it) }
                onConnection(target, generation) { it.post("/api/model", body) }
            }.onFailure { actionFailed(generation, it) }
        }
    }

    private var limitsLoading = false

    private fun restoreLimits(array: JSONArray) {
        for (i in 0 until array.length()) {
            val account = array.getJSONObject(i)
            val windows = account.optJSONArray("windows")
            val next = AccountLimits(account.optString("note"), (0 until (windows?.length() ?: 0)).map {
                windows!!.getJSONObject(it).let { w -> LimitWindow(w.optString("label"), w.optDouble("left").toFloat(), w.optLong("reset")) }
            })
            val id = account.optString("account")
            if (next.windows.isNotEmpty() || limits[id]?.windows.isNullOrEmpty()) limits[id] = next
        }
    }

    fun loadLimits() {
        val generation = connectionGeneration
        val target = server ?: return
        if (limitsLoading) return
        limitsLoading = true
        scope.launch {
            try {
                val reply = onConnection(target, generation) { it.get("/api/limits") }
                val array = reply.optJSONArray("accounts") ?: return@launch
                restoreLimits(array)
                val cached = JSONArray()
                for ((id, value) in limits) cached.put(JSONObject().put("account", id).put("note", value.note).put("windows", JSONArray(value.windows.map {
                    JSONObject().put("label", it.label).put("left", it.left).put("reset", it.reset)
                })))
                prefs.edit { putString("limits:${target.key}", cached.toString()) }
            } catch (cancelled: CancellationException) { throw cancelled }
            catch (_: Exception) { /* Keep the last known usage during an outage. */ }
            finally { if (generation == connectionGeneration) limitsLoading = false }
        }
    }

    fun selectProject(path: String) {
        if (path !in projects && path !in worktrees && path != NO_FOLDER) return
        selectedProject = path
        server?.let { target -> prefs.edit { putString("project:${target.key}", path) } }
        open(null)
    }

    /** Folders to choose a project from: the target's own, or an SSH machine's (its ID). */
    suspend fun projectFolders(path: String, machine: String? = null): JSONObject {
        val target = server ?: error("Connect first.")
        val generation = connectionGeneration
        val query = "/api/projects?path=" + java.net.URLEncoder.encode(path, "UTF-8") +
            (machine?.let { "&machine=" + java.net.URLEncoder.encode(it, "UTF-8") } ?: "")
        return onConnection(target, generation) { it.get(query) }
    }

    suspend fun addProject(path: String, create: Boolean, machine: String? = null) {
        val target = server ?: error("Connect first.")
        val generation = connectionGeneration
        val body = JSONObject().put("path", path).put("create", create)
        machine?.let { body.put("machine", it) }
        val reply = onConnection(target, generation) { it.post("/api/projects", body) }
        projects = strings(reply.optJSONArray("projects"))
        applyMachines(reply)
        selectProject(reply.getString("workspace"))
    }

    /** The machine a project is on, null for the target's own folders. */
    fun machineOf(project: String?): SshMachine? = projectMachine(machines, projectMachines, projectOf(project))

    private fun applyMachines(data: JSONObject) {
        data.optJSONArray("machines")?.let { machines = parseMachines(it) }
        data.optJSONObject("projectMachines")?.let { projectMachines = stringMap(it) }
    }

    suspend fun changeProject(path: String, name: String? = null) {
        val target = server ?: error("Connect first.")
        val generation = connectionGeneration
        val body = JSONObject().put("path", path)
        if (name == null) body.put("confirm", path) else body.put("name", name)
        val action = if (name == null) "delete" else "rename"
        val reply = onConnection(target, generation) { it.post("/api/projects/$action", body) }
        applyProjects(reply)
        val destination = reply.optString("workspace")
        if (name != null) {
            val oldDraft = "${target.key}|new:$path"
            drafts.restore("${target.key}|new:$destination", drafts.get(oldDraft))
        }
        refresh(target, generation)
        if (current != null && chats.none { it.id == current }) open(null)
    }

    /** A project's environment variables, for its chats' commands and terminals (#693, GET /api/projects/env). */
    suspend fun projectEnv(path: String): JSONObject {
        val target = server ?: error("Connect first.")
        val reply = onConnection(target, connectionGeneration) { it.get("/api/projects/env?path=" + java.net.URLEncoder.encode(path, "UTF-8")) }
        return reply.optJSONObject("env") ?: JSONObject()
    }

    /** Replaces a project's variables; none forgets them. */
    suspend fun saveProjectEnv(path: String, env: JSONObject) {
        val target = server ?: error("Connect first.")
        onConnection(target, connectionGeneration) { it.post("/api/projects/env", JSONObject().put("path", path).put("env", env)) }
    }

    /** A project's default model for its new chats (GET /api/projects/model): account, model and effort, the model "" for none. */
    suspend fun projectModel(path: String): JSONObject {
        val target = server ?: error("Connect first.")
        return onConnection(target, connectionGeneration) { it.get("/api/projects/model?path=" + java.net.URLEncoder.encode(path, "UTF-8")) }
    }

    /** Sets a project's default model; an empty model forgets it. */
    suspend fun saveProjectModel(path: String, account: String, model: String, effort: String) {
        val target = server ?: error("Connect first.")
        onConnection(target, connectionGeneration) {
            it.post("/api/projects/model", JSONObject().put("path", path).put("account", account).put("model", model).put("effort", effort))
        }
    }

    /** A project's AGENTS.md, its project memory (#694): its text, and whether the file exists. */
    suspend fun projectMemory(path: String): Pair<String, Boolean> {
        val target = server ?: error("Connect first.")
        val reply = onConnection(target, connectionGeneration) { it.get("/api/projects/memory?workspace=" + java.net.URLEncoder.encode(path, "UTF-8")) }
        return reply.optString("text") to reply.optBoolean("exists")
    }

    /** Saves AGENTS.md; refused when it changed since before was read. */
    suspend fun saveProjectMemory(path: String, before: String, after: String) {
        val target = server ?: error("Connect first.")
        onConnection(target, connectionGeneration) {
            it.post("/api/projects/memory?workspace=" + java.net.URLEncoder.encode(path, "UTF-8"), JSONObject().put("before", before).put("after", after))
        }
    }

    private fun applyProjects(data: JSONObject) {
        projects = strings(data.optJSONArray("projects"))
        data.optJSONObject("worktrees")?.let { worktrees = stringMap(it) }
        applyMachines(data)
        val previous = data.optString("previous")
        val destination = data.optString("workspace")
        val selected = selectedProject.orEmpty()
        if (previous.isNotEmpty() && (selected == previous || selected.startsWith("$previous/") || selected.startsWith("$previous\\"))) {
            selectedProject = if (destination.isEmpty()) null else destination + selected.removePrefix(previous)
        }
        if (selectedProject !in projects && selectedProject !in worktrees && selectedProject != NO_FOLDER) selectedProject = projects.firstOrNull()
        server?.let { target -> prefs.edit { putString("project:${target.key}", selectedProject) } }
    }

    suspend fun savePreferences(text: String) {
        val target = server ?: error("Connect first.")
        val generation = connectionGeneration
        val reply = onConnection(target, generation) { it.post("/api/preferences", JSONObject().put("userPreferences", text)) }
        userPreferences = reply.optString("userPreferences")
    }

    /** The chat's MCP tools and their sizes, for the context breakdown's list. */
    suspend fun contextTools(chat: String): List<ContextTool> {
        val target = server ?: error("Connect first.")
        val generation = connectionGeneration
        return ContextUsage.from(onConnection(target, generation) { it.get("/api/chats/$chat/context") }).mcpTools
    }

    /** What a chat's composer offers after "@" (a new chat's when chat is null). */
    suspend fun mentions(chat: String?): List<Mention> {
        val target = server ?: error("Connect first.")
        val generation = connectionGeneration
        return Mention.list(onConnection(target, generation) { it.get("/api/mentions?chat=" + java.net.URLEncoder.encode(chat.orEmpty(), "UTF-8")) })
    }

    suspend fun setMemory(enabled: Boolean) {
        val target = server ?: error("Connect first.")
        val generation = connectionGeneration
        val reply = onConnection(target, generation) { it.post("/api/memory", JSONObject().put("enabled", enabled)) }
        memoryEnabled = reply.optBoolean("memory")
    }

    suspend fun setWrapUp(enabled: Boolean) {
        val target = server ?: error("Connect first.")
        val generation = connectionGeneration
        val reply = onConnection(target, generation) { it.post("/api/wrap-up", JSONObject().put("enabled", enabled)) }
        wrapUpEnabled = reply.optBoolean("wrapUp")
    }

    /** model: an account's model (connectionId, model), or null for none. */
    suspend fun setNamingModel(model: JSONObject?) {
        val target = server ?: error("Connect first.")
        val reply = onConnection(target, connectionGeneration) { it.post("/api/naming-model", JSONObject().put("model", model ?: JSONObject.NULL)) }
        namingModel = reply.optJSONObject("namingModel")
    }

    /** 0: automatic, from the server's memory. */
    suspend fun setMaxSubchats(count: Int) {
        val target = server ?: error("Connect first.")
        val reply = onConnection(target, connectionGeneration) { it.post("/api/max-subchats", JSONObject().put("maxSubchats", count)) }
        maxSubchats = reply.optInt("maxSubchats")
    }

    suspend fun setDynamicCompaction(enabled: Boolean) {
        val target = server ?: error("Connect first.")
        val reply = onConnection(target, connectionGeneration) { it.post("/api/dynamic-compaction", JSONObject().put("enabled", enabled)) }
        dynamicCompaction = reply.optBoolean("dynamicCompaction")
    }

    suspend fun saveAutoResume(policy: JSONObject) {
        val target = server ?: error("Connect first.")
        val generation = connectionGeneration
        onConnection(target, generation) { it.post("/api/auto-resume", JSONObject().put("policy", policy)) }
    }

    suspend fun saveDefaultModels(account: String, models: Map<String, String>) {
        val target = server ?: error("Connect first.")
        val generation = connectionGeneration
        onConnection(target, generation) { it.post("/api/model/defaults", JSONObject().put("account", account).put("models", JSONObject(models))) }
    }

    suspend fun setModelCompaction(label: String, limit: Int) {
        val target = server ?: error("Connect first.")
        val generation = connectionGeneration
        onConnection(target, generation) { it.post("/api/model/compaction", JSONObject().put("label", label).put("limit", limit)) }
    }

    /** Local mode: whether this phone is shared, its devices and the pairings waiting. */
    suspend fun refreshSharing(notify: Boolean = false) {
        val target = server?.takeIf { it.localPhone } ?: return
        val state = SharingState.from(onConnection(target, connectionGeneration) { it.get("/api/local/sharing") })
        val asked = state.pending.firstOrNull()
        if (notify && !foreground && asked != null && sharing?.pending?.none { it.id == asked.id } != false) {
            notifier.show("sharing", "1loop", "“${asked.device}” asks to use this phone. Open 1loop to type its code.")
        }
        sharing = state
    }

    suspend fun setSharing(enabled: Boolean) {
        val target = server?.takeIf { it.localPhone } ?: error("Only on this phone's engine.")
        onConnection(target, connectionGeneration) { it.post("/api/local/sharing", JSONObject().put("enabled", enabled)) }
        refreshSharing()
    }

    suspend fun answerPairing(id: String, code: String, approve: Boolean) {
        val target = server ?: return
        if (!target.localPhone) { // a headless server this phone is paired with
            onConnection(target, connectionGeneration) { it.post("/api/pairings/$id", JSONObject().put("code", code).put("approve", approve)) }
            serverPairings = serverPairings.filter { it.id != id }
            return
        }
        try {
            onConnection(target, connectionGeneration) { it.post("/api/local/pairings/$id", JSONObject().put("code", code).put("approve", approve)) }
        } finally {
            refreshSharing()
        }
    }

    suspend fun revokeDevice(index: Int) {
        val target = server?.takeIf { it.localPhone } ?: return
        onConnection(target, connectionGeneration) { it.post("/api/local/devices/$index/revoke", JSONObject()) }
        refreshSharing()
    }

    /** The devices paired with the headless server open now (#428). */
    suspend fun pairedDevices(): List<ServerDevice> {
        val target = server?.takeIf { !it.localPhone && !it.desktop } ?: return emptyList()
        return serverDevices(onConnection(target, connectionGeneration) { it.get("/api/devices") })
    }

    /** Unpairs another device from the headless server open now. */
    suspend fun revokeServerDevice(id: String) {
        val target = server?.takeIf { !it.localPhone && !it.desktop } ?: return
        onConnection(target, connectionGeneration) { it.post(revokePath(id), JSONObject()) }
    }

    /**
     * Forgets a paired computer or server (#428). A headless server first
     * unpairs this phone, so that its token stops working there; one that does
     * not answer is forgotten here all the same, and problem says how to finish.
     */
    fun unpair(target: Server) {
        scope.launch {
            // Left first: the revocation ends the open stream, whose 401 must not find this server still open.
            if (target.key == server?.key) leave()
            val told = target.desktop || !target.paired ||
                withContext(Dispatchers.IO) { runCatching { unpairFrom(Api(target)) }.isSuccess }
            unlink(target.key)
            if (!told) problem = "${target.name} is forgotten on this phone, but it could not be told. Remove this phone from its paired devices on another device, or type devices then revoke in its console."
        }
    }

    /** Erases the agent's browser data where it runs: this phone's WebView, or the computer's browser. */
    suspend fun clearBrowser() {
        val target = server ?: error("Connect first.")
        if (target.localPhone) local.browser.clearData()
        else onConnection(target, connectionGeneration) { it.post("/api/browser/clear", JSONObject()) }
    }

    /** A route of the extensions (skills, plugins, MCP servers) where the agent runs: GET without a body. */
    suspend fun extensionsCall(path: String, body: JSONObject? = null, timeout: Int = 20000): JSONObject {
        val target = server ?: error("Connect first.")
        return onConnection(target, connectionGeneration) { if (body == null) it.get(path) else it.post(path, body, timeout) }
    }

    /** Same as [extensionsCall] for routes that return a JSON array (such as /api/usage/prices). */
    suspend fun extensionsArray(path: String, post: Boolean = false, body: JSONObject? = null, timeout: Int = 20000): JSONArray {
        val target = server ?: error("Connect first.")
        return onConnection(target, connectionGeneration) { if (!post && body == null) it.getArray(path) else it.postArray(path, body, timeout) }
    }

    /** The hooks file of the machine the agent runs on, as text. */
    suspend fun loadHooks(): String {
        val target = server ?: error("Connect first.")
        return onConnection(target, connectionGeneration) { it.get("/api/hooks") }.optString("content")
    }

    /** Checked by the computer, which says what is wrong when it refuses. */
    suspend fun saveHooks(content: String) {
        val target = server ?: error("Connect first.")
        onConnection(target, connectionGeneration) { it.post("/api/hooks", JSONObject().put("content", content)) }
    }

    fun chooseApprovalMode(mode: String) {
        val generation = connectionGeneration
        val target = server ?: return
        approvalMode = mode
        revokeAdbInApprovalMode()
        scope.launch {
            runCatching { onConnection(target, generation) { it.post("/api/approval-mode", JSONObject().put("mode", mode)) } }
                .onFailure { actionFailed(generation, it) }
        }
    }

    // Versions of messages. An edit's index is taken when its sheet opens (firstItem + shown
    // index): a page loaded above meanwhile must not move it to another message.
    fun editMessage(absoluteIndex: Int, text: String) =
        chatAction("/message", JSONObject().put("index", absoluteIndex).put("action", "edit").put("text", text))

    fun retryMessage(index: Int) = chatAction("/message", JSONObject().put("index", firstItem + index).put("action", "retry"))

    fun switchVersion(anchor: String, delta: Int) = chatAction("/version", JSONObject().put("anchor", anchor).put("delta", delta))

    /** A background task's own Stop; the list follows through the "meta" event. */
    fun stopTask(id: String) = chatAction("/tasks/$id/stop", JSONObject())

    /** The end of a background task's output, null when it cannot be read (an older server). */
    suspend fun taskOutput(id: String): String? {
        val chat = current ?: return null
        val target = server ?: return null
        val generation = connectionGeneration
        return runCatching { onConnection(target, generation) { it.get("/api/chats/$chat/tasks/$id") }.optString("output") }
            .onFailure { if (it is CancellationException) throw it }.getOrNull()
    }

    /** A goal card's control: the /goal command it names, sent as typed (agent/goal.go). */
    fun goalCommand(text: String) {
        val generation = connectionGeneration
        val target = server ?: return
        val id = current ?: return
        problem = null
        scope.launch {
            try {
                onConnection(target, generation) { it.post("/api/send", JSONObject().put("chat", id).put("text", text)) }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                actionFailed(generation, e)
            }
        }
    }

    /** The chat reloads through the "replace" event; a refusal (a reply under way) shows. */
    private fun chatAction(path: String, body: JSONObject) {
        val generation = connectionGeneration
        val target = server ?: return
        val id = current ?: return
        problem = null
        scope.launch {
            try {
                onConnection(target, generation) { it.post("/api/chats/$id$path", body) }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                actionFailed(generation, e) // not on a target chosen since
            }
        }
    }

    // -- attachments: sent to the workspace as soon as picked ------------------

    fun attach(uris: List<android.net.Uri>, project: String?) {
        val generation = connectionGeneration
        val target = server ?: return
        // The open chat's project, or the one a new chat starts in.
        val folder = project ?: chats.firstOrNull { it.id == current }?.workspace ?: selectedProject ?: workspace
        val draft = draftKey(project)
        for (uri in uris) {
            var name = "file"
            var size = -1L
            runCatching {
                context.contentResolver.query(uri, null, null, null, null)?.use { cursor ->
                    if (cursor.moveToFirst()) {
                        cursor.getColumnIndex(android.provider.OpenableColumns.DISPLAY_NAME).takeIf { it >= 0 }?.let { name = cursor.getString(it) ?: name }
                        cursor.getColumnIndex(android.provider.OpenableColumns.SIZE).takeIf { it >= 0 && !cursor.isNull(it) }?.let { size = cursor.getLong(it) }
                    }
                }
            }
            val key = java.util.UUID.randomUUID().toString()
            val image = context.contentResolver.getType(uri)?.startsWith("image/") == true
            if (size > MAX_ATTACHMENT) {
                attachments.add(Attachment(key, uri, name, size, image, folder, draft, problem = "Larger than 64 MiB"))
                continue
            }
            attachments.add(Attachment(key, uri, name, size, image, folder, draft))
            uploads[key] = scope.launch {
                var reply: JSONObject? = null
                var failure: String? = null
                try {
                    val path = "/api/attachments?workspace=" + java.net.URLEncoder.encode(folder, "UTF-8") + "&name=" + java.net.URLEncoder.encode(name, "UTF-8")
                    reply = onConnection(target, generation) { api ->
                        context.contentResolver.openInputStream(uri)?.use { api.upload(path, it, size) } ?: throw ApiError("Cannot read this file.")
                    }
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    failure = e.message ?: "Not sent"
                }
                uploads.remove(key)
                val index = attachments.indexOfFirst { it.key == key }
                if (index >= 0) attachments[index] = attachments[index].copy(ready = reply, problem = failure)
            }
        }
    }

    // -- the file browser (Files.kt) ---------------------------------------------

    private fun fileQuery(workspace: String, path: String) =
        "workspace=" + java.net.URLEncoder.encode(workspace, "UTF-8") + "&path=" + java.net.URLEncoder.encode(path, "UTF-8")

    suspend fun listFiles(workspace: String, folder: String): List<ProjectFile> {
        val target = server ?: throw ApiError("Connect first.")
        val reply = onConnection(target, connectionGeneration) { it.get("/api/files?" + fileQuery(workspace, folder)) }
        val entries = reply.optJSONArray("entries")
        return (0 until (entries?.length() ?: 0)).map { i ->
            entries!!.getJSONObject(i).let { ProjectFile(it.optString("name"), it.optString("path"), it.optBoolean("dir"), it.optLong("size")) }
        }
    }

    suspend fun filePreview(workspace: String, path: String): JSONObject {
        val target = server ?: throw ApiError("Connect first.")
        return onConnection(target, connectionGeneration) { it.get("/api/files/content?" + fileQuery(workspace, path)) }
    }

    suspend fun fileBytes(workspace: String, path: String): ByteArray {
        val target = server ?: throw ApiError("Connect first.")
        return onConnection(target, connectionGeneration) { it.bytes("/api/files/download?" + fileQuery(workspace, path)) }
    }

    /** Opens a project file with the phone's app for its type: a cited file that is not text. */
    suspend fun openWithApp(workspace: String, path: String) {
        val target = server ?: throw ApiError("Connect first.")
        val name = path.substringAfterLast('/')
        val copy = java.io.File(java.io.File(context.cacheDir, "opened").apply { mkdirs() }, name)
        onConnection(target, connectionGeneration) { api -> copy.outputStream().use { api.download("/api/files/download?" + fileQuery(workspace, path), it) } }
        val type = android.webkit.MimeTypeMap.getSingleton().getMimeTypeFromExtension(name.substringAfterLast('.', "").lowercase()) ?: "application/octet-stream"
        val uri = androidx.core.content.FileProvider.getUriForFile(context, "${context.packageName}.opened", copy)
        try {
            context.startActivity(
                android.content.Intent(android.content.Intent.ACTION_VIEW).setDataAndType(uri, type)
                    .addFlags(android.content.Intent.FLAG_GRANT_READ_URI_PERMISSION or android.content.Intent.FLAG_ACTIVITY_NEW_TASK),
            )
        } catch (e: android.content.ActivityNotFoundException) {
            throw ApiError("No app on this phone opens $name.")
        }
    }

    /** Sends a project file to another app of the phone through Android's share sheet (#105). */
    suspend fun shareWithApp(workspace: String, file: ProjectFile) {
        val target = server ?: throw ApiError("Connect first.")
        // A folder of its own in the opened files' cache, which their FileProvider already serves.
        val folder = java.io.File(java.io.File(context.cacheDir, "opened"), "shared").apply { mkdirs() }
        val copy = java.io.File(folder, file.name)
        onConnection(target, connectionGeneration) { api -> copy.outputStream().use { api.download("/api/files/download?" + fileQuery(workspace, file.path), it) } }
        val type = android.webkit.MimeTypeMap.getSingleton().getMimeTypeFromExtension(file.name.substringAfterLast('.', "").lowercase()) ?: "application/octet-stream"
        val uri = androidx.core.content.FileProvider.getUriForFile(context, "${context.packageName}.opened", copy)
        val send = android.content.Intent(android.content.Intent.ACTION_SEND).setType(type)
            .putExtra(android.content.Intent.EXTRA_STREAM, uri)
            .addFlags(android.content.Intent.FLAG_GRANT_READ_URI_PERMISSION)
        send.clipData = android.content.ClipData.newRawUri(file.name, uri) // the chooser's preview, and the grant to the app picked
        try {
            context.startActivity(android.content.Intent.createChooser(send, "Send ${file.name}").addFlags(android.content.Intent.FLAG_ACTIVITY_NEW_TASK))
        } catch (e: android.content.ActivityNotFoundException) {
            throw ApiError("No app on this phone can receive ${file.name}.")
        }
    }

    /** Saves a project file in the phone's Downloads; returns where. */
    suspend fun downloadFile(workspace: String, file: ProjectFile): String {
        val target = server ?: throw ApiError("Connect first.")
        val path = "/api/files/download?" + fileQuery(workspace, file.path)
        return onConnection(target, connectionGeneration) { api ->
            if (android.os.Build.VERSION.SDK_INT >= 29) {
                val values = android.content.ContentValues().apply {
                    put(android.provider.MediaStore.Downloads.DISPLAY_NAME, file.name)
                    put(android.provider.MediaStore.Downloads.IS_PENDING, 1)
                }
                val resolver = context.contentResolver
                val uri = resolver.insert(android.provider.MediaStore.Downloads.EXTERNAL_CONTENT_URI, values) ?: throw ApiError("Cannot write in Downloads.")
                try {
                    resolver.openOutputStream(uri)?.use { api.download(path, it) } ?: throw ApiError("Cannot write in Downloads.")
                    values.clear()
                    values.put(android.provider.MediaStore.Downloads.IS_PENDING, 0)
                    resolver.update(uri, values, null, null)
                } catch (e: Exception) {
                    resolver.delete(uri, null, null) // no half file in Downloads
                    throw e
                }
                "Downloads/${file.name}"
            } else {
                val dir = context.getExternalFilesDir(android.os.Environment.DIRECTORY_DOWNLOADS) ?: throw ApiError("Cannot write in Downloads.")
                val out = java.io.File(dir, file.name)
                out.outputStream().use { api.download(path, it) }
                out.path
            }
        }
    }

    /** Copies a file of the phone (picked, or shared to 1loop) into a folder of the project. */
    suspend fun addToProject(uri: android.net.Uri, workspace: String, folder: String): String {
        val target = server ?: throw ApiError("Connect first.")
        var name = "file"
        var size = -1L
        runCatching {
            context.contentResolver.query(uri, null, null, null, null)?.use { cursor ->
                if (cursor.moveToFirst()) {
                    cursor.getColumnIndex(android.provider.OpenableColumns.DISPLAY_NAME).takeIf { it >= 0 }?.let { name = cursor.getString(it) ?: name }
                    cursor.getColumnIndex(android.provider.OpenableColumns.SIZE).takeIf { it >= 0 && !cursor.isNull(it) }?.let { size = cursor.getLong(it) }
                }
            }
        }
        val path = "/api/files/upload?" + fileQuery(workspace, folder) + "&name=" + java.net.URLEncoder.encode(name, "UTF-8")
        val reply = onConnection(target, connectionGeneration) { api ->
            context.contentResolver.openInputStream(uri)?.use { api.upload(path, it, size) } ?: throw ApiError("Cannot read this file.")
        }
        return reply.optString("path", name)
    }

    /** A project file joins the next message, as an attached file does. */
    fun attachProjectFile(workspace: String, file: ProjectFile) {
        val ready = JSONObject().put("name", file.name).put("path", file.path).put("workspace", workspace)
        attachments.add(Attachment(java.util.UUID.randomUUID().toString(), android.net.Uri.EMPTY, file.name, file.size, false, workspace, draftKey(null), ready = ready))
    }

    suspend fun sendProjectFile(workspace: String, file: ProjectFile, peer: Server, destination: String): String =
        kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) {
            val target = server ?: throw ApiError("Connect first.")
            val generation = connectionGeneration
            val temporary = java.io.File.createTempFile("shared-file-", ".tmp", context.cacheDir)
            try {
                onConnection(target, generation) { api ->
                    temporary.outputStream().use { api.download("/api/files/download?" + fileQuery(workspace, file.path), it) }
                }
                val path = "/api/files/upload?" + fileQuery(destination, "") + "&name=" + java.net.URLEncoder.encode(file.name, "UTF-8")
                val reply = temporary.inputStream().use { Api(peer).upload(path, it, temporary.length()) }
                reply.optString("path", file.name)
            } finally {
                temporary.delete()
            }
        }

    /**
     * Copies a project with its chats between this phone's engine and a paired
     * desktop or server, either way; with planOnly, only says what it would do.
     */
    suspend fun copyProject(peer: Server, pull: Boolean, local: String, remote: String, planOnly: Boolean): JSONObject =
        kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) {
            val engine = this@RemoteApp.local.activeServer.value ?: throw ApiError("Start the agent on this phone first (Local phone).")
            val body = JSONObject()
                .put("peer", JSONObject().put("url", "https://${peer.host}:${peer.port}").put("token", peer.token).put("fingerprint", peer.fingerprint))
                .put("direction", if (pull) "pull" else "push").put("local", local).put("remote", remote).put("plan", planOnly)
            Api(engine).post("/api/local/sync", body, readTimeout = 3_600_000)
        }

    /**
     * Moves a chat with its project, its agent at work, between this phone's
     * engine and a paired desktop or server (#18). It waits for the agent's
     * step to end, so it may last.
     */
    suspend fun moveChat(peer: Server, pull: Boolean, local: String, remote: String, chat: String): JSONObject =
        kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) {
            val engine = this@RemoteApp.local.activeServer.value ?: throw ApiError("Start the agent on this phone first (Local phone).")
            val body = JSONObject()
                .put("peer", JSONObject().put("url", "https://${peer.host}:${peer.port}").put("token", peer.token).put("fingerprint", peer.fingerprint))
                .put("peerName", peer.name).put("direction", if (pull) "pull" else "push").put("local", local).put("remote", remote).put("chat", chat)
            Api(engine).post("/api/local/move", body, readTimeout = 3_600_000)
        }

    /** Files shared to 1loop from another app, waiting for the user to place them (Files.kt). */
    val shared = mutableStateListOf<android.net.Uri>()

    // -- Loopy (Loopy.kt) -------------------------------------------------------

    val loopy = LoopyStore(this, scope)
    var loopyOpen by mutableStateOf(prefs.getBoolean("loopyOpen", false))
        private set
    var loopyPage by mutableStateOf<String?>(null) // "memory", "files", "settings", "routine:<id>"
    var loopyTab by mutableStateOf("General") // of its settings
    var loopyShow by mutableStateOf<String?>(null) // the message to bring on screen
    var loopyDraft by mutableStateOf<String?>(null) // a text shared to Loopy
    var loopySpeak by mutableStateOf(false) // asked aloud: answered aloud
    // The files for the next message to Loopy, shown as 1loop's composer shows its own
    // (AttachmentTray): ready once copied into Loopy's folder, the path in ready.
    val loopyStaged = mutableStateListOf<Attachment>()
    val loopyFiles get() = loopyStaged.mapNotNull { it.ready?.optString("path")?.takeIf(String::isNotEmpty) }

    /** The target the user's Loopy lives on; null: the one open. */
    var loopyHome by mutableStateOf(prefs.getString("loopyAt", null))
        private set

    /** Loopy's space: on the target it lives on, opened first when it is another one. */
    fun openLoopy(show: String? = null) {
        showLoopy(true)
        loopyPage = null
        loopyShow = show
        val at = loopyHome?.takeIf { key -> linked.any { it.key == key } } ?: server?.key
        if (at != null && at != server?.key) openOn(at)
        LoopyCheckJob.schedule(context)
    }

    fun closeLoopy() = showLoopy(false)

    private fun showLoopy(on: Boolean) {
        loopyOpen = on
        prefs.edit { putBoolean("loopyOpen", on) }
    }

    /** Another target's Loopy becomes the user's. */
    fun chooseLoopyHome(key: String) {
        loopyHome = key
        prefs.edit { putString("loopyAt", key) }
        if (key != server?.key) openOn(key)
    }

    suspend fun <T> loopyCall(call: (Api) -> T): T {
        val target = server ?: throw ApiError("Connect first.")
        return onConnection(target, connectionGeneration, call)
    }

    /** Sends what is written, with the files given since the last message. */
    fun loopySend(text: String) {
        val files = loopyFiles
        val staged = loopyStaged.toList()
        loopyStaged.clear()
        loopy.act {
            try {
                loopyCall { it.post("/api/loopy/send", JSONObject().put("text", text.trim()).put("files", JSONArray(files))) }
            } catch (failure: Exception) {
                if (failure !is CancellationException) { loopyDraft = text; loopyStaged.addAll(0, staged) } // back in the composer
                throw failure
            }
        }
    }

    /** Copies files into Loopy's folder; [done] gets where they are. */
    fun loopyUpload(uris: List<android.net.Uri>, dir: String, done: (List<String>) -> Unit) = loopy.act {
        val paths = uris.map { uri ->
            var name = "file"
            var size = -1L
            runCatching {
                context.contentResolver.query(uri, null, null, null, null)?.use { cursor ->
                    if (cursor.moveToFirst()) {
                        cursor.getColumnIndex(android.provider.OpenableColumns.DISPLAY_NAME).takeIf { it >= 0 }?.let { name = cursor.getString(it) ?: name }
                        cursor.getColumnIndex(android.provider.OpenableColumns.SIZE).takeIf { it >= 0 && !cursor.isNull(it) }?.let { size = cursor.getLong(it) }
                    }
                }
            }
            fun encode(part: String) = java.net.URLEncoder.encode(part, "UTF-8")
            loopyCall { api ->
                context.contentResolver.openInputStream(uri)?.use { api.upload("/api/loopy/file?dir=${encode(dir)}&name=${encode(name)}", it, size) } ?: throw ApiError("Cannot read this file.")
            }.optString("path")
        }
        done(paths)
    }

    /** Files for the next message to Loopy. */
    fun loopyGive(uris: List<android.net.Uri>) {
        for (uri in uris) {
            var name = "file"
            var size = -1L
            runCatching {
                context.contentResolver.query(uri, null, null, null, null)?.use { cursor ->
                    if (cursor.moveToFirst()) {
                        cursor.getColumnIndex(android.provider.OpenableColumns.DISPLAY_NAME).takeIf { it >= 0 }?.let { name = cursor.getString(it) ?: name }
                        cursor.getColumnIndex(android.provider.OpenableColumns.SIZE).takeIf { it >= 0 && !cursor.isNull(it) }?.let { size = cursor.getLong(it) }
                    }
                }
            }
            val image = context.contentResolver.getType(uri)?.startsWith("image/") == true
            val key = "loopy:" + java.util.UUID.randomUUID()
            loopyStaged.add(Attachment(key, uri, name, size, image, "/inbox", "loopy"))
            fun settle(change: (Attachment) -> Attachment) {
                val at = loopyStaged.indexOfFirst { it.key == key }
                if (at >= 0) loopyStaged[at] = change(loopyStaged[at])
            }
            scope.launch {
                try {
                    fun encode(part: String) = java.net.URLEncoder.encode(part, "UTF-8")
                    val path = loopyCall { api ->
                        context.contentResolver.openInputStream(uri)?.use { api.upload("/api/loopy/file?dir=${encode("/inbox")}&name=${encode(name)}", it, size) } ?: throw ApiError("Cannot read this file.")
                    }.optString("path")
                    settle { it.copy(ready = JSONObject().put("path", path)) }
                } catch (cancelled: CancellationException) {
                    throw cancelled
                } catch (failure: Exception) {
                    settle { it.copy(problem = failure.message ?: "Could not send it") }
                }
            }
        }
    }

    /** Takes it out of the next message to Loopy (the copy in its folder stays). */
    fun loopyRemove(key: String) {
        loopyStaged.removeAll { it.key == key }
    }

    /** A delegated task's chat, in 1loop's space. */
    fun openLoopyTask(task: LoopyTask) {
        if (task.chat.isEmpty()) {
            loopyShow = loopy.messages.lastOrNull { it.card?.task == task.id }?.id
            return
        }
        closeLoopy()
        open(task.chat)
    }

    /** Takes it out of the next message; the copy already in the workspace stays. */
    fun removeAttachment(key: String) {
        uploads.remove(key)?.cancel()
        attachments.removeAll { it.key == key }
    }

    /** The files picked for the next message of this draft, kept while other chats are shown (#409). */
    fun staged(draft: String) = attachments.filter { it.draft == draft }

    /** Leaves out the draft's files sent to another workspace than the message's: it would refuse them. */
    fun retainAttachments(draft: String, workspace: String) {
        staged(draft).filter { !it.belongsTo(workspace) }.forEach { removeAttachment(it.key) }
    }

    fun clearAttachments() {
        uploads.values.forEach { it.cancel() }
        uploads.clear()
        attachments.clear()
    }

    /** Stops the chat on screen, or another one (from the badge or the Live Update). */
    fun stop(chat: String? = current) {
        val generation = connectionGeneration
        val target = server ?: return
        val id = chat ?: return
        scope.launch { runCatching { onConnection(target, generation) { it.post("/api/stop", JSONObject().put("chat", id)) } } }
    }

    // -- the chat's side panel ------------------------------------------------

    internal fun panelPath(context: String, suffix: String = ""): String =
        "/api/chats/${android.net.Uri.encode(context)}/panel$suffix"

    /** The panel's tabs on the computer; null when it cannot be reached. */
    suspend fun panelTabs(chat: String): List<PanelTab>? {
        val generation = connectionGeneration
        val target = server ?: return null
        return runCatching {
            val reply = onConnection(target, generation) { it.get(panelPath(chat)) }
            val array = reply.optJSONArray("tabs")
            (0 until (array?.length() ?: 0)).map { i ->
                array!!.getJSONObject(i).let { PanelTab(it.optString("key"), it.optString("kind"), it.optString("title"), it.optString("url"), it.optInt("index")) }
            }
        }.onFailure { if (it is CancellationException) throw it }.getOrNull()
    }

    suspend fun panelTab(chat: String, key: String): JSONObject? {
        val generation = connectionGeneration
        val target = server ?: return null
        return runCatching { onConnection(target, generation) { it.get(panelPath(chat, "/$key")) } }.onFailure { if (it is CancellationException) throw it }.getOrNull()
    }

    suspend fun panelScreen(chat: String, key: String): ByteArray? {
        val generation = connectionGeneration
        val target = server ?: return null
        return runCatching { onConnection(target, generation) { it.bytes(panelPath(chat, "/$key/screen")) } }.onFailure { if (it is CancellationException) throw it }.getOrNull()
    }

    /** Input for a browser or a terminal tab; see remote_panel.go. */
    fun panelInput(chat: String, key: String, action: String, text: String = "", x: Float = 0f, y: Float = 0f, dy: Float = 0f) {
        val generation = connectionGeneration
        val target = server ?: return
        scope.launch {
            inputs.withLock { sendInput(target, generation, chat, key, action, text, x, y, dy) }
        }
    }

    /** Follows a browser tab: its frames and its state, until cancelled. */
    suspend fun panelStream(chat: String, key: String, onMessage: suspend (Char, ByteArray) -> Unit) {
        val generation = connectionGeneration
        val target = server ?: return
        Api(target).messages(panelPath(chat, "/$key/stream")) { kind, bytes ->
            if (generation != connectionGeneration) throw CancellationException("Connection changed")
            onMessage(kind, bytes)
        }
    }

    // Scrolling sends a wheel per few pixels of drag: while one waits for
    // its turn, the next ones add to it instead of queuing behind it.
    private val scrolls = mutableMapOf<String, FloatArray>()

    /** A panel input that answers (browser logs, JavaScript, a resize); throws when refused. */
    suspend fun panelCall(chat: String, key: String, body: JSONObject): JSONObject {
        val generation = connectionGeneration
        val target = server ?: throw ApiError("Not connected.")
        return onConnection(target, generation) { it.post(panelPath(chat, "/$key/input"), body) }
    }

    fun panelScroll(chat: String, key: String, x: Float, y: Float, dy: Float) {
        val generation = connectionGeneration
        val target = server ?: return
        val id = "$chat/$key"
        scrolls[id]?.let { it[2] += dy; return }
        scrolls[id] = floatArrayOf(x, y, dy)
        scope.launch {
            inputs.withLock {
                if (generation != connectionGeneration) return@withLock
                val wheel = scrolls.remove(id) ?: return@withLock
                sendInput(target, generation, chat, key, "scroll", "", wheel[0], wheel[1], wheel[2])
            }
        }
    }

    // One at a time, in order: a tap then typing must reach the page so.
    private val inputs = Mutex()

    private suspend fun sendInput(target: Server, generation: Long, chat: String, key: String, action: String, text: String, x: Float, y: Float, dy: Float) {
        runCatching {
            val body = JSONObject().put("action", action).put("text", text).put("x", x.toDouble()).put("y", y.toDouble()).put("dy", dy.toDouble())
            onConnection(target, generation) { it.post(panelPath(chat, "/$key/input"), body) }
        }.onFailure { actionFailed(generation, it) }
    }

    fun answer(request: Questions, answers: Map<String, String>) {
        val generation = connectionGeneration
        val target = server ?: return
        questions.remove(request.chat)
        forgetQuestion(request)
        scope.launch {
            runCatching {
                val body = JSONObject().put("id", request.id).put("answers", JSONObject(answers))
                onConnection(target, generation) { it.post("/api/answer", body) }
            }.onFailure { actionFailed(generation, it) }
        }
    }

    /** The turn that just ended in the background: its next-step card, for the badge (AgentStatus). */
    private fun loadNextStep(chat: String) {
        val generation = connectionGeneration
        val target = server ?: return
        scope.launch {
            val (list, first) = if (chat == current) items.toList() to firstItem else runCatching {
                val page = onConnection(target, generation) { it.get("/api/chats/$chat?limit=20") }
                val array = page.optJSONArray("items")
                (0 until (array?.length() ?: 0)).map { Item.from(array!!.getJSONObject(it)) } to page.optInt("first", 0)
            }.getOrNull() ?: return@launch
            if (generation == connectionGeneration) AgentStatus.nextStep(context, chat, WrapUp.live(list, first))
        }
    }

    /**
     * Closes a chat's next-step card without a reply (#869): nothing reaches the model. index is
     * the wrap_up row as the server counts it. The open chat shows it closed at once; the server's
     * item event confirms it, here and on the other devices.
     */
    fun dismissNextStep(chat: String, index: Int) {
        if (index < 0) return
        val generation = connectionGeneration
        val target = server ?: return
        if (chat == current) {
            val local = index - firstItem
            if (local in items.indices) items[local] = items[local].copy(dismissed = true)
        }
        val body = JSONObject().put("chat", chat).put("index", index)
        scope.launch {
            runCatching { onConnection(target, generation) { it.post("/api/next-step/dismiss", body) } }.onFailure { actionFailed(generation, it) }
        }
    }

    /** A reply from the badge's next-step card, to its chat whichever is on screen. */
    fun reply(chat: String, text: String) {
        if (chat == current) return send(text)
        val generation = connectionGeneration
        val target = server ?: return
        val body = JSONObject().put("chat", chat).put("text", text).put("mode", "send")
            .put("workspace", chats.firstOrNull { it.id == chat }?.workspace.orEmpty())
        scope.launch {
            runCatching { onConnection(target, generation) { it.post("/api/send", body) } }.onFailure { actionFailed(generation, it) }
        }
    }

    /** files: the texts the user changed in the review, by path; denied: the files refused; note: to the model (agent.ApprovalAnswer). */
    fun answer(approval: Approval, allow: Boolean, files: Map<String, String> = emptyMap(), denied: List<String> = emptyList(), note: String = "") {
        val generation = connectionGeneration
        val target = server ?: return
        approvals.remove(approval.chat)
        val body = JSONObject().put("id", approval.id).put("allow", allow)
        if (files.isNotEmpty()) body.put("files", JSONObject(files))
        if (denied.isNotEmpty()) body.put("denied", JSONArray(denied))
        if (note.isNotBlank()) body.put("note", note.trim())
        scope.launch {
            runCatching {
                onConnection(target, generation) { it.post("/api/approve", body) }
            }.onFailure { actionFailed(generation, it) }
        }
    }

    /** The files of an edit waiting for approval, to review it (#690). */
    suspend fun review(approval: Approval): List<ReviewFile> {
        val generation = connectionGeneration
        val target = server ?: error("Connect first.")
        val reply = onConnection(target, generation) { it.get("/api/review?id=" + java.net.URLEncoder.encode(approval.id, "UTF-8")) }
        val array = reply.optJSONArray("files") ?: return emptyList()
        return (0 until array.length()).map { ReviewFile.from(array.getJSONObject(it)) }
    }
}
