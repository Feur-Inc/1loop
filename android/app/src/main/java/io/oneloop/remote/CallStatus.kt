// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import java.util.Locale

/** How long a call took, in the desktop's words (transcript.go, elapsed). */
fun elapsed(ms: Long) = when {
    ms < 1000 -> "$ms ms"
    ms < 60000 -> String.format(Locale.ROOT, "%.1f s", ms / 1000.0).replace(".0 s", " s")
    else -> "${ms / 60000}m ${(ms / 1000 % 60).toString().padStart(2, '0')}s"
}

/** A call's time at [now]: so far, in whole seconds, while it runs, then in all. Empty when there is none to tell. */
fun callTime(item: Item, now: Long): String = when {
    item.state == "running" -> (now - item.started).let { ran -> if (item.started <= 0 || ran < 1000) "" else elapsed(ran - ran % 1000) }
    item.state != "pending" && item.millis > 0 -> elapsed(item.millis)
    else -> ""
}

/** The line under a call's name: how far it has got, the size of its change, its time. */
@Composable
fun CallStatus(item: Item) {
    val running = item.state == "running" && item.started > 0
    var now by remember(item.started) { mutableLongStateOf(System.currentTimeMillis()) }
    LaunchedEffect(item.started, running) {
        while (running) {
            delay(1000 - (now - item.started).coerceAtLeast(0) % 1000)
            now = System.currentTimeMillis()
        }
    }
    val (status, color) = when {
        item.state == "pending" -> "Awaiting your approval" to Palette.amber
        item.state == "running" -> "Running…" to Palette.amber
        item.failed == "Stopped" -> "Stopped before it finished" to Palette.muted
        item.failed.isNotEmpty() -> item.meta.ifEmpty { "Failed" } to Palette.danger
        item.tool == "shell" -> "Exit 0" to Palette.added
        else -> "Done" to Palette.added
    }
    val time = callTime(item, now)
    Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        Text(status, style = Type.small.copy(color = color))
        if (item.diff.isNotEmpty() && item.failed.isEmpty() && item.meta.isNotEmpty()) Text(item.meta, style = Type.small.copy(color = Palette.added))
        if (time.isNotEmpty()) Text(time, style = Type.small)
    }
}
