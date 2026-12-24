// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.os.PowerManager
import android.provider.Settings
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInParent
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.platform.LocalContext
import androidx.core.net.toUri
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import org.json.JSONObject

// The settings: a home with the search and the sections of the shared list
// (SettingsSearch.kt), the same as the desktop's and in its order, each
// section a page of its own (Android's settings pattern: an overview, then
// subscreens). The search finds a setting by its name, what it does or a
// synonym, and a result opens its section, scrolled to it, glowing a moment.
@Composable
fun MobileSettings(app: RemoteApp, onBack: () -> Unit) {
    val context = LocalContext.current
    val list = remember { SettingsList.load(context) }
    var section by app::settingsSection
    var query by rememberSaveable { mutableStateOf("") }
    var reveal by app::settingsReveal // the setting a search opened the section on (the sidebar's too)
    var page by app::settingsPage // GitHub or Git servers, opened from Tools
    val leave = { if (page != null) page = null else if (section != null) { section = null; reveal = null } else onBack() }
    val back = predictiveBack(onBack = leave)
    val local = app.server?.localPhone == true
    val adb = if (local) app.local.adb.collectAsState().value else null
    // What the pages show now: the search finds only those.
    val shown = phoneSettingsShown(app, list, adb?.let { it.allowed && it.connected } == true)
    val open = section?.let { id -> list.sections.firstOrNull { it.id == id } }
    Column(back.fillMaxSize().background(Palette.background).windowInsetsPadding(WindowInsets.safeDrawing)) {
        Row(Modifier.padding(12.dp), verticalAlignment = Alignment.CenterVertically) {
            RoundButton(Icons.back, Color.Transparent, Palette.muted, description = "Back", onClick = leave)
            Text(page ?: open?.title ?: "Settings", style = Type.title, modifier = Modifier.padding(start = 12.dp))
        }
        if (open == null) {
            SettingsHome(app, list, shown, query, { query = it }) { id, key -> if (!app.openLoopySettings(id)) { section = id; reveal = key } }
        } else if (page != null) {
            Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = 16.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                if (page == GITHUB_PAGE) GitHubConnectorSection(app) else GitServersSection(app)
                Spacer(Modifier.height(24.dp))
            }
        } else {
            SettingsSectionPage(app, open, shown.filter { it.section == open.id }, adb, reveal)
        }
    }
}

/** The settings the phone's pages show now, which the search finds (here and from the drawer). */
fun phoneSettingsShown(app: RemoteApp, list: SettingsList, workProfile: Boolean): List<SettingEntry> {
    val local = app.server?.localPhone == true
    return list.onPhone().filter { setting ->
        when (setting.key) {
            "tools.linux", "phone.adb", "phone.background", "phone.sharing" -> local
            // This phone's accounts, or a headless server's for its paired devices (#691); a computer manages its own in its window.
            "models.connections" -> local || app.server?.desktop == false
            "phone.work_profile" -> workProfile
            "phone.pairing" -> app.server?.let { !it.localPhone && !it.desktop } == true // the headless server's devices
            "models.default_preset" -> app.defaultPresets
            "agent.memory" -> app.memoryEnabled != null
            "agent.wrap_up" -> app.wrapUpEnabled != null
            "agent.dynamic_compaction" -> app.dynamicCompaction != null
            "server.max_subchats" -> app.server?.let { !it.localPhone && !it.desktop } == true && app.maxSubchats != null // #696
            "server.installs" -> app.server?.localPhone == false && app.serverInstalls // #406
            else -> true
        }
    }
}

private const val GITHUB_PAGE = "GitHub"
private const val GIT_SERVERS_PAGE = "Git servers"

/** The home: the search field, then the sections with what each holds, or what matches the search. */
@Composable
private fun SettingsHome(app: RemoteApp, list: SettingsList, shown: List<SettingEntry>, query: String, onQuery: (String) -> Unit, onOpen: (String, String?) -> Unit) {
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = 16.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Field(query, onQuery, "Search settings", KeyboardType.Text, Modifier.fillMaxWidth())
        if (query.isBlank()) {
            // Under the headings of the desktop's sidebar: App, Agent, Loopy.
            list.sections.filter { section -> shown.any { it.section == section.id } }.groupBy { it.head }.forEach { (head, sections) ->
                Text(head, style = Type.small.copy(color = Palette.faint), modifier = Modifier.padding(start = 8.dp, top = 4.dp))
                Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(14.dp)).background(Palette.surface)) {
                    sections.forEach { section -> SettingsRow(sectionIcon(section.id), section.title, section.intro) { onOpen(section.id, null) } }
                }
            }
            Spacer(Modifier.height(24.dp))
            return@Column
        }
        val results = SettingsSearch.search(list, shown, query)
        if (results.isEmpty()) {
            Column(Modifier.fillMaxWidth().background(Palette.surface, RoundedCornerShape(14.dp)).padding(16.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text("No setting matches “${query.trim()}”", style = Type.body)
                Text("Try another word, such as server, model or phone.", style = Type.small)
            }
            return@Column
        }
        Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(14.dp)).background(Palette.surface)) {
            results.forEach { setting ->
                SettingsRow(sectionIcon(setting.section), setting.title, listOf(list.sectionTitle(setting.section), setting.description).filter { it.isNotEmpty() }.joinToString(" · ")) { onOpen(setting.section, setting.key) }
            }
        }
    }
}

