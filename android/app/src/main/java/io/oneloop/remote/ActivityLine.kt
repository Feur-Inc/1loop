// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.width
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.BlendMode
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.CompositingStrategy
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay

/** A time counted in the line: 45 s, 12 min 05 s, 2 h 21 min 05 s. */
private const val COUNTED = """(?:\d+ h )?(?:\d+ min )?\d+ s"""
private val timedActivity = Regex("""(?s)^(.*…) ($COUNTED)$""")
private val anyTime = Regex(COUNTED)

/** An activity, and the time counted after it. */
internal fun splitActivity(label: String): Pair<String, String> =
    timedActivity.find(label)?.let { it.groupValues[1] to it.groupValues[2] } ?: (label to "")

/** The same for an activity whose time alone moved on. */
internal fun activityKey(what: String) = anyTime.replace(what, "")

/** What goes on by itself, unlike what is over or waits for the user. */
internal fun lastingActivity(what: String) = what.endsWith("…") && !what.startsWith("Waiting for your ")

/**
 * What the agent is doing, then the time it has taken, never cut off by a
 * long command. A new activity rises in as the last one rises out; what
 * lasts is lit by a slow light, from left to right (the desktop's too).
 */
@Composable
internal fun ActivityLine(label: String) {
    val (what, spent) = splitActivity(label)
    val key = activityKey(what)
    val light = remember { Animatable(-1f) } // its way over the text, 0 to 1; below 0, none
    LaunchedEffect(key, Motion.enabled) {
        light.snapTo(-1f)
        if (!Motion.enabled || !lastingActivity(what)) return@LaunchedEffect
        delay(5_000)
        while (true) {
            light.snapTo(0f)
            light.animateTo(1f, tween(4_000, easing = LinearEasing))
            light.snapTo(-1f)
            delay(1_500)
        }
    }
    val ink = Palette.text
    Row(verticalAlignment = Alignment.CenterVertically) {
        AnimatedContent(
            what, label = "status", contentKey = ::activityKey, modifier = Modifier.weight(1f, fill = false),
            transitionSpec = {
                (slideInVertically(motion(tween(180, easing = CssEase))) { it / 3 } + fadeIn(motion(tween(180)))) togetherWith
                    (slideOutVertically(motion(tween(180, easing = CssEase))) { -it / 3 } + fadeOut(motion(tween(120))))
            },
        ) { shown ->
            Text(
                shown, style = Type.body.copy(color = Palette.muted), maxLines = 2, overflow = TextOverflow.Ellipsis,
                modifier = Modifier
                    .graphicsLayer { compositingStrategy = if (light.value < 0) CompositingStrategy.Auto else CompositingStrategy.Offscreen }
                    .drawWithContent {
                        drawContent()
                        if (light.value >= 0) { // over the letters alone
                            val half = 75.dp.toPx()
                            val middle = light.value * (size.width + 2 * half) - half
                            drawRect(
                                Brush.horizontalGradient(listOf(Color.Transparent, ink.copy(alpha = 0.5f), Color.Transparent), middle - half, middle + half),
                                topLeft = Offset.Zero, blendMode = BlendMode.SrcAtop,
                            )
                        }
                    },
            )
        }
        if (spent.isNotEmpty()) {
            Spacer(Modifier.width(5.dp))
            Text(spent, style = Type.body.copy(color = Palette.muted), maxLines = 1, softWrap = false)
        }
    }
}
