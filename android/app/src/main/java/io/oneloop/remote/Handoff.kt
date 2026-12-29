// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import org.json.JSONObject

// The handoff dialog (the desktop's handoff.go): the first message after a
// change of provider, account or model asks how the new model receives the
// conversation. The plan and its rules come from the server.

private class Summarizer(val id: String, val name: String, val account: String, val left: String, val cached: Boolean, val window: Int, val note: String, val problem: String)
private class Level(val id: String, val name: String, val description: String, val tokens: Int)

/** A model with its account, which says more than the CLI its name ends with (agent.ModelOnAccount). */
internal fun modelOnAccount(model: String, account: String) =
    if (account.isEmpty()) model else model.removeSuffix(" · Claude Code").removeSuffix(" · Antigravity") + " · " + account

@Composable
fun HandoffDialog(ask: RemoteApp.HandoffAsk) {
    val plan = ask.plan
    val summarizers = remember(plan) {
        plan.optJSONArray("summarizers").let { a -> (0 until (a?.length() ?: 0)).map { a!!.getJSONObject(it) } }
            .map { Summarizer(it.optString("id"), it.optString("model").ifEmpty { it.optString("name") }, it.optString("account"), it.optString("left"), it.optBoolean("cached"), it.optInt("window"), it.optString("note"), it.optString("problem")) }
    }
    val levels = remember(plan) {
        plan.optJSONArray("levels").let { a -> (0 until (a?.length() ?: 0)).map { a!!.getJSONObject(it) } }
            .map { Level(it.optString("id"), it.optString("name"), it.optString("description"), it.optInt("tokens")) }
    }
    val recommended = plan.optJSONObject("recommended") ?: JSONObject()
    var mode by remember(plan) { mutableStateOf(recommended.optString("mode", "summary")) }
    var by by remember(plan) { mutableStateOf(recommended.optString("summarizer").ifEmpty { "previous" }) }
    var level by remember(plan) { mutableStateOf(recommended.optString("level").ifEmpty { "no_outputs" }) }
    val toAccount = plan.optString("toAccount")
    val from = modelOnAccount(plan.optString("from"), plan.optString("fromAccount"))
    val to = modelOnAccount(plan.optString("to"), toAccount)
    val sameModel = toAccount.isNotEmpty() && plan.optString("from").equals(plan.optString("to"), ignoreCase = true) && plan.optString("fromAccount") != toAccount
    val who = if (sameModel) toAccount else to
    val chosen = summarizers.firstOrNull { it.id == by }
    // The server's rules (HandoffPlan.Problem): what cannot be chosen.
    val problem = when {
        mode == "as_is" -> plan.optString("asIsProblem")
        chosen == null -> "Choose who summarizes."
        chosen.problem.isNotEmpty() -> chosen.problem
        chosen.cached -> ""
        else -> levels.firstOrNull { it.id == level }?.let { l ->
            if (chosen.window > 0 && l.tokens <= chosen.window * 8 / 10) "" else "${modelOnAccount(chosen.name, chosen.account)} cannot read ~${tokens(l.tokens)} tokens: its window is ${tokens(chosen.window)}."
        } ?: "Choose a level."
    }
    GlassBackdrop()
    AlertDialog(
        onDismissRequest = ask.cancel,
        containerColor = GlassSurface, modifier = GlassDialogEdge,
        title = { Text(if (sameModel) "Continue on $toAccount" else "Continue with $to", style = Type.title) },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                val gone = summarizers.none { it.id == "previous" && it.problem.isEmpty() } // also when another account's stands for it in the list
                Side("Until now", from, plan.optString("fromLeft"), if (gone) "Not available now" else "Has the conversation")
                Side("From now on", to, plan.optString("toLeft"), if (plan.optBoolean("resumes")) "Has read the start of it" else "Has not read it yet")
                Text((if (sameModel) "Same model, another account. " else "") + "Choose what $who gets of this conversation.", style = Type.small)
                val best = if (plan.optString("reason").isEmpty()) "" else recommended.optString("mode") // without a reason, nothing works now
                ChoiceCard(mode == "as_is", multi = false, onClick = { mode = "as_is" }) {
                    Heading("Everything", best == "as_is")
                    Text(plan.optString(if (best == "as_is") "reason" else "asIsNote"), style = Type.small)
                }
                ChoiceCard(mode == "summary", multi = false, onClick = { mode = "summary" }) {
                    Heading("A summary", best == "summary")
                    Text("Much less to read. Your latest messages stay word for word, and it can look up the rest.", style = Type.small)
                    if (best == "summary") Text(plan.optString("reason"), style = Type.small)
                }
                if (mode == "summary") {
                    Text("Written by", style = Type.body.copy(fontWeight = FontWeight.Medium))
                    summarizers.forEach { s ->
                        ChoiceCard(by == s.id, multi = false, onClick = { by = s.id }) {
                            Text(modelOnAccount(s.name, s.account), style = Type.body)
                            val state = when { s.problem.isNotEmpty() -> "Not available: ${s.problem}"; s.cached -> "Already has the conversation"; else -> "Has to read it first" }
                            Text(if (s.left.isNotEmpty() && s.problem.isEmpty()) "$state · ${s.left}" else state, style = Type.small)
                        }
                    }
                    if (chosen != null && !chosen.cached && chosen.problem.isEmpty()) {
                        Text("What it reads", style = Type.body.copy(fontWeight = FontWeight.Medium))
                        levels.forEach { l ->
                            ChoiceCard(level == l.id, multi = false, onClick = { level = l.id }) {
                                Text("${l.name} · ~${tokens(l.tokens)} tokens", style = Type.body)
                                Text(l.description, style = Type.small)
                            }
                        }
                    }
                }
                if (problem.isNotEmpty()) Text(problem, style = Type.small.copy(color = Palette.danger))
            }
        },
        confirmButton = {
            Pill("Continue", primary = true, enabled = problem.isEmpty()) {
                val choice = JSONObject().put("mode", mode).put("target", plan.optJSONObject("target"))
                if (mode == "summary") choice.put("summarizer", by).put("level", level)
                ask.choose(choice)
            }
        },
        dismissButton = { Pill("Cancel", onClick = ask.cancel) },
    )
}

/** One end of the handoff: the model, its account and what is left on it. */
@Composable
private fun Side(label: String, name: String, left: String, state: String) {
    Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Text(name, style = Type.body.copy(fontWeight = FontWeight.Medium))
        Text(listOf(label, state, left).filter { it.isNotEmpty() }.joinToString(" · "), style = Type.small)
    }
}

@Composable
private fun Heading(title: String, recommended: Boolean) {
    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
        Text(title, style = Type.body)
        if (recommended) Tag("Recommended", Palette.amber, Palette.amber.copy(alpha = 0.14f))
    }
}