/** The desktop's icon for each section (settings.go). */
private fun sectionIcon(id: String) = when (id) {
    "appearance" -> Icons.sliders
    "window" -> Icons.bell
    "chats" -> Icons.chats
    "models" -> Icons.plug
    "agent" -> Icons.shield
    "remote" -> Icons.globe
    "tools" -> Icons.puzzle
    "loopy" -> Icons.sliders
    "autolinks" -> Icons.bolt
    "vault" -> Icons.lock
    "updates" -> Icons.arrowTurn
    else -> Icons.settings
}

/** A row that opens a page: its icon, title, one line saying what is there, and a chevron. */
@Composable
private fun SettingsRow(icon: ImageVector, title: String, summary: String, onClick: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().clickable(onClick = onClick).padding(horizontal = 16.dp, vertical = 14.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(icon, null, tint = Palette.muted, modifier = Modifier.size(20.dp))
        Spacer(Modifier.width(14.dp))
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(title, style = Type.body)
            Text(summary, style = Type.small, maxLines = 2, overflow = TextOverflow.Ellipsis)
        }
        Icon(Icons.chevronRight, null, tint = Palette.faint, modifier = Modifier.size(18.dp))
    }
}

/** One section's page; [reveal] is the setting a search opened it on. */
@Composable
private fun SettingsSectionPage(app: RemoteApp, section: SettingsSection, settings: List<SettingEntry>, adb: LocalAdbState?, reveal: String?) {
    val scroll = rememberScrollState()
    val anchors = remember(section.id) { SettingAnchors() }
    LaunchedEffect(section.id, reveal) {
        val key = reveal ?: return@LaunchedEffect
        withFrameNanos { } // the page is laid out a frame later, with its places
        withFrameNanos { }
        anchors.places[key]?.let { scroll.animateScrollTo((it + (anchors.cards[settings.firstOrNull { it.key == key }?.group.orEmpty()] ?: 0) - 12).coerceAtLeast(0)) }
        anchors.glowing = key
        delay(2200)
        if (anchors.glowing == key) anchors.glowing = null
    }
    Column(Modifier.fillMaxSize().verticalScroll(scroll).padding(horizontal = 12.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
        // A card for each part of the section, as on the desktop.
        settings.groupBy { it.group }.forEach { (part, inPart) ->
            if (part.isNotEmpty()) PartHeading(part)
            Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(14.dp)).background(Palette.surface).onGloballyPositioned { anchors.cards[part] = it.positionInParent().y.toInt() }) {
                inPart.forEachIndexed { i, setting ->
                    if (i > 0) Box(Modifier.fillMaxWidth().padding(horizontal = 14.dp).height(1.dp).background(Palette.borderSoft))
                    SettingBlock(setting, anchors) { SettingContent(app, setting.key, adb) }
                }
            }
        }
        Spacer(Modifier.height(24.dp))
    }
}

/** The heading of a part of a section's page. */
@Composable
private fun PartHeading(title: String) {
    Text(title, style = Type.body.copy(fontWeight = FontWeight.SemiBold), modifier = Modifier.padding(start = 8.dp, top = 10.dp))
}

/** Where each setting is in the page, and the one glowing after a search. */
private class SettingAnchors {
    val cards = mutableMapOf<String, Int>() // by part
    val places = mutableMapOf<String, Int>() // in their card
    var glowing by mutableStateOf<String?>(null)
}

@Composable
private fun SettingBlock(setting: SettingEntry, anchors: SettingAnchors, content: @Composable ColumnScope.() -> Unit) {
    val key = setting.key
    val glow by animateColorAsState(if (anchors.glowing == key) Palette.amber.copy(alpha = 0.16f) else Color.Transparent, tween(450), label = "glow")
    Column(
        Modifier.fillMaxWidth().onGloballyPositioned { anchors.places[key] = it.positionInParent().y.toInt() }
            .background(glow).padding(horizontal = 14.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) { CompositionLocalProvider(LocalSetting provides setting) { content() } }
}

private val LocalSetting = compositionLocalOf<SettingEntry?> { null }

/** The title and explanation of the setting being drawn: the shared list's, the same as on the desktop. */
@Composable
internal fun SettingHead(modifier: Modifier = Modifier, title: String? = null, detail: String? = null) {
    val setting = LocalSetting.current ?: return
    val says = detail ?: setting.description
    Column(modifier, verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Text(title ?: setting.title, style = Type.body.copy(fontWeight = FontWeight.Medium))
        if (says.isNotEmpty()) Text(says, style = Type.small)
    }
}

/** The setting being drawn as one line, its control at the end, as the desktop's rows. */
@Composable
internal fun SettingLine(title: String? = null, detail: String? = null, control: @Composable () -> Unit) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        SettingHead(Modifier.weight(1f).padding(end = 12.dp), title, detail)
        control()
    }
}

/** A switch that asks the target, and says when it could not. */
@Composable
private fun SettingSwitch(app: RemoteApp, on: Boolean, set: suspend (Boolean) -> Unit) {
    val scope = rememberCoroutineScope()
    var problem by remember { mutableStateOf<String?>(null) }
    SettingLine {
        Toggle(on, enabled = app.connected) { value ->
            scope.launch {
                problem = try { set(value); null }
                catch (cancelled: CancellationException) { throw cancelled }
                catch (failure: Exception) { failure.message ?: "Could not change this setting." }
            }
        }
    }
    problem?.let { Text(it, style = Type.small.copy(color = Palette.danger)) }
}

