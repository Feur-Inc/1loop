// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Intent
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.core.net.toUri

/** The last run's crash (CrashReports.kt): its whole report, then what to do with it. */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun CrashReportDialog(crash: CrashReport, onDismiss: () -> Unit) {
    val context = LocalContext.current
    val report = remember(crash) { crash.report(context) }
    val (link, cut) = remember(report) { report.url() }
    fun copy() = context.getSystemService(ClipboardManager::class.java).setPrimaryClip(ClipData.newPlainText("1loop crash report", report.text))
    GlassBackdrop()
    AlertDialog(
        onDismissRequest = onDismiss,
        containerColor = GlassSurface, modifier = GlassDialogEdge,
        title = { Text("1loop closed unexpectedly", style = Type.title) },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                SelectionContainer(
                    Modifier.fillMaxWidth().heightIn(max = 260.dp).background(Palette.code, RoundedCornerShape(10.dp))
                        .verticalScroll(rememberScrollState()).padding(10.dp),
                ) { Text(report.text, style = Type.mono) }
                if (cut) Text("Trace cut to fit the link; Copy report has all of it.", style = Type.small)
                FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Pill("Copy report") { copy() }
                    Pill("Don't ask again") { CrashReports.setEnabled(context, false); onDismiss() }
                }
            }
        },
        dismissButton = { Pill("Not now") { onDismiss() } },
        confirmButton = {
            Pill("Report on GitHub", primary = true) {
                val opened = runCatching { context.startActivity(Intent(Intent.ACTION_VIEW, link.toUri())) }.isSuccess
                if (!opened) copy()
                onDismiss()
            }
        },
    )
}
