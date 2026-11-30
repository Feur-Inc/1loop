// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import kotlinx.coroutines.delay

// A usage limit wait's note counts its time down, as on the desktop
// (agent.LiveNoteText): "Waiting 2 h 21 min 05 s before continuing.", then
// "Usage came back at 21:40." once it is over.

private val limitWait = Regex("""Waiting (.+) before continuing\.$""")

/** The time left, to the second: 45 s, 12 min 05 s, 2 h 21 min 05 s (agent.Countdown). */
fun countdown(leftMillis: Long): String {
    val seconds = ((leftMillis + 999) / 1000).coerceAtLeast(0)
    return when {
        seconds < 60 -> "$seconds s"
        seconds < 3600 -> "%d min %02d s".format(seconds / 60, seconds % 60)
        else -> "%d h %02d min %02d s".format(seconds / 3600, seconds % 3600 / 60, seconds % 60)
    }
}

/** What a note says at [now]: other notes say their text. */
fun liveNoteText(item: Item, now: Long, clock: (Long) -> String = { SimpleDateFormat("HH:mm", Locale.getDefault()).format(Date(it)) }): String {
    if (item.until <= 0 || !limitWait.containsMatchIn(item.text)) return item.text
    val left = item.until - now
    val replacement = if (left > 0) "Waiting ${countdown(left)} before continuing." else "Usage came back at ${clock(item.until)}."
    return limitWait.replace(item.text) { replacement }
}

/** The note's text, rewritten each second while its wait lasts. */
@Composable
fun liveNote(item: Item): String {
    var now by remember(item.until) { mutableLongStateOf(System.currentTimeMillis()) }
    LaunchedEffect(item.until) {
        while (item.until > now) {
            delay(1000 - now % 1000)
            now = System.currentTimeMillis()
        }
    }
    return liveNoteText(item, now)
}