/** What a choice of Tool permissions does, in the desktop's words. */
private fun permissionText(mode: String) = when (mode) {
    "yolo" -> "The agent runs commands and edits files without asking you."
    "auto" -> "Commands that only read run at once, the others in a sandbox."
    else -> "The agent asks you before each command and each file edit."
}

/** A setting's title, explanation and controls, by its key in the shared list. */
@Composable
private fun ColumnScope.SettingContent(app: RemoteApp, key: String, adb: LocalAdbState?) {
    val context = LocalContext.current
    when (key) {
        "general.theme" -> SettingLine {
            Choose(ThemeChoice.theme, listOf("dark" to "Dark", "light" to "Light", "system" to "System") + ThemeFiles.themes.map { ThemeFiles.PREFIX + it.id to it.name }) { ThemeChoice.set(context, theme = it) }
        }
        "general.accent" -> AccentSection()
        "general.animations" -> SettingLine { Toggle(Motion.enabled, enabled = true) { Motion.set(context, it) } }
        "general.theme_files" -> ThemeFilesSection()
        "general.worktree_sort" -> SettingLine {
            Choose(app.worktreeSort, listOf("recent" to "Latest commit", "name" to "Name", "pull" to "Pull requests first")) { app.chooseWorktreeSort(it) }
        }
        "general.notifications" -> {
            var on by remember { mutableStateOf(Notifier.chatsOn(context)) }
            SettingLine { Toggle(on, enabled = true) { on = it; Notifier.setChats(context, it) } }
        }
        "phone.status" -> RunStatusSection()
        "updates.check" -> UpdatesSection(app)
        "advanced.crash_reports" -> {
            var on by remember { mutableStateOf(CrashReports.enabled(context)) }
            SettingLine { Toggle(on, enabled = true) { on = it; CrashReports.setEnabled(context, it) } }
        }
        "models.connections" -> SettingLine { Link("Open") { app.connectionsOpen = true } }
        "models.default_preset" -> DefaultModelsSection(app)
        "models.auto_resume" -> AutoResumeSection(app)
        "agent.approval_mode" -> SettingLine(detail = permissionText(app.approvalMode)) {
            Choose(app.approvalMode, listOfNotNull("approval" to "Approval required", "yolo" to "YOLO mode", ("auto" to "Auto mode").takeIf { app.autoMode })) { app.chooseApprovalMode(it) }
        }
        "agent.preferences" -> PreferencesSection(app)
        "agent.memory" -> SettingSwitch(app, app.memoryEnabled == true) { app.setMemory(it) }
        "server.max_subchats" -> SubchatLimitSection(app)
        "advanced.hooks" -> HooksSection(app)
        "agent.wrap_up" -> SettingSwitch(app, app.wrapUpEnabled == true) { app.setWrapUp(it) }
        "agent.dynamic_compaction" -> SettingSwitch(app, app.dynamicCompaction == true) { app.setDynamicCompaction(it) }
        "models.context" -> ModelCompactionSection(app)
        "models.naming_model" -> NamingModelSection(app)
        "tools.extensions" -> SettingLine { Link("Open") { app.extensionsOpen = true } }
        "tools.github" -> SettingLine { Link("Open") { app.settingsPage = GITHUB_PAGE } }
        "tools.git_servers" -> SettingLine { Link("Open") { app.settingsPage = GIT_SERVERS_PAGE } }
        "server.installs" -> ServerInstallSection(app)
        "tools.browser_data" -> BrowserDataSection(app)
        "tools.linux" -> SettingLine { Link("Open") { app.linuxOpen = true } }
        "general.target" -> TargetsSection(app)
        "phone.pairing" -> ServerDevicesSection(app)
        "phone.sharing" -> {
            LaunchedEffect(Unit) { runCatching { app.refreshSharing() } }
            SharingSection(app)
        }
        "phone.adb" -> if (adb != null) LocalAdbSection(adb, app::setAdbAllowed, app.local::openShizuku, manualApproval = app.approvalMode == "approval")
        "phone.work_profile" -> if (adb != null) WorkProfileSection(app.local, adb)
        "phone.background" -> BackgroundExecutionSection(adb?.installed == true)
    }
}

/** The computers, servers and phones linked here (#380): the menu lists every one's projects. */
@Composable
private fun TargetsSection(app: RemoteApp) {
    var forgetting by remember { mutableStateOf<Server?>(null) }
    var unlinking by remember { mutableStateOf<LinkedTarget?>(null) }
    SettingLine { Link("Add…") { app.linkTarget() } }
    for (linked in app.linked) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Icon(when (linked.kind) { TargetKind.Phone -> Icons.phone; TargetKind.Desktop -> Icons.computer; TargetKind.Server -> Icons.server }, null, tint = Palette.muted, modifier = Modifier.size(18.dp))
            Spacer(Modifier.width(10.dp))
            val open = linked.key == app.server?.key
            val state = when {
                open -> "open now"
                app.reaches[linked.key] == Reach.Offline -> offlineMark(linked.kind)
                else -> null
            }
            Text(linked.name + (state?.let { " · $it" } ?: ""), style = Type.body, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
            val paired = app.servers.firstOrNull { it.key == linked.key }
            if (paired != null) Link("Forget") { forgetting = paired } // #428: unpairs this phone there too
            else if (!open) Link("Unlink") { unlinking = linked } // #443: asks first
        }
    }
    forgetting?.let { ForgetServerDialog(app, it) { forgetting = null } }
    unlinking?.let { target ->
        ConfirmDialog("Unlink ${target.name}?", unlinkText(target), "Unlink", { unlinking = null }) { app.unlink(target.key) }
    }
}

