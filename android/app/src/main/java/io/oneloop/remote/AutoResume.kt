// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import org.json.JSONArray
import org.json.JSONObject

// Automatic resumption (the desktop's auto_resume.go): what a chat does at a
// usage limit, from the top at each one: the user's other accounts, then
// other models, then a wait.

internal enum class ResumeAccounts(val label: String) { Off("Off"), Order("In order"), Share("Share the work") }

/** The setting as this screen edits it. */
internal data class ResumeDraft(
    val enabled: Boolean = true,
    val accounts: ResumeAccounts = ResumeAccounts.Off,
    val used: List<String> = emptyList(), // accounts that take part, the preferred one first
    val early: Int = 0,
    val models: List<JSONObject> = emptyList(),
    val patience: Int = 0,
    val back: Boolean = true,
    val waits: Boolean = true,
    val maxWait: Int = 0,
    val waitFirst: Boolean = false, // an older server follows the steps in their order
) {
    /** What the server is sent; an older one reads only the steps. */
    fun policy(): JSONObject {
        val steps = JSONArray()
        if (waits && waitFirst) steps.put(JSONObject().put("action", "wait"))
        models.forEach { steps.put(it) }
        if (waits && !waitFirst) steps.put(JSONObject().put("action", "wait"))
        val plan = JSONObject()
        if (accounts != ResumeAccounts.Off) plan.put("accounts", JSONArray(used))
        if (accounts == ResumeAccounts.Share) plan.put("share", true)
        if (early > 0) plan.put("early", early)
        if (patience > 0) plan.put("patience", patience)
        if (maxWait > 0) plan.put("maxWait", maxWait)
        if (!back) plan.put("stay", true)
        return JSONObject().put("enabled", enabled).put("steps", steps).put("plan", plan)
    }

    /** Without the accounts that are gone, which this screen cannot show. */
    fun among(offered: List<String>) = if (offered.size < 2 || offered.containsAll(used)) this else copy(used = used.filter { it in offered })

    fun problem(): String? = when {
        accounts != ResumeAccounts.Off && used.size < 2 -> "Turn on at least two accounts, or choose Off."
        enabled && accounts == ResumeAccounts.Off && models.isEmpty() && !waits -> "Choose at least one thing to do: another account, another model, or waiting."
        else -> null
    }

    companion object {
        fun of(policy: JSONObject?): ResumeDraft {
            if (policy == null) return ResumeDraft()
            val steps = policy.optJSONArray("steps") ?: JSONArray()
            val all = (0 until steps.length()).map { steps.getJSONObject(it) }
            val plan = policy.optJSONObject("plan") ?: JSONObject()
            val ids = plan.optJSONArray("accounts") ?: JSONArray()
            val used = (0 until ids.length()).map { ids.getString(it) }
            return ResumeDraft(
                enabled = policy.optBoolean("enabled"),
                accounts = when { used.size < 2 -> ResumeAccounts.Off; plan.optBoolean("share") -> ResumeAccounts.Share; else -> ResumeAccounts.Order },
                used = used,
                early = plan.optInt("early"),
                models = all.filter { it.optString("action") == "switch" }.distinctBy { it.toString() }.map { JSONObject(it.toString()) },
                patience = plan.optInt("patience"),
                back = !plan.optBoolean("stay"),
                waits = all.any { it.optString("action") == "wait" },
                maxWait = plan.optInt("maxWait"),
                waitFirst = !policy.has("plan") && all.firstOrNull()?.optString("action") == "wait",
            )
        }
    }
}

/** The accounts that can take over from another: the same provider offers the same model on both. */
internal fun interchangeable(accounts: List<Account>, models: List<Pair<String, String>>): List<Account> {
    val provider = accounts.associate { it.id to it.provider }
    val shared = models.filter { (account, model) -> model.isNotEmpty() && model != "default" && account in provider }
        .groupBy { (account, model) -> provider[account] to model }.values
        .map { offers -> offers.map { it.first }.toSet() }.filter { it.size > 1 }.flatten().toSet()
    return accounts.filter { it.id in shared }
}

internal fun spanText(minutes: Int): String = when {
    minutes % 1440 == 0 && minutes > 1440 -> "${minutes / 1440} days"
    minutes % 1440 == 0 -> "1 day"
    minutes % 60 == 0 -> "${minutes / 60} h"
    else -> "$minutes min"
}

