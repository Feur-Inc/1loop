// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

// A question call in the tool sheet (request_user_input, Claude Code's
// AskUserQuestion): the questions as the user saw them, the options picked
// marked and their own words, as the server read them (agent.AskedQuestions),
// instead of the call's JSON.

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import org.json.JSONArray

data class AskedOption(val label: String, val description: String)

data class AskedQuestion(
    val header: String, val question: String, val options: List<AskedOption>, val multiSelect: Boolean,
    val answered: Boolean, val picked: List<String>, val own: String,
) {
    companion object {
        /** The "questions" of a tool row, as the server sends them; none for another call. */
        fun list(array: JSONArray?): List<AskedQuestion> = if (array == null) emptyList() else List(array.length()) { i ->
            val o = array.getJSONObject(i)
            val options = o.optJSONArray("options")
            val picked = o.optJSONArray("picked")
            AskedQuestion(
                o.optString("header"), o.optString("question"),
                if (options == null) emptyList() else List(options.length()) { options.getJSONObject(it).let { option -> AskedOption(option.optString("label"), option.optString("description")) } },
                o.optBoolean("multiSelect"), o.optBoolean("answered"),
                if (picked == null) emptyList() else List(picked.length()) { picked.optString(it) },
                o.optString("own"),
            )
        }
    }
}

/** What came of a question, in a few words, and its colour. */
fun askedStatus(question: AskedQuestion, running: Boolean) = when {
    !question.answered && running -> "Waiting for the answer"
    !question.answered -> "Not answered"
    question.picked.isEmpty() && question.own.isNotEmpty() -> "Answered in their own words"
    else -> "Answered"
}

@Composable
fun QuestionsPreview(questions: List<AskedQuestion>, running: Boolean) {
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Text(if (questions.size > 1) "${questions.size} QUESTIONS" else "QUESTIONS", style = Type.caption.copy(fontWeight = FontWeight.SemiBold))
        questions.forEachIndexed { i, question -> AskedQuestionCard(question, i, questions.size, running) }
    }
}

@Composable
private fun AskedQuestionCard(question: AskedQuestion, index: Int, count: Int, running: Boolean) {
    Column(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(Palette.code).border(1.dp, Palette.border, RoundedCornerShape(12.dp)).padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            if (question.header.isNotEmpty()) Text(question.header, style = Type.caption.copy(color = Palette.muted), modifier = Modifier.clip(RoundedCornerShape(6.dp)).background(Palette.selected).padding(horizontal = 6.dp, vertical = 2.dp))
            if (count > 1) Text("${index + 1} of $count", style = Type.caption.copy(color = Palette.muted))
            if (question.multiSelect) Text("· several allowed", style = Type.caption)
        }
        Text(question.question, style = Type.body.copy(fontWeight = FontWeight.SemiBold, fontSize = 15.sp))
        val status = askedStatus(question, running)
        Text(status, style = Type.caption.copy(color = when (status) { "Waiting for the answer" -> Palette.amber; "Not answered" -> Palette.muted; else -> Palette.added }))
        for (option in question.options) {
            val picked = option.label in question.picked
            val (shown, recommended) = recommendedLabel(option.label)
            Row(verticalAlignment = Alignment.Top) {
                val shape = if (question.multiSelect) RoundedCornerShape(4.dp) else CircleShape
                Box(
                    Modifier.padding(top = 3.dp).size(16.dp).clip(shape).background(if (picked) Palette.amber else Palette.code).border(1.5.dp, if (picked) Palette.amber else Palette.border, shape),
                    contentAlignment = Alignment.Center,
                ) { if (picked) Icon(Icons.check, null, tint = Palette.background, modifier = Modifier.size(12.dp)) }
                Spacer(Modifier.width(10.dp))
                Column(Modifier.weight(1f)) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(shown, style = if (picked) Type.body.copy(fontWeight = FontWeight.SemiBold, fontSize = 14.sp) else Type.body.copy(color = Palette.muted, fontSize = 14.sp), modifier = Modifier.weight(1f, fill = false))
                        if (recommended) Text("Recommended", style = Type.caption.copy(color = Palette.amber), modifier = Modifier.padding(start = 6.dp).clip(RoundedCornerShape(6.dp)).background(Palette.amber.copy(alpha = 0.14f)).padding(horizontal = 6.dp, vertical = 1.dp))
                    }
                    if (option.description.isNotEmpty()) Text(option.description, style = Type.small.copy(color = Palette.faint))
                }
            }
        }
        if (question.own.isNotEmpty()) Row(
            Modifier.fillMaxWidth().clip(RoundedCornerShape(8.dp)).background(Palette.amber.copy(alpha = 0.08f)).border(1.dp, Palette.amber.copy(alpha = 0.35f), RoundedCornerShape(8.dp)).padding(9.dp),
        ) {
            Icon(Icons.pencil, null, tint = Palette.amber, modifier = Modifier.padding(top = 2.dp).size(14.dp))
            Spacer(Modifier.width(8.dp))
            Column {
                Text("Their answer", style = Type.caption.copy(color = Palette.muted))
                Text(question.own, style = Type.body.copy(fontSize = 14.sp))
            }
        }
    }
}