// Your instructions: added to 1loop's base instructions on this target.
@Composable
private fun PreferencesSection(app: RemoteApp) {
    val scope = rememberCoroutineScope()
    var preferences by remember(app.server) { mutableStateOf(app.userPreferences) }
    var saving by remember { mutableStateOf(false) }
    var notice by remember { mutableStateOf<String?>(null) }
    SettingHead()
    if (app.preferencesEditable) {
        BasicTextField(
            preferences, { if (it.length <= 65536) { preferences = it; notice = null } },
            modifier = Modifier.fillMaxWidth().heightIn(min = 180.dp).background(Palette.code, RoundedCornerShape(12.dp))
                .border(1.dp, Palette.borderSoft, RoundedCornerShape(12.dp)).padding(14.dp),
            textStyle = Type.body, minLines = 8,
            decorationBox = { inner ->
                Box { if (preferences.isEmpty()) Text("Language, tone, coding conventions, level of detail…", style = Type.small); inner() }
            },
        )
        if (saving || preferences != app.userPreferences) Pill(if (saving) "Saving…" else "Save", primary = true, enabled = app.connected && !saving) {
            saving = true
            scope.launch {
                try { app.savePreferences(preferences); notice = "Saved" }
                catch (cancelled: CancellationException) { throw cancelled }
                catch (failure: Exception) { notice = failure.message ?: "Could not save your instructions." }
                finally { saving = false }
            }
        }
    } else Text("Update the connected desktop or server to edit them here.", style = Type.small)
    notice?.let { Text(it, style = Type.small) }
}

// The user's own themes: a file added, or the one in use removed.
@Composable
private fun ThemeFilesSection() {
    val context = LocalContext.current
    var notice by remember { mutableStateOf<String?>(null) }
    // A theme file from the phone's files: its .toml, or the .zip it was shared as (#704).
    val pick = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
        if (uri == null) return@rememberLauncherForActivityResult
        val name = context.contentResolver.query(uri, arrayOf(android.provider.OpenableColumns.DISPLAY_NAME), null, null, null)
            ?.use { if (it.moveToFirst()) it.getString(0) else null } ?: uri.lastPathSegment.orEmpty()
        notice = try {
            val theme = ThemeFiles.add(context, uri, name)
            ThemeChoice.set(context, theme = ThemeFiles.PREFIX + theme.id)
            null
        } catch (failure: Exception) {
            "$name: ${failure.message ?: "this theme can't be read."}"
        }
    }
    val chosen = ThemeChoice.theme.takeIf { it.startsWith(ThemeFiles.PREFIX) }
    SettingLine {
        if (chosen != null) Link("Remove") {
            ThemeChoice.set(context, theme = "dark")
            ThemeFiles.remove(context, chosen.removePrefix(ThemeFiles.PREFIX))
        }
        Link("Add…") { pick.launch(arrayOf("*/*")) }
    }
    notice?.let { Text(it, style = Type.small.copy(color = Palette.danger)) }
}

// The accent: a preset, or a colour of the user's own as #rrggbb.
@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun AccentSection() {
    val context = LocalContext.current
    var custom by remember { mutableStateOf(if (ThemeChoice.accentSetting == "custom") ThemeChoice.accent else "") }
    SettingHead()
    FlowRow(horizontalArrangement = Arrangement.spacedBy(10.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
        // A theme file's accents replace the presets, as on the desktop.
        val own = ThemeChoice.themeAccents
        if (own.isNotEmpty()) for (color in own) Swatch(color, hex(color), ThemeChoice.accent == hex(color)) { ThemeChoice.set(context, accent = hex(color)) }
        else for (preset in PaletteTokens.accents) {
            Swatch(preset.color, preset.label, ThemeChoice.accent == preset.id) { ThemeChoice.set(context, accent = preset.id) }
        }
    }
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        val typed = parseHex(custom)
        Swatch(typed ?: Palette.raised, "Custom colour", ThemeChoice.accentSetting == "custom") {
            typed?.let { ThemeChoice.set(context, accent = hex(it)) }
        }
        BasicTextField(
            custom, { if (it.length <= 7) custom = it },
            modifier = Modifier.width(120.dp).background(Palette.field, RoundedCornerShape(10.dp))
                .border(1.dp, if (custom.isNotBlank() && typed == null) Palette.danger else Palette.border, RoundedCornerShape(10.dp))
                .padding(horizontal = 12.dp, vertical = 9.dp),
            textStyle = Type.mono, singleLine = true,
            decorationBox = { inner -> Box { if (custom.isEmpty()) Text("#rrggbb", style = Type.small); inner() } },
        )
        Pill("Use", enabled = typed != null) { typed?.let { ThemeChoice.set(context, accent = hex(it)) } }
    }
}

@Composable
private fun Swatch(color: Color, label: String, selected: Boolean, onClick: () -> Unit) {
    Box(
        Modifier.size(36.dp).clip(RoundedCornerShape(50)).border(2.dp, if (selected) Palette.text else Color.Transparent, RoundedCornerShape(50))
            .clickable(onClickLabel = label, onClick = onClick).padding(6.dp).clip(RoundedCornerShape(50)).background(color),
    )
}

