// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import org.json.JSONObject

// Install Chromium and Install Claude Code on a server without them (the
// slim Docker image, issue #406): the server downloads them into its data
// folder (internal/server/install.go); this follows the install in
// /api/state. Shown only for what the server says it lacks.

// app.extensionsCall is the target's plain GET/POST, whatever the route.
private class ServerInstallItem(val what: String, val field: String, val title: String, val button: String, val detail: String)

private val serverInstallItems = listOf(
    ServerInstallItem("chromium", "browser", "Chromium", "Install Chromium",
        "For the agent's browser. About 200 MB."),
    ServerInstallItem("claude-code", "claudeCode", "Claude Code", "Install Claude Code",
        "For Claude Code connections."),
)

/** Whether the server says it lacks a program 1loop can install there. */
internal fun serverLacksPrograms(state: JSONObject) = serverInstallItems.any { state.has(it.field) && !state.optBoolean(it.field) }

@Composable
fun ColumnScope.ServerInstallSection(app: RemoteApp) {
    val scope = rememberCoroutineScope()
    var state by remember(app.server) { mutableStateOf<JSONObject?>(null) }
    var failure by remember(app.server) { mutableStateOf<String?>(null) }
    var poke by remember { mutableIntStateOf(0) }
    LaunchedEffect(app.server, poke) {
        while (true) {
            state = try { app.extensionsCall("/api/state") } catch (cancelled: CancellationException) { throw cancelled } catch (_: Exception) { null }
            val installs = state?.optJSONObject("installs")
            val running = serverInstallItems.any { installs?.optJSONObject(it.what)?.optBoolean("running") == true }
            state?.let { app.serverInstalls = running || serverLacksPrograms(it) } // nothing left to install: the section goes
            if (!running) break
            delay(1000)
        }
    }
    SettingHead()
    val current = state ?: return
    val installs = current.optJSONObject("installs")
    for (item in serverInstallItems) {
        val job = installs?.optJSONObject(item.what)
        val running = job?.optBoolean("running") == true
        if (!running && (!current.has(item.field) || current.optBoolean(item.field))) continue
        Text(item.title, style = Type.body)
        Text(item.detail, style = Type.small)
        val error = job?.optString("error").orEmpty()
        Pill(
            if (running) "Installing…" else if (error.isNotEmpty()) "Try again" else item.button,
            primary = true, enabled = app.connected && !running,
        ) {
            scope.launch {
                failure = try { app.extensionsCall("/api/install/" + item.what, JSONObject()); null }
                catch (cancelled: CancellationException) { throw cancelled }
                catch (problem: Exception) { problem.message ?: "The server could not start the install." }
                poke++
            }
        }
        when {
            running -> Text(job?.optString("text").orEmpty(), style = Type.small)
            error.isNotEmpty() -> Text("The install failed: $error", style = Type.small.copy(color = Palette.danger))
        }
    }
    failure?.let { Text(it, style = Type.small.copy(color = Palette.danger)) }
}