private fun <T> List<T>.swapped(a: Int, b: Int) = toMutableList().also { val kept = it[a]; it[a] = it[b]; it[b] = kept }

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun NumberPills(values: List<Int>, value: Int, name: (Int) -> String, extra: @Composable () -> Unit = {}, onPick: (Int) -> Unit) {
    FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        (values + value).distinct().sorted().forEach { n -> Pill(name(n), primary = n == value) { onPick(n) } }
        extra()
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun AutoResumeSection(app: RemoteApp) {
    val scope = rememberCoroutineScope()
    val saved = app.defaultAutoResume
    var draft by remember(app.server, saved?.toString()) { mutableStateOf(ResumeDraft.of(saved).let { if (saved == null) it.copy(enabled = false) else it }) }
    var expanded by remember { mutableStateOf(false) }
    var search by remember { mutableStateOf("") }
    var saving by remember { mutableStateOf(false) }
    var notice by remember { mutableStateOf<String?>(null) }
    val offered = interchangeable(app.accounts, app.models.map { it.account to it.id })
    LaunchedEffect(offered.map { it.id }, draft.used) { draft = draft.among(offered.map { it.id }) }
    val heading = Type.body.copy(fontWeight = FontWeight.Medium)
    val block = Modifier.fillMaxWidth().background(Palette.surface, RoundedCornerShape(10.dp)).padding(12.dp)

    Text("Automatic resumption", style = Type.title)
    Text("At a usage limit, 1loop goes down this list, from the top each time, for every conversation. Stop ends a wait.", style = Type.small)
    Row(verticalAlignment = Alignment.CenterVertically) {
        Text("Enabled", style = Type.body, modifier = Modifier.weight(1f))
        Toggle(draft.enabled, enabled = app.connected) { draft = draft.copy(enabled = it) }
    }

    Text("1. Another account", style = heading)
    when {
        !app.resumePlan -> Text("Update 1loop on ${app.server?.name ?: "this server"} to choose its accounts and waits here.", style = Type.small)
        offered.size < 2 -> Text("Connect a second account of the same provider, such as two Claude accounts, to use this.", style = Type.small)
        else -> {
            Text("Same model and same reasoning, on another of your accounts.", style = Type.small)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                ResumeAccounts.entries.forEach { mode ->
                    Pill(mode.label, primary = draft.accounts == mode) {
                        draft = draft.copy(accounts = mode, used = if (draft.used.size < 2) offered.map { it.id } else draft.used)
                    }
                }
            }
            if (draft.accounts != ResumeAccounts.Off) {
                val used = draft.used.mapNotNull { id -> offered.firstOrNull { it.id == id } }
                (used + offered.filter { it.id !in draft.used }).forEach { account ->
                    val at = draft.used.indexOf(account.id)
                    Column(block, verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Column(Modifier.weight(1f)) {
                                Text(if (at >= 0 && draft.accounts == ResumeAccounts.Order) "${at + 1}. ${account.name}" else account.name, style = Type.body)
                                val windows = app.limits[account.id]?.windows.orEmpty()
                                val tight = windows.sortedBy { it.left }.take(2)
                                val left = windows.filter { it in tight }.joinToString("") { " · ${it.label} ${it.left.toInt()} % left" }
                                Text(account.kind + left, style = Type.small)
                            }
                            Toggle(at >= 0, enabled = true) { on -> draft = draft.copy(used = if (on) draft.used + account.id else draft.used - account.id) }
                        }
                        if (at >= 0 && draft.accounts == ResumeAccounts.Order && draft.used.size > 1) {
                            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                Pill("Up", enabled = at > 0) { draft = draft.copy(used = draft.used.swapped(at, at - 1)) }
                                Pill("Down", enabled = at + 1 < draft.used.size) { draft = draft.copy(used = draft.used.swapped(at, at + 1)) }
                            }
                        }
                    }
                }
                Text("Change account, between two messages", style = Type.small)
                NumberPills(listOf(0, 5, 10, 20, 30), draft.early, { if (it == 0) "When it is empty" else "At $it % left" }) { draft = draft.copy(early = it) }
            }
        }
    }

    Text("2. Another model", style = heading)
    Text("When none of your accounts has usage left for yours.", style = Type.small)
    draft.models.forEachIndexed { index, step ->
        val choice = app.models.firstOrNull { it.account == step.optString("connectionId") && it.id == step.optString("model") }
        val set = { key: String, value: String -> draft = draft.copy(models = draft.models.mapIndexed { i, old -> if (i == index) JSONObject(old.toString()).put(key, value) else old }) }
        Column(block, verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("${index + 1}. " + (choice?.let { "${it.name} · ${it.detail}" } ?: step.optString("model")), style = Type.body)
            if (choice != null && choice.efforts.isNotEmpty()) {
                Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Pill("Default", step.optString("effort").isEmpty()) { set("effort", "") }
                    choice.efforts.forEach { effort -> Pill(effort.label, step.optString("effort") == effort.value) { set("effort", effort.value) } }
                }
            }
            Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Pill("Send as is", step.optString("handoff", "as_is") == "as_is") { set("handoff", "as_is") }
                Pill("Summarize", step.optString("handoff") == "summary") {
                    draft = draft.copy(models = draft.models.mapIndexed { i, old -> if (i == index) JSONObject(old.toString()).put("handoff", "summary").put("level", "everything") else old })
                }
            }
            if (step.optString("handoff") == "summary") {
                Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    for ((id, label) in listOf("everything" to "Everything", "no_outputs" to "No tool outputs", "messages" to "Messages", "recent" to "Recent")) {
                        Pill(label, step.optString("level") == id) { set("level", id) }
                    }
                }
            }
            Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Pill("Up", enabled = index > 0) { draft = draft.copy(models = draft.models.swapped(index, index - 1)) }
                Pill("Down", enabled = index + 1 < draft.models.size) { draft = draft.copy(models = draft.models.swapped(index, index + 1)) }
                Pill("Remove") { draft = draft.copy(models = draft.models.filterIndexed { i, _ -> i != index }) }
            }
        }
    }
    Box {
        Pill("Add a model", enabled = draft.models.size < 16 && app.models.any { it.id.isNotEmpty() }) { expanded = true }
        if (expanded) GlassMenuOpen()
        DropdownMenu(expanded = expanded, onDismissRequest = { expanded = false }, containerColor = Color.Transparent, modifier = Modifier.glassMenu(Palette.popover), border = GlassEdge, shape = GlassMenuShape) {
            Field(search, { search = it }, "Search models…", KeyboardType.Text, Modifier.width(260.dp))
            app.models.filter { it.id.isNotEmpty() && "${it.name} ${it.detail}".contains(search.trim(), ignoreCase = true) }.take(80).forEach { model ->
                DropdownMenuItem(text = { Text("${model.name} · ${model.detail}") }, onClick = {
                    draft = draft.copy(models = draft.models + JSONObject().put("action", "switch").put("connectionId", model.account).put("model", model.id).put("handoff", "as_is"))
                    expanded = false; search = ""
                })
            }
        }
    }
    if (draft.models.isNotEmpty() && app.resumePlan) {
        Text("Change model", style = Type.small)
        NumberPills(listOf(0, 15, 60, 180, 300, 1440), draft.patience, { if (it == 0) "At once" else "Over ${spanText(it)} to wait" }) { draft = draft.copy(patience = it) }
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text("Go back to my model as soon as it has usage again", style = Type.body, modifier = Modifier.weight(1f))
            Toggle(draft.back, enabled = true) { draft = draft.copy(back = it) }
        }
    }

    Text("3. Wait for the reset", style = heading)
    Text("Every time, even the hundredth: the first account back goes on.", style = Type.small)
    if (app.resumePlan) {
        NumberPills(listOf(0, 60, 300, 1440), if (draft.waits) draft.maxWait else Int.MAX_VALUE, { if (it == Int.MAX_VALUE) "Never" else if (it == 0) "Always" else "Up to ${spanText(it)}" },
            extra = { if (draft.waits) Pill("Never") { draft = draft.copy(waits = false) } }) { if (it != Int.MAX_VALUE) draft = draft.copy(waits = true, maxWait = it) }
    } else {
        FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Pill("Wait", primary = draft.waits) { draft = draft.copy(waits = true) }
            Pill("Never", primary = !draft.waits) { draft = draft.copy(waits = false) }
        }
    }

    Pill(if (saving) "Saving…" else "Save", primary = true, enabled = app.connected && !saving) {
        notice = draft.problem()
        if (notice == null) {
            saving = true
            scope.launch {
                try { app.saveAutoResume(draft.policy()); notice = "Saved" }
                catch (cancelled: CancellationException) { throw cancelled }
                catch (failure: Exception) { notice = failure.message ?: "Could not save the setting." }
                finally { saving = false }
            }
        }
    }
    notice?.let { Text(it, style = Type.small) }
}