// While a model runs and 1loop is not on screen: the floating badge (it needs
// "Display over other apps"), the Live Update in the status bar, or nothing.
@Composable
private fun RunStatusSection() {
    val context = LocalContext.current
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    var style by remember { mutableStateOf(AgentStatus.style(context)) }
    var overlay by remember { mutableStateOf(AgentStatus.canDrawOverlays(context)) }
    DisposableEffect(lifecycle) {
        // Back from the "Display over other apps" page.
        val observer = LifecycleEventObserver { _, event -> if (event == Lifecycle.Event.ON_RESUME) overlay = AgentStatus.canDrawOverlays(context) }
        lifecycle.addObserver(observer)
        onDispose { lifecycle.removeObserver(observer) }
    }
    SettingLine { Choose(style.key, StatusStyle.entries.map { it.key to it.title }) { key -> style = StatusStyle.entries.first { it.key == key }; AgentStatus.setStyle(context, style) } }
    if (style == StatusStyle.Badge && !overlay) {
        Text("Android must allow the badge over other apps. Until then, the status shows in the status bar.", style = Type.small)
        Pill("Allow", primary = true) {
            runCatching {
                context.startActivity(Intent(Settings.ACTION_MANAGE_OVERLAY_PERMISSION, "package:${context.packageName}".toUri()))
            }
        }
    }
    // The Live Update (status bar chip, Samsung's Now Bar): Android 16 promotes it, but the
    // user decides per app, and Samsung shows it in the Now Bar only once "Live notifications"
    // is on for 1loop, in its notification settings, where this page leads on One UI.
    if (Build.VERSION.SDK_INT >= 36 && style == StatusStyle.LiveUpdate) {
        Text(
            if (Build.MANUFACTURER.equals("samsung", ignoreCase = true)) {
                // One UI lists only its own and partner apps there: the rest needs this option.
                "On Samsung, turn on Developer options → Live notifications for all apps, and allow 1loop's notifications on the lock screen."
            } else "Allow live notifications in 1loop's notification settings.",
            style = Type.small,
        )
        Pill("Notification settings") {
            runCatching {
                context.startActivity(
                    Intent(Settings.ACTION_APP_NOTIFICATION_PROMOTION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName),
                )
            }.recoverCatching {
                context.startActivity(Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName))
            }
        }
    }
}

@Composable
private fun AutoResumeSection(app: RemoteApp) {
    val scope = rememberCoroutineScope()
    val saved = app.defaultAutoResume
    var enabled by remember(app.server, saved?.toString()) { mutableStateOf(saved?.optBoolean("enabled") ?: false) }
    val steps = remember(app.server, saved?.toString()) {
        mutableStateListOf<JSONObject>().apply {
            saved?.optJSONArray("steps")?.let { array -> for (i in 0 until array.length()) add(JSONObject(array.getJSONObject(i).toString())) }
        }
    }
    var expanded by remember { mutableStateOf(false) }
    var search by remember { mutableStateOf("") }
    var saving by remember { mutableStateOf(false) }
    var notice by remember { mutableStateOf<String?>(null) }
    var editing by remember(app.server) { mutableStateOf(false) }
    fun save(on: Boolean) {
        if (on && steps.isEmpty()) { editing = true; notice = "Choose what to do first."; return }
        saving = true
        val policy = JSONObject().put("enabled", on).put("steps", org.json.JSONArray(steps.toList()))
        scope.launch {
            try { app.saveAutoResume(policy); enabled = on; notice = null; editing = false }
            catch (cancelled: CancellationException) { throw cancelled }
            catch (failure: Exception) { notice = failure.message ?: "Could not save it." }
            finally { saving = false }
        }
    }
    SettingLine {
        Link("Set up…") { editing = !editing }
        Toggle(enabled, enabled = app.connected && !saving) { save(it) }
    }
    if (!editing) { notice?.let { Text(it, style = Type.small) }; return }
    steps.forEachIndexed { index, step ->
        val action = step.optString("action")
        val choice = app.models.firstOrNull { it.account == step.optString("connectionId") && it.id == step.optString("model") }
        Column(Modifier.fillMaxWidth().background(Palette.raised, RoundedCornerShape(10.dp)).padding(12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("${index + 1}. " + if (action == "wait") "Wait for the limit to reset" else choice?.name ?: step.optString("model"), style = Type.body)
            if (action == "switch") {
                if (choice != null && choice.efforts.isNotEmpty()) {
                    Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        Pill("Default", step.optString("effort").isEmpty()) { steps[index] = JSONObject(step.toString()).put("effort", "") }
                        choice.efforts.forEach { effort ->
                            Pill(effort.label, step.optString("effort") == effort.value) { steps[index] = JSONObject(step.toString()).put("effort", effort.value) }
                        }
                    }
                }
                Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Pill("Send as is", step.optString("handoff", "as_is") == "as_is") { steps[index] = JSONObject(step.toString()).put("handoff", "as_is") }
                    Pill("Summarize", step.optString("handoff") == "summary") { steps[index] = JSONObject(step.toString()).put("handoff", "summary").put("level", "everything") }
                }
                if (step.optString("handoff") == "summary") {
                    Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        for ((id, label) in listOf("everything" to "Everything", "no_outputs" to "No tool outputs", "messages" to "Messages", "recent" to "Recent")) {
                            Pill(label, step.optString("level") == id) { steps[index] = JSONObject(step.toString()).put("level", id) }
                        }
                    }
                }
            }
            Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Pill("Up", enabled = index > 0) { val previous = steps[index - 1]; steps[index - 1] = step; steps[index] = previous }
                Pill("Down", enabled = index + 1 < steps.size) { val next = steps[index + 1]; steps[index + 1] = step; steps[index] = next }
                Pill("Remove") { steps.removeAt(index) }
            }
        }
    }
    Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        Pill("Wait for the reset", enabled = steps.size < 16) { steps.add(JSONObject().put("action", "wait")) }
        Box {
            Pill("Switch to a model", enabled = steps.size < 16 && app.models.any { it.id.isNotEmpty() }) { expanded = true }
            if (expanded) GlassMenuOpen()
            DropdownMenu(expanded = expanded, onDismissRequest = { expanded = false }, containerColor = Color.Transparent, modifier = Modifier.glassMenu(Palette.popover), border = GlassEdge, shape = GlassMenuShape) {
                Field(search, { search = it }, "Search models…", androidx.compose.ui.text.input.KeyboardType.Text, Modifier.width(260.dp))
                app.models.filter { it.id.isNotEmpty() && "${it.name} ${it.detail}".contains(search.trim(), ignoreCase = true) }.take(80).forEach { model ->
                    DropdownMenuItem(text = { Text("${model.name} · ${model.detail}") }, onClick = {
                        steps.add(JSONObject().put("action", "switch").put("connectionId", model.account).put("model", model.id).put("handoff", "as_is"))
                        expanded = false; search = ""
                    })
                }
            }
        }
    }
    Pill(if (saving) "Saving…" else "Save", primary = true, enabled = app.connected && !saving) { save(true) }
    notice?.let { Text(it, style = Type.small) }
}

