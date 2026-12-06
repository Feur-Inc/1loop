// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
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
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import org.json.JSONArray
import org.json.JSONObject

@Composable
fun GitServersSection(app: RemoteApp) {
    val scope = rememberCoroutineScope()
    var state by remember(app.server) { mutableStateOf<JSONObject?>(null) }
    var problem by remember(app.server) { mutableStateOf<String?>(null) }
    var notice by remember(app.server) { mutableStateOf<String?>(null) }
    var busy by remember(app.server) { mutableStateOf(false) }

    var adding by remember(app.server) { mutableStateOf(false) }
    var name by remember(app.server) { mutableStateOf("") }
    var kind by remember(app.server) { mutableStateOf("gitea") }
    var url by remember(app.server) { mutableStateOf("") }
    var auth by remember(app.server) { mutableStateOf("token") }
    var username by remember(app.server) { mutableStateOf("") }
    var token by remember(app.server) { mutableStateOf("") }

    suspend fun refresh() {
        try {
            state = app.extensionsCall("/api/git/servers")
            problem = null
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (failure: Exception) {
            problem = failure.message ?: "Could not read Git servers."
        }
    }

    fun post(action: String, body: JSONObject = JSONObject(), onDone: (JSONObject) -> Unit = {}) {
        busy = true
        scope.launch {
            try {
                val res = app.extensionsCall("/api/git/servers/$action", body)
                if (action != "test") state = res
                problem = null
                onDone(res)
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (failure: Exception) {
                problem = failure.message ?: "Could not update Git servers."
            } finally {
                busy = false
            }
        }
    }

    LaunchedEffect(app.server) { refresh() }

    Text("Git servers", style = Type.title)
    Text("Connect Gitea, Forgejo, GitLab, GitHub Enterprise, or local/custom Git servers. The unified git_forge tool is exposed only while enabled with at least one active server.", style = Type.small)
    problem?.let { Text(it, style = Type.small.copy(color = Palette.danger)) }
    notice?.let { Text(it, style = Type.small) }

    val view = state
    if (view == null) {
        Pill("Refresh Git servers", enabled = app.connected && !busy) { scope.launch { refresh() } }
        return
    }

    val enabled = view.optBoolean("enabled")
    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
        Pill(if (enabled) "Tool enabled" else "Tool disabled", primary = enabled, enabled = app.connected && !busy) {
            post("enable", JSONObject().put("enabled", !enabled))
        }
        Pill(if (adding) "Cancel" else "Add server", enabled = app.connected && !busy) {
            adding = !adding
            notice = null
        }
    }

    if (adding) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .border(1.dp, Palette.borderSoft, RoundedCornerShape(12.dp))
                .padding(12.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Text("New Git server", style = Type.body)
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                for ((k, label) in listOf("gitea" to "Gitea", "gitlab" to "GitLab", "github" to "GitHub", "git" to "Git")) {
                    Pill(label, primary = kind == k, enabled = !busy) { kind = k }
                }
            }
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                for ((a, label) in listOf("token" to "Token", "basic" to "User+Pass", "none" to "None")) {
                    Pill(label, primary = auth == a, enabled = !busy) { auth = a }
                }
            }
            Text("Name", style = Type.small)
            BasicTextField(
                value = name,
                onValueChange = { name = it },
                textStyle = Type.body,
                singleLine = true,
                modifier = Modifier.fillMaxWidth().border(1.dp, Palette.borderSoft, RoundedCornerShape(8.dp)).padding(8.dp),
            )
            Text("Server URL or local path", style = Type.small)
            BasicTextField(
                value = url,
                onValueChange = { url = it },
                textStyle = Type.body,
                singleLine = true,
                modifier = Modifier.fillMaxWidth().border(1.dp, Palette.borderSoft, RoundedCornerShape(8.dp)).padding(8.dp),
            )
            if (auth != "none") {
                Text("Username (optional for token)", style = Type.small)
                BasicTextField(
                    value = username,
                    onValueChange = { username = it },
                    textStyle = Type.body,
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth().border(1.dp, Palette.borderSoft, RoundedCornerShape(8.dp)).padding(8.dp),
                )
                Text("API token / password", style = Type.small)
                BasicTextField(
                    value = token,
                    onValueChange = { token = it },
                    textStyle = Type.body,
                    singleLine = true,
                    visualTransformation = PasswordVisualTransformation(),
                    modifier = Modifier.fillMaxWidth().border(1.dp, Palette.borderSoft, RoundedCornerShape(8.dp)).padding(8.dp),
                )
            }
            Pill("Save server", primary = true, enabled = app.connected && !busy) {
                post("save", JSONObject()
                    .put("name", name.trim())
                    .put("kind", kind)
                    .put("url", url.trim())
                    .put("auth", auth)
                    .put("username", username.trim())
                    .put("token", token.trim())
                    .put("enabled", true)) {
                    adding = false
                    name = ""; url = ""; username = ""; token = ""
                    notice = "Saved."
                }
            }
        }
    }

    val servers = view.optJSONArray("servers") ?: JSONArray()
    if (servers.length() == 0) {
        Text("No custom Git servers configured.", style = Type.small)
    }
    for (i in 0 until servers.length()) {
        val srv = servers.optJSONObject(i) ?: continue
        val id = srv.optString("id")
        val srvEnabled = srv.optBoolean("enabled")
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .border(1.dp, Palette.borderSoft, RoundedCornerShape(12.dp))
                .padding(10.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Text(srv.optString("name"), style = Type.body)
            Text("${srv.optString("kind")} · ${srv.optString("url")} · ${srv.optString("auth")}", style = Type.small)
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Pill(if (srvEnabled) "On" else "Off", primary = srvEnabled, enabled = app.connected && !busy) {
                    post("toggle", JSONObject().put("id", id).put("enabled", !srvEnabled))
                }
                Pill("Test", enabled = app.connected && !busy) {
                    post("test", JSONObject().put("id", id)) { res ->
                        notice = res.optString("detail").ifEmpty { "Connection OK." }
                    }
                }
                Pill("Remove", enabled = app.connected && !busy) {
                    post("delete", JSONObject().put("id", id))
                }
            }
        }
    }
}