@Composable
private fun ModelCompactionSection(app: RemoteApp) {
    val scope = rememberCoroutineScope()
    var selected by remember(app.server) { mutableStateOf("") }
    var expanded by remember { mutableStateOf(false) }
    var search by remember { mutableStateOf("") }
    var notice by remember { mutableStateOf<String?>(null) }
    var saving by remember { mutableStateOf(false) }
    val model = app.models.firstOrNull { it.label == selected } ?: app.chatModel
    SettingHead()
    Box {
        Pill(model?.name ?: "Choose a model", enabled = app.models.isNotEmpty()) { expanded = true }
        if (expanded) GlassMenuOpen()
        DropdownMenu(expanded = expanded, onDismissRequest = { expanded = false }, containerColor = Color.Transparent, modifier = Modifier.glassMenu(Palette.popover), border = GlassEdge, shape = GlassMenuShape) {
            Field(search, { search = it }, "Search models…", KeyboardType.Text, Modifier.width(260.dp))
            app.models.filter { "${it.name} ${it.detail}".contains(search.trim(), ignoreCase = true) }.take(80).forEach { choice ->
                DropdownMenuItem(text = { Text("${choice.name} · ${choice.detail}") }, onClick = {
                    selected = choice.label
                    expanded = false
                    search = ""
                    notice = null
                })
            }
        }
    }
    if (model != null && model.compactSupported) {
        var value by remember(model.label, model.compactAt) { mutableStateOf(model.compactAt.takeIf { it > 0 }?.toString().orEmpty()) }
        val placeholder = if (model.compactDefault > 0) "Default · " + "%,d".format(java.util.Locale.US, model.compactDefault) else "Default · the model's window"
        Field(value, { value = it; notice = null }, placeholder, KeyboardType.Number)
        Text(model.compactHelp.ifEmpty { "Optional, for this model only. Leave it empty for the default." }, style = Type.small)
        Pill(if (saving) "Saving…" else "Save", enabled = app.connected && !saving) {
            val limit = value.trim().toIntOrNull()
            if (value.isNotBlank() && (limit == null || limit !in 1..1000000)) {
                notice = "Enter 1–1,000,000 tokens or leave the field empty."
            } else {
                saving = true
                scope.launch {
                    try { app.setModelCompaction(model.label, limit ?: 0); notice = "Saved" }
                    catch (cancelled: CancellationException) { throw cancelled }
                    catch (failure: Exception) { notice = failure.message ?: "Could not save it." }
                    finally { saving = false }
                }
            }
        }
    } else if (model != null) {
        Text("This connection manages its own context, or the connected target needs an update.", style = Type.small)
    }
    notice?.let { Text(it, style = Type.small) }
}

// The agent's browser keeps its logins between sessions: this erases them,
// on this phone's WebView or on the computer the agent runs on.
@Composable
private fun BrowserDataSection(app: RemoteApp) {
    val scope = rememberCoroutineScope()
    var asking by remember { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    var status by remember(app.server) { mutableStateOf<String?>(null) }
    SettingLine { if (busy) Text("Clearing…", style = Type.small) else Link("Clear…") { asking = app.connected } }
    status?.let { Text(it, style = Type.small.copy(color = if (it.startsWith("Cleared")) Palette.added else Palette.danger)) }
    if (asking) GlassBackdrop()
    if (asking) AlertDialog(
        onDismissRequest = { asking = false },
        containerColor = GlassSurface, modifier = GlassDialogEdge,
        title = { Text("Clear browsing data?", style = Type.title) },
        text = { Text("Cookies and logins, cache and site data of the agent's browser will be erased. Sites will ask to log in again.", style = Type.small) },
        confirmButton = {
            Pill("Clear", primary = true) {
                asking = false
                busy = true
                scope.launch {
                    try { app.clearBrowser(); status = "Cleared." }
                    catch (cancelled: CancellationException) { throw cancelled }
                    catch (failure: Exception) { status = failure.message ?: "Could not clear the browser." }
                    finally { busy = false }
                }
            }
        },
        dismissButton = { Pill("Cancel") { asking = false } },
    )
}

// The hooks of the machine the agent runs on (computer, server or this
// phone's engine): commands around its work, in Claude Code's format.
@Composable
private fun HooksSection(app: RemoteApp) {
    val scope = rememberCoroutineScope()
    var hooks by remember(app.server) { mutableStateOf<String?>(null) }
    var status by remember(app.server) { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    val text = hooks
    SettingLine {
        if (text == null) Link(if (busy) "Loading…" else "Edit") {
            if (busy || !app.connected) return@Link
            busy = true
            scope.launch {
                try { hooks = app.loadHooks(); status = null }
                catch (cancelled: CancellationException) { throw cancelled }
                catch (failure: Exception) { status = failure.message ?: "Could not load the hooks." }
                finally { busy = false }
            }
        }
    }
    if (text != null) {
        BasicTextField(
            text, { hooks = it; status = null },
            modifier = Modifier.fillMaxWidth().heightIn(min = 220.dp).background(Palette.code, RoundedCornerShape(12.dp))
                .border(1.dp, Palette.borderSoft, RoundedCornerShape(12.dp)).padding(14.dp),
            textStyle = Type.mono, minLines = 10,
        )
        Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Pill(if (busy) "Saving…" else "Save", primary = true, enabled = app.connected && !busy) {
                busy = true
                scope.launch {
                    try { app.saveHooks(text); status = "Saved" }
                    catch (cancelled: CancellationException) { throw cancelled }
                    catch (failure: Exception) { status = failure.message ?: "Could not save the hooks." }
                    finally { busy = false }
                }
            }
            Pill("Close") { hooks = null; status = null }
        }
    }
    status?.let { Text(it, style = Type.small.copy(color = if (it == "Saved") Palette.added else Palette.danger)) }
}

@Composable
private fun BackgroundExecutionSection(shizukuInstalled: Boolean) {
    val context = LocalContext.current
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val power = remember(context) { context.getSystemService(PowerManager::class.java) }
    var exempt by remember {
        mutableStateOf(power.isIgnoringBatteryOptimizations(context.packageName))
    }
    var powerSaving by remember { mutableStateOf(power.isPowerSaveMode) }
    var problem by remember { mutableStateOf<String?>(null) }

    DisposableEffect(lifecycle, power) {
        val observer = LifecycleEventObserver { _, event ->
            if (event == Lifecycle.Event.ON_RESUME) {
                exempt = power.isIgnoringBatteryOptimizations(context.packageName)
                powerSaving = power.isPowerSaveMode
            }
        }
        lifecycle.addObserver(observer)
        onDispose {
            lifecycle.removeObserver(observer)
        }
    }

    fun open(intent: Intent) {
        try {
            context.startActivity(intent)
            problem = null
        } catch (_: android.content.ActivityNotFoundException) {
            problem = "This phone does not expose this settings page. " +
                "Open Settings → Apps → 1loop → Battery manually."
        }
    }

    SettingHead(detail = if (exempt) "Allowed: Android lets 1loop work in the background." else null)
    if (!exempt) {
        Pill("Allow…") {
            open(
                Intent(
                    Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
                    Uri.parse("package:${context.packageName}"),
                ),
            )
        }
    }

    if (Build.MANUFACTURER.equals("samsung", ignoreCase = true)) {
        GuideStep(
            "1",
            "Allow background activity",
            "Settings → Apps → 1loop → Battery → Unrestricted. Labels can vary by One UI version.",
        )
        GuideStep(
            "2",
            "Prevent automatic sleeping",
            "Settings → Battery and device care → Battery → Background usage limits → Never sleeping apps. " +
                "Add 1loop if available and remove it from Sleeping or Deep sleeping apps.",
        )
    }

    if (shizukuInstalled) {
        Text(
            "Allow Shizuku too, or the agent loses this phone in the background.",
            style = Type.small,
        )
        Pill("Shizuku battery settings") {
            open(
                Intent(
                    Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
                    Uri.parse("package:moe.shizuku.privileged.api"),
                ),
            )
        }
    }

    if (powerSaving) {
        Text(
            "Power saving is on: Android may still limit 1loop.",
            style = Type.small,
        )
    }
    problem?.let {
        Text(it, style = Type.small.copy(color = Palette.danger))
    }
}

// Settings → About & updates: this app's version and the release page's, the update
// of the app, and of the server it is connected to (Updates.kt).
@Composable
private fun UpdatesSection(app: RemoteApp) {
    val scope = rememberCoroutineScope()
    var serverStatus by remember(app.server) { mutableStateOf<String?>(null) }
    var serverBusy by remember { mutableStateOf(false) }
    SettingHead()
    UpdateActions(app)
    app.serverUpdate?.let { status ->
        val name = app.server?.name ?: "The server"
        Text("$name runs ${status.optString("current")}; ${status.optString("latest")} is out.", style = Type.body)
        if (status.optBoolean("canUpdate")) {
            Pill(if (serverBusy) "Updating the server…" else "Update the server", primary = true, enabled = !serverBusy && app.connected) {
                serverBusy = true
                scope.launch {
                    serverStatus = try { "The server restarts with " + app.updateServer() + "; the app reconnects by itself." }
                    catch (cancelled: CancellationException) { throw cancelled }
                    catch (failure: Exception) { failure.message }
                    finally { serverBusy = false }
                }
            }
        } else Text(status.optString("problem"), style = Type.small)
    }
    serverStatus?.let { Text(it, style = Type.small) }
}

/** This app's version, the release page's, and the buttons to check and update: Settings, the update card and dialog. */
@Composable
fun UpdateActions(app: RemoteApp) {
    val scope = rememberCoroutineScope()
    val updates = app.updates
    var checking by remember { mutableStateOf(false) }
    val latest = updates.latest
    Text(
        when {
            checking -> "1loop ${updates.currentVersion}. Checking the release page…"
            updates.available && latest != null -> "1loop ${updates.currentVersion}. Version ${latest.version} is available."
            latest != null -> "1loop ${updates.currentVersion} is up to date."
            else -> "1loop ${updates.currentVersion}."
        },
        style = Type.body,
    )
    if (updates.available && latest != null && latest.notes.isNotBlank()) Markdown(latest.notes)
    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        Pill(if (checking) "Checking…" else "Check now", enabled = !checking && !updates.busy) {
            checking = true
            scope.launch { try { updates.check() } finally { checking = false } }
        }
        if (updates.available && latest != null) {
            Pill(if (updates.busy) "Downloading…" else "Update to ${latest.version}", primary = true, enabled = !updates.busy) {
                scope.launch { updates.install(latest) }
            }
        }
    }
    updates.problem?.let { Text(it, style = Type.small.copy(color = Palette.danger)) }
}

/** The update notification was tapped: the update, whatever the screen. */
@Composable
fun UpdateDialog(app: RemoteApp, onDismiss: () -> Unit) {
    LaunchedEffect(Unit) { app.updates.check() }
    GlassBackdrop()
    AlertDialog(
        onDismissRequest = onDismiss,
        containerColor = GlassSurface, modifier = GlassDialogEdge,
        title = { Text("Update 1loop", style = Type.title) },
        text = { Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(10.dp)) { UpdateActions(app) } },
        confirmButton = { Pill("Close") { onDismiss() } },
    )
}

private fun namingModelId(account: String, model: String) = "$account\u0000$model"

/** What can name new chats: none, the target's models, and the chosen one by its name when the target no longer offers it. */
internal fun namingModelOptions(models: List<ModelOption>, chosen: String): List<Pair<String, String>> {
    val options = listOf("" to "None") + models.filter { it.id.isNotEmpty() }
        .map { namingModelId(it.account, it.id) to it.name + it.detail.takeIf(String::isNotEmpty)?.let { detail -> " · $detail" }.orEmpty() }
    if (options.any { it.first == chosen }) return options
    return options + (chosen to "${chosen.substringAfter('\u0000')} (unavailable)")
}

/** The model that names new chats (#695), as the desktop's: none, or one of the target's models. */
@Composable
private fun NamingModelSection(app: RemoteApp) {
    val scope = rememberCoroutineScope()
    var notice by remember { mutableStateOf<String?>(null) }
    val current = app.namingModel
    fun choose(model: JSONObject?) = scope.launch {
        try { app.setNamingModel(model); notice = null }
        catch (cancelled: CancellationException) { throw cancelled }
        catch (failure: Exception) { notice = failure.message ?: "Could not change the naming model." }
    }
    val chosen = current?.let { namingModelId(it.optString("connectionId"), it.optString("model")) }.orEmpty()
    SettingLine {
        Choose(chosen, namingModelOptions(app.models, chosen)) { picked ->
            choose(if (picked.isEmpty()) null else JSONObject().put("connectionId", picked.substringBefore('\u0000')).put("model", picked.substringAfter('\u0000')))
        }
    }
    if (current != null && app.models.none { it.account == current.optString("connectionId") && it.id == current.optString("model") }) {
        Text("${current.optString("model")} is unavailable.", style = Type.small.copy(color = Palette.danger))
    }
    notice?.let { Text(it, style = Type.small) }
}

/** A headless server's subchats at once (#696), as on the desktop's Servers page: more wait in a queue. */
@Composable
private fun SubchatLimitSection(app: RemoteApp) {
    val scope = rememberCoroutineScope()
    var notice by remember { mutableStateOf<String?>(null) }
    SettingLine {
        Choose("${app.maxSubchats ?: 0}", (0..8).map { "$it" to if (it == 0) "Auto (${app.defaultMaxSubchats.takeIf { auto -> auto > 0 } ?: 4})" else "$it" }) { count -> // agent.MaxSubchatsSettingLimit
            scope.launch {
                try { app.setMaxSubchats(count.toInt()); notice = null }
                catch (cancelled: CancellationException) { throw cancelled }
                catch (failure: Exception) { notice = failure.message ?: "Could not change the limit." }
            }
        }
    }
    notice?.let { Text(it, style = Type.small) }
}
