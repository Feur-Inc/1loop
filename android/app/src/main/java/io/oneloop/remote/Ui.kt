// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import android.content.ClipData
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import androidx.activity.compose.BackHandler
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.foundation.layout.offset
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.text.TextLayoutResult
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.expandVertically
import androidx.compose.animation.shrinkVertically
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.togetherWith
import androidx.compose.animation.scaleIn
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInHorizontally
import androidx.compose.animation.slideOutHorizontally
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.awaitHorizontalTouchSlopOrCancellation
import androidx.compose.foundation.gestures.horizontalDrag
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.material3.ripple
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.animation.core.animateDpAsState
import androidx.compose.ui.draw.shadow
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DrawerValue
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.ModalDrawerSheet
import androidx.compose.material3.ModalNavigationDrawer
import androidx.compose.material3.SheetValue
import androidx.compose.material3.Text
import androidx.compose.material3.rememberDrawerState
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.ClipEntry
import androidx.compose.ui.platform.LocalClipboard
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.isCtrlPressed
import androidx.compose.ui.input.key.isShiftPressed
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChange
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.layout.layout
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.journeyapps.barcodescanner.ScanContract
import com.journeyapps.barcodescanner.ScanOptions
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.drop
import kotlinx.coroutines.launch
import org.json.JSONObject
import java.util.Locale

// ---------------------------------------------------------------------------
// Shared controls, shaped like the desktop's (ui.go tapRow styles).

@Composable
fun Pill(text: String, primary: Boolean = false, enabled: Boolean = true, icon: ImageVector? = null, onClick: () -> Unit) {
    val shape = RoundedCornerShape(50)
    val base = if (primary) Modifier.background(if (enabled) Palette.amber else Palette.raised, shape)
    else Modifier.border(1.dp, Palette.border, shape)
    val press = remember { MutableInteractionSource() }
    Row(
        Modifier.pressScale(press).then(base).clip(shape).clickable(press, ripple(), enabled = enabled, onClick = onClick).height(44.dp).padding(horizontal = 20.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        val ink = if (primary) Palette.ink else Palette.muted
        if (icon != null) Icon(icon, null, tint = ink, modifier = Modifier.size(18.dp))
        Text(text, style = Type.body.copy(color = if (enabled) ink else Palette.faint, fontWeight = FontWeight.Medium))
    }
}

@Composable
fun RoundButton(icon: ImageVector, fill: Color, ink: Color, description: String, modifier: Modifier = Modifier, size: Dp = 40.dp, iconSize: Dp = 20.dp, onClick: () -> Unit) {
    val press = remember { MutableInteractionSource() }
    Box(
        modifier.pressScale(press, 0.9f).size(size).clip(CircleShape).background(fill).clickable(press, ripple(), onClick = onClick),
        contentAlignment = Alignment.Center,
    ) { Icon(icon, description, tint = ink, modifier = Modifier.size(iconSize)) }
}

@Composable
fun CopyChip(text: () -> String) {
    val clipboard = LocalClipboard.current
    val scope = rememberCoroutineScope()
    var copied by remember { mutableStateOf(false) }
    LaunchedEffect(copied) { if (copied) { delay(1400); copied = false } }
    Row(
        Modifier.clip(RoundedCornerShape(6.dp)).clickable {
            val clip = ClipData.newPlainText("1loop", text())
            scope.launch { clipboard.setClipEntry(ClipEntry(clip)) }
            copied = true
        }
            .padding(horizontal = 8.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Icon(Icons.copy, null, tint = Palette.muted, modifier = Modifier.size(15.dp))
        Text(if (copied) "Copied" else "Copy", style = Type.small)
    }
}

// ---------------------------------------------------------------------------
// Root

@Composable
fun Root(app: RemoteApp) {
    val focus = LocalFocusManager.current
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    DisposableEffect(lifecycle, focus) {
        val observer = LifecycleEventObserver { _, event ->
            // A retained text field must not reopen the IME when the app returns.
            if (event == Lifecycle.Event.ON_STOP) focus.clearFocus(force = true)
        }
        lifecycle.addObserver(observer)
        onDispose { lifecycle.removeObserver(observer) }
    }
    LaunchedEffect(app.updates.latest?.code, app.screen == Screen.Launch) {
        val release = app.updates.latest
        if (app.screen != Screen.Launch && app.updates.available && release != null && app.updateOffered != release.code) {
            app.updateOffered = release.code
            app.updateAsked = true
        }
    }
    FrostedBox(glassCover(), Modifier.fillMaxSize().background(Palette.background), read = Glass.open > 0 || Glass.menus > 0, publish = true) {
        AnimatedContent(
            app.screen::class, label = "screen",
            // A new step settles into place as the last one fades.
            transitionSpec = { (fadeIn(tween(260, 60)) + scaleIn(tween(320, 60, FastOutSlowInEasing), initialScale = 0.96f)) togetherWith fadeOut(tween(160)) },
        ) { kind ->
            when (kind) {
                Screen.Mode::class -> ModeScreen(app::chooseTarget, app.linked, app.backFromLinking())
                Screen.Servers::class -> ServersScreen(app)
                Screen.LocalSetup::class -> {
                    val status by app.local.status.collectAsState()
                    if (app.linuxOpen) LinuxScreen(app) { app.linuxOpen = false }
                    else LocalSetupScreen(
                        status, app::prepareLocal, app::startLocal, app::switchTarget, app.starting, app.problem,
                        onManageLinux = if (app.local.debianInstalled) ({ app.linuxOpen = true }) else null,
                    )
                }
                Screen.Pair::class -> (app.screen as? Screen.Pair)?.let { PairScreen(app, it) }
                Screen.Chat::class -> ChatScreen(app)
                else -> Box(Modifier.fillMaxSize())
            }
        }
        if (app.screen == Screen.Launch) LaunchScreen { app.started() }
        // Without a connection Settings is out of reach: a new version shows here.
        if (app.screen != Screen.Launch && app.screen != Screen.Chat && app.updates.available && !app.updateLater) {
            UpdateCard(app, Modifier.align(Alignment.BottomCenter))
        }
        if (app.updateAsked) UpdateDialog(app) { app.updateAsked = false }
        if (app.screen != Screen.Launch) app.crashReport?.let { CrashReportDialog(it) { app.crashReport = null } }
    }
}

@Composable
private fun UpdateCard(app: RemoteApp, modifier: Modifier) {
    Row(
        modifier.windowInsetsPadding(WindowInsets.safeDrawing).padding(16.dp).fillMaxWidth()
            .clip(RoundedCornerShape(14.dp)).background(Palette.surface).border(1.dp, Palette.borderSoft, RoundedCornerShape(14.dp))
            .padding(horizontal = 14.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text("1loop ${app.updates.latest?.version} is available", style = Type.body, modifier = Modifier.weight(1f))
        Pill("Later") { app.updateLater = true }
        Pill("Update", primary = true) { app.updateAsked = true }
    }
}

// ---------------------------------------------------------------------------
// Computers on the network

// From Android 17, an app that targets it reaches the devices on the local
// network (a computer on this Wi-Fi, its discovery) only once allowed to.
private fun localNetworkAllowed(context: Context) =
    Build.VERSION.SDK_INT < 37 || context.checkSelfPermission(android.Manifest.permission.ACCESS_LOCAL_NETWORK) == PackageManager.PERMISSION_GRANTED

// Remote desktop: the computers on this Wi-Fi, found or scanned from their
// QR code; Remote server: the HTTPS servers added by address.
@OptIn(androidx.compose.foundation.ExperimentalFoundationApi::class)
@Composable
fun ServersScreen(app: RemoteApp) {
    var adding by remember { mutableStateOf(false) }
    var forgetting by remember { mutableStateOf<Server?>(null) } // a paired one, asked first (#428)
    var settingUp by remember { mutableStateOf(false) } // Add a server: does one run, or how to set one up (#443)
    val desktop = app.target != ExecutionTarget.RemoteServer
    val shown = app.servers.filter { it.desktop == desktop }
    val scanner = rememberLauncherForActivityResult(ScanContract()) { result -> result.contents?.let(app::pairFromLink) }
    val context = LocalContext.current
    var lanAllowed by remember { mutableStateOf(localNetworkAllowed(context)) }
    var lanAsked by remember { mutableStateOf(0) }
    val askLan = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        lanAllowed = granted
        if (granted) app.scan()
    }
    val allowLan = {
        // Android stops asking after two refusals: the setting is then in the app's details.
        if (lanAsked < 2) {
            lanAsked++
            askLan.launch(android.Manifest.permission.ACCESS_LOCAL_NETWORK)
        } else {
            context.startActivity(Intent(android.provider.Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.fromParts("package", context.packageName, null)))
        }
    }
    LaunchedEffect(desktop) { if (desktop && !lanAllowed) allowLan() }
    // Back from the app's settings: allowed there.
    LifecycleResumeEffect(Unit) {
        if (!lanAllowed && localNetworkAllowed(context)) { lanAllowed = true; app.scan() }
        onPauseOrDispose {}
    }
    BackHandler { app.switchTarget() }
    Column(
        Modifier.fillMaxSize().windowInsetsPadding(WindowInsets.safeDrawing).verticalScroll(rememberScrollState())
            .padding(horizontal = 24.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Row(Modifier.fillMaxWidth().padding(top = 8.dp)) {
            RoundButton(Icons.back, Color.Transparent, Palette.muted, description = "Back") { app.switchTarget() }
        }
        Spacer(Modifier.height(8.dp))
        RingMark(64.dp, intro = true)
        Spacer(Modifier.height(20.dp))
        Text(if (desktop) "Remote desktop" else "Remote server", style = Type.headline, textAlign = TextAlign.Center)
        Spacer(Modifier.height(6.dp))
        Text(
            if (desktop) "Pick a computer on this Wi-Fi." else "Add a 1loop server by its HTTPS address.",
            style = Type.small.copy(fontSize = 15.sp), textAlign = TextAlign.Center,
        )
        Spacer(Modifier.height(28.dp))
        Column(Modifier.widthIn(max = 520.dp).fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            for (server in shown) {
                val online = server.key in app.online
                Row(
                    Modifier.fillMaxWidth().clip(RoundedCornerShape(14.dp)).background(Palette.surface)
                        .border(1.dp, Palette.borderSoft, RoundedCornerShape(14.dp))
                        .combinedClickable(onClick = { app.choose(server) }, onLongClick = { forgetting = server })
                        .padding(horizontal = 16.dp, vertical = 14.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Icon(if (desktop) Icons.computer else Icons.server, null, tint = if (online) Palette.text else Palette.faint, modifier = Modifier.size(22.dp))
                    Column(Modifier.weight(1f).padding(horizontal = 14.dp)) {
                        Text(server.name, style = Type.body.copy(fontWeight = FontWeight.Medium), maxLines = 1, overflow = TextOverflow.Ellipsis)
                        Text(
                            server.host + if (online) "" else " · not found", style = Type.caption.copy(color = Palette.muted),
                        )
                    }
                    if (server.paired) {
                        Box(Modifier.size(8.dp).clip(CircleShape).background(Palette.amber))
                        Spacer(Modifier.width(10.dp))
                    }
                    Icon(Icons.chevronRight, null, tint = Palette.faint, modifier = Modifier.size(18.dp))
                }
            }
            if (desktop && !lanAllowed) {
                Text(
                    "1loop needs access to devices on your local network to find and reach your computer on this Wi-Fi.",
                    style = Type.small, textAlign = TextAlign.Center, modifier = Modifier.fillMaxWidth().padding(vertical = 14.dp),
                )
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.Center) {
                    Pill("Allow local network access", primary = true) { allowLan() }
                }
            } else if (desktop && app.scanning) {
                Row(Modifier.fillMaxWidth().padding(vertical = 14.dp), horizontalArrangement = Arrangement.Center, verticalAlignment = Alignment.CenterVertically) {
                    WorkRing("wait", 26.dp)
                    Spacer(Modifier.width(12.dp))
                    Text("Searching the network…", style = Type.small)
                }
            } else if (shown.isEmpty()) {
                Text(
                    if (desktop) "No 1loop found. Open 1loop on your computer, on the same Wi-Fi, and check Settings → Remote."
                    else "No server yet. Add one, or set one up.",
                    style = Type.small, textAlign = TextAlign.Center, modifier = Modifier.fillMaxWidth().padding(vertical = 14.dp),
                )
            }
            if (shown.any { it.paired }) {
                Text(if (desktop) "Long press a computer to forget it." else "Long press a server to forget it.", style = Type.caption, textAlign = TextAlign.Center, modifier = Modifier.fillMaxWidth())
            }
        }
        app.problem?.let { Text(it, style = Type.small.copy(color = Palette.danger), textAlign = TextAlign.Center, modifier = Modifier.padding(top = 14.dp)) }
        forgetting?.let { ForgetServerDialog(app, it) { forgetting = null } }
        Spacer(Modifier.height(24.dp))
        Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            if (desktop) Pill("Search again", icon = Icons.refresh, enabled = !app.scanning) { app.scan() }
            if (desktop) Pill("Add by address", icon = Icons.plus) { adding = true }
            else Pill("Add a server", icon = Icons.plus, primary = true) { settingUp = true }
        }
        if (desktop) {
            Spacer(Modifier.height(10.dp))
            Pill("Scan QR code", primary = true, enabled = !app.busy) {
                scanner.launch(ScanOptions().setDesiredBarcodeFormats(ScanOptions.QR_CODE).setPrompt("Scan the code shown in 1loop on the computer: Settings → Remote → Pair a phone").setBeepEnabled(false).setOrientationLocked(false))
            }
            if (app.busy) {
                Spacer(Modifier.height(12.dp))
                WorkRing("wait", 26.dp)
            }
        }
        Spacer(Modifier.height(32.dp))
    }
    if (adding) AddressSheet(onDone = { adding = false }) { app.addManually(it.first, it.second) }
    if (settingUp) ServerSetupSheet(onDone = { settingUp = false }) { adding = true }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun AddressSheet(onDone: () -> Unit, onAdd: (Pair<String, String>) -> Unit) {
    var address by remember { mutableStateOf("") }
    var fingerprint by remember { mutableStateOf("") }
    val focus = remember { FocusRequester() }
    GlassBackdrop()
    ModalBottomSheet(onDismissRequest = onDone, containerColor = Palette.surface, scrimColor = GlassScrim, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true)) {
        Column(Modifier.padding(horizontal = 24.dp).padding(bottom = 24.dp).imePadding()) {
            Text("Add by address", style = Type.title)
            Spacer(Modifier.height(6.dp))
            Text("HTTPS address and the SHA-256 fingerprint printed in the server console. Leave the fingerprint empty for a publicly trusted certificate, or for a computer: you then check its fingerprint while pairing.", style = Type.small)
            Spacer(Modifier.height(16.dp))
            Field(address, { address = it }, "https://192.168.1.20:47101", KeyboardType.Uri, Modifier.focusRequester(focus))
            Spacer(Modifier.height(12.dp))
            Field(fingerprint, { fingerprint = it }, "Certificate SHA-256 (private server)", KeyboardType.Ascii)
            Spacer(Modifier.height(16.dp))
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                Pill("Connect", primary = true, enabled = address.isNotBlank()) { onAdd(address to fingerprint); onDone() }
            }
        }
    }
    LaunchedEffect(Unit) { focus.requestFocus() }
}

@Composable
fun Field(value: String, onChange: (String) -> Unit, placeholder: String, keyboard: KeyboardType, modifier: Modifier = Modifier, password: Boolean = false) {
    val interaction = remember { MutableInteractionSource() }
    val focused by interaction.collectIsFocusedAsState()
    val border by animateColorAsState(if (focused) Palette.borderHover.copy(alpha = 1f) else Palette.border, tween(160), label = "border")
    BasicTextField(
        value, onChange, modifier.fillMaxWidth(), singleLine = true, textStyle = Type.body,
        cursorBrush = SolidColor(Palette.amber), keyboardOptions = KeyboardOptions(keyboardType = keyboard), interactionSource = interaction,
        visualTransformation = if (password) PasswordVisualTransformation() else VisualTransformation.None,
        decorationBox = { inner ->
            Box(
                Modifier.background(Palette.code, RoundedCornerShape(10.dp)).border(1.dp, border, RoundedCornerShape(10.dp))
                    .padding(horizontal = 14.dp, vertical = 12.dp),
            ) {
                if (value.isEmpty()) Text(placeholder, style = Type.body.copy(color = Palette.faint))
                inner()
            }
        },
    )
}

// ---------------------------------------------------------------------------
// Pairing: the six digits shown on the computer.

@Composable
fun PairScreen(app: RemoteApp, pair: Screen.Pair) {
    var code by remember { mutableStateOf("") }
    val focus = remember { FocusRequester() }
    val back = predictiveBack { app.screen = Screen.Servers }
    Column(
        back.fillMaxSize().windowInsetsPadding(WindowInsets.safeDrawing).imePadding().padding(horizontal = 24.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Row(Modifier.fillMaxWidth().padding(top = 8.dp)) {
            RoundButton(Icons.close, Color.Transparent, Palette.muted, description = "Back") { app.screen = Screen.Servers }
        }
        Spacer(Modifier.height(32.dp))
        RingMark(56.dp)
        Spacer(Modifier.height(20.dp))
        Text("Pair with ${pair.server.name}", style = Type.headline, textAlign = TextAlign.Center)
        Spacer(Modifier.height(8.dp))
        Text(
            if (pair.phone) "On that phone, type this code in 1loop's request and tap Allow:\n${pair.consoleCode}"
            else if (pair.consoleCode.isNotEmpty()) "Approve this phone in 1loop on a device already paired with the server: it asks for ${pair.consoleCode}. Or approve it on the server with:\n${pair.serverCommand}\nThis connects by itself once approved."
            else "Type the code 1loop shows on your computer.",
            style = Type.small.copy(fontSize = 15.sp), textAlign = TextAlign.Center,
        )
        if (pair.server.desktop && pair.server.fingerprint.isNotEmpty()) {
            Spacer(Modifier.height(10.dp))
            Text("The computer must show the same check:\n${fingerprintCheck(pair.server.fingerprint)}", style = Type.small.copy(fontFamily = Type.mono.fontFamily), textAlign = TextAlign.Center)
        }
        Spacer(Modifier.height(32.dp))
        if (pair.consoleCode.isNotEmpty()) {
            if (!pair.phone) CopyChip { pair.serverCommand }
            Spacer(Modifier.height(16.dp))
            Pill("Connect after approval", primary = true, enabled = !app.busy) { app.confirm(pair, pair.consoleCode) }
        } else BasicTextField(
            code, { new -> code = new.filter(Char::isDigit).take(6); if (code.length == 6) app.confirm(pair, code) },
            Modifier.focusRequester(focus), keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number, autoCorrectEnabled = false),
            cursorBrush = SolidColor(Color.Transparent),
            decorationBox = {
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    for (i in 0 until 6) {
                        val filled = i < code.length
                        val active = i == code.length
                        Box(
                            Modifier.size(46.dp, 56.dp).background(Palette.surface, RoundedCornerShape(12.dp))
                                .border(1.dp, if (active) Palette.amber else Palette.border, RoundedCornerShape(12.dp)),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(if (filled) code[i].toString() else "", style = Type.headline.copy(fontWeight = FontWeight.Medium))
                        }
                        if (i == 2) Spacer(Modifier.width(8.dp))
                    }
                }
            },
        )
        Spacer(Modifier.height(20.dp))
        if (app.busy) WorkRing("wait", 28.dp)
        app.problem?.let { Text(it, style = Type.small.copy(color = Palette.danger), textAlign = TextAlign.Center) }
        Spacer(Modifier.height(20.dp))
        Text(
            "A paired phone can send messages and approve commands on ${pair.server.name}.",
            style = Type.caption, textAlign = TextAlign.Center, modifier = Modifier.widthIn(max = 320.dp),
        )
    }
    LaunchedEffect(Unit) { if (pair.consoleCode.isEmpty()) focus.requestFocus() }
    LaunchedEffect(pair) { // connects as soon as the pairing is approved
        while (pair.consoleCode.isNotEmpty()) {
            delay(2000)
            try {
                if (app.awaitApproval(pair)) break
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (failure: Exception) {
                app.problem = failure.message
                break
            }
        }
    }
    LaunchedEffect(app.problem) { if (app.problem != null) code = "" }
}

// ---------------------------------------------------------------------------
// Chats

@Composable
fun ChatScreen(app: RemoteApp) {
    PairingRequestDialog(app) // a device asking to use this phone, or the server
    app.handoffAsk?.let { HandoffDialog(it) } // the chat continues with another model
    SharedFilesDialog(app) // files shared to 1loop from another app
    val page = app.repositoryOpen?.let { ChatPage("repository", it) }
        ?: if (app.searchOpen) ChatPage("search")
        else if (app.usageOpen) ChatPage("usage") // from Settings or from the drawer (#701)
        else if (!app.settingsOpen) ChatPage(if (app.loopyOpen) "loopy" else "chat")
        else if (app.extensionsOpen) ChatPage("extensions")
        else if (app.linuxOpen) ChatPage("linux")
        else ChatPage("settings")
    AnimatedContent(
        page, label = "page",
        // Deeper pages slide in from the right, and back out the way they came.
        transitionSpec = {
            val deeper = targetState.depth > initialState.depth
            val enter = slideInHorizontally(tween(300, easing = FastOutSlowInEasing)) { if (deeper) it / 5 else -it / 5 } + fadeIn(tween(240, 40))
            val exit = slideOutHorizontally(tween(300, easing = FastOutSlowInEasing)) { if (deeper) -it / 10 else it / 10 } + fadeOut(tween(160))
            enter togetherWith exit
        },
    ) { shown ->
        when (shown.name) {
            "repository" -> RepositoryScreen(app, shown.project!!) { app.repositoryOpen = null }
            "extensions" -> ExtensionsScreen(app) { app.extensionsOpen = false }
            "linux" -> LinuxScreen(app) { app.linuxOpen = false }
            "usage" -> UsageScreen(app) { app.usageOpen = false }
            "settings" -> MobileSettings(app) { app.settingsOpen = false }
            "search" -> SearchScreen(app) { app.searchOpen = false }
            "loopy" -> LoopyScreen(app)
            else -> ChatMain(app)
        }
    }
    // Sheets open over a page: outside its animation, shown for the page they belong to.
    if (page.name == "settings" && app.connectionsOpen) ConnectionsSheet(app) { app.connectionsOpen = false }
    if (page.name != "chat") return
    val approval = app.approvals.values.firstOrNull()
    if (approval != null) ApprovalSheet(app, approval)
    val question = app.questions.values.firstOrNull { it.id in app.questionsOpen }
    // A sheet per request: closing one shows the next with its own state, not the last one's Hidden.
    if (approval == null && question != null) key(question.id) { QuestionSheet(app, question) }
    if (app.connectionsOpen) ConnectionsSheet(app) { app.connectionsOpen = false }
    if (app.projectsOpen) ProjectsSheet(app) { app.projectsOpen = false }
}

/** A page of the connected app: the chat, Settings or one of its pages, a project's repository. */
private data class ChatPage(val name: String, val project: String? = null) {
    val depth get() = when (name) { "chat", "loopy" -> 0; "settings", "repository", "search" -> 1; else -> 2 }
}

@Composable
private fun ChatMain(app: RemoteApp) {
    var panel by remember(app.current, app.selectedProject, app.server?.key) { mutableStateOf(false) }
    // The open chat's project, for a theme of its own (#704).
    val workspace = app.chats.firstOrNull { it.id == app.current }?.workspace ?: app.selectedProject
    val project = workspace?.takeIf { it != NO_FOLDER }?.let { app.worktrees[it] ?: it }?.let { "${app.server?.key}|$it" }
    SideEffect { ThemeChoice.project = project }
    BoxWithConstraints(Modifier.fillMaxSize()) {
        if (maxWidth >= 720.dp) {
            Row(Modifier.fillMaxSize()) {
                ChatsPane(app, Modifier.width(300.dp).fillMaxHeight()) {}
                Conversation(app, null, Modifier.weight(1f), panel) { panel = it }
            }
        } else {
            val drawer = rememberDrawerState(DrawerValue.Closed)
            val scope = rememberCoroutineScope()
            BackHandler(drawer.isOpen) { scope.launch { drawer.close() } }
            ModalNavigationDrawer(
                drawerState = drawer,
                gesturesEnabled = drawer.isOpen || !panel,
                drawerContent = {
                    ModalDrawerSheet(drawerContainerColor = Palette.sidebar.copy(alpha = 0.9f), drawerShape = RoundedCornerShape(topEnd = 18.dp, bottomEnd = 18.dp)) {
                        ChatsPane(app, Modifier.fillMaxHeight()) { scope.launch { drawer.close() } }
                    }
                },
            ) {
                // The conversation frosts as the drawer slides over it, following the finger.
                val width = with(LocalDensity.current) { 300.dp.toPx() }
                val cover = { (1f + drawer.currentOffset / width).takeIf { !it.isNaN() }?.coerceIn(0f, 1f) ?: 0f }
                FrostedBox(cover, Modifier.fillMaxSize(), hidden = { width * cover() }) { // the drawer covers its left part
                    Conversation(app, onMenu = { scope.launch { drawer.open() } }, Modifier.fillMaxSize(), panel) { panel = it }
                }
            }
        }
    }
}

@Composable
internal fun NavRow(text: String, icon: ImageVector?, selected: Boolean, running: Boolean = false, onLongClick: (() -> Unit)? = null, longClickLabel: String = "Delete chat", trailing: String? = null, status: String = "", blocked: Boolean = false, chevron: ImageVector? = null, onMore: (() -> Unit)? = null, moreLabel: String = "More", mark: ImageVector? = null, markLabel: String? = null, onClick: () -> Unit) {
    val press = remember { MutableInteractionSource() }
    val fill by animateColorAsState(if (selected) Palette.selected else Color.Transparent, motion(tween(180)), label = "row")
    Row(
        Modifier.pressScale(press, 0.97f).fillMaxWidth().clip(RoundedCornerShape(8.dp)).background(fill)
            .combinedClickable(press, ripple(), onClick = onClick, onLongClick = onLongClick, onLongClickLabel = longClickLabel).padding(horizontal = 10.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (chevron != null) {
            Icon(chevron, null, tint = Palette.faint, modifier = Modifier.size(16.dp))
            Spacer(Modifier.width(6.dp))
        }
        if (icon != null) {
            Icon(icon, null, tint = Palette.text, modifier = Modifier.size(18.dp))
            Spacer(Modifier.width(10.dp))
        }
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(text, style = Type.body.copy(fontSize = 14.sp, color = if (selected) Palette.text else Palette.textSoft), maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
                // The target of a project not on this phone, after its name (Targets.kt).
                mark?.let { Icon(it, markLabel, tint = Palette.muted, modifier = Modifier.padding(start = 6.dp).size(14.dp)) }
            }
            // Its last wrap-up's recap, while the agent is not at work on it.
            if (status.isNotEmpty() && !running) Text(status, style = Type.caption.copy(color = Palette.muted), maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        trailing?.let { Text(it, style = Type.caption, maxLines = 1, modifier = Modifier.padding(start = 8.dp)) }
        if (running) Box(Modifier.padding(start = 8.dp).size(7.dp).clip(CircleShape).background(Palette.amber))
        else if (blocked) Box(Modifier.padding(start = 8.dp).size(8.dp).border(1.5.dp, Palette.amber, CircleShape)) // waits on the user
        // The row's menu, as the desktop's "…": a long press opens it too.
        onMore?.let { more ->
            Icon(
                Icons.more, moreLabel, tint = Palette.faint,
                // Its 28 dp target overlaps the row's padding instead of making the row taller.
                modifier = Modifier.padding(start = 4.dp).layout { measurable, constraints ->
                    val placeable = measurable.measure(constraints.copy(minHeight = 0, maxHeight = Constraints.Infinity))
                    layout(placeable.width, 0) { placeable.place(0, -placeable.height / 2) }
                }.size(28.dp).clip(CircleShape).clickable(onClick = more).padding(5.dp),
            )
        }
    }
}

@Composable
private fun Conversation(app: RemoteApp, onMenu: (() -> Unit)?, modifier: Modifier, panel: Boolean, onPanelChange: (Boolean) -> Unit) {
    val focus = LocalFocusManager.current
    val citeScope = rememberCoroutineScope()
    val context = LocalContext.current
    val meta = app.meta
    val running = meta?.running == true
    var tool by remember { mutableStateOf<Item?>(null) }
    val changePanel by rememberUpdatedState(onPanelChange)
    Box(modifier.pointerInput(panel) {
        if (!panel) {
            val edge = 24.dp.toPx()
            val threshold = 48.dp.toPx()
            awaitEachGesture {
                val down = awaitFirstDown(requireUnconsumed = false)
                // Only claim a leftward edge swipe; leave scrolling and text selection alone.
                if (down.position.x < size.width - edge) return@awaitEachGesture
                var distance = 0f
                val drag = awaitHorizontalTouchSlopOrCancellation(down.id) { change, overSlop ->
                    if (overSlop < 0) {
                        distance = -overSlop
                        change.consume()
                    }
                }
                if (drag != null) {
                    val released = horizontalDrag(drag.id) { change ->
                        distance -= change.positionChange().x
                        change.consume()
                    }
                    if (released && distance >= threshold) {
                        focus.clearFocus()
                        changePanel(true)
                    }
                }
            }
        }
    }) {
    Column(Modifier.fillMaxSize().background(Palette.background).windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal))) {
        // Title bar
        Row(Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
            if (onMenu != null) RoundButton(Icons.chats, Color.Transparent, Palette.muted, description = "Chats", onClick = onMenu)
            Column(Modifier.weight(1f).padding(horizontal = 8.dp)) {
                val title = app.chats.firstOrNull { it.id == app.current }?.title ?: "New chat"
                Text(title, style = Type.body.copy(fontWeight = FontWeight.Medium), maxLines = 1, overflow = TextOverflow.Ellipsis)
                val parent = meta?.takeIf { it.chat == app.current && it.parent.isNotEmpty() }
                if (parent != null && app.connected) Text(
                    "Subchat of ${parent.parentTitle}", style = Type.caption.copy(color = Palette.amber), maxLines = 1, overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.clickable(onClickLabel = "Open the parent chat") { app.open(parent.parent) },
                ) else Text(
                    if (app.connected) app.chatModel?.name ?: app.server?.name.orEmpty() else "Reconnecting to ${app.server?.name}…",
                    style = Type.caption.copy(color = if (app.connected) Palette.faint else Palette.amber), maxLines = 1, overflow = TextOverflow.Ellipsis,
                )
            }
            Box {
                RoundButton(Icons.panel, Color.Transparent, Palette.muted, description = "Panel: tasks, browser, terminal") {
                    focus.clearFocus(force = true)
                    onPanelChange(true)
                }
                // A task in progress: the panel has news.
                if (meta?.todo?.any { it.status == "in_progress" } == true) {
                    Box(Modifier.align(Alignment.TopEnd).padding(top = 8.dp, end = 8.dp).size(7.dp).clip(CircleShape).background(Palette.amber))
                }
            }
            RoundButton(Icons.plus, Color.Transparent, Palette.muted, description = "New chat") { app.open(null) }
        }
        Box(Modifier.weight(1f).fillMaxWidth()) {
            if (app.current == null) Welcome(app) else Transcript(app, running, onCite = { citation ->
                focus.clearFocus(force = true)
                val workspace = app.chats.firstOrNull { it.id == app.current }?.workspace ?: app.selectedProject ?: app.workspace
                // Code: the file, its lines marked, in the panel's Files tab.
                fun show() {
                    app.fileFocus = citation
                    onPanelChange(true)
                }
                if (citation.start > 0) show() else citeScope.launch {
                    // Not text (an image, a program…): the phone's app for it.
                    val preview = try { app.filePreview(workspace, citation.path) } catch (cancelled: kotlinx.coroutines.CancellationException) { throw cancelled } catch (failure: Exception) { null }
                    if (preview == null || !(preview.optBoolean("binary") || preview.optBoolean("image"))) return@launch show()
                    try { app.openWithApp(workspace, citation.path) } catch (cancelled: kotlinx.coroutines.CancellationException) { throw cancelled } catch (failure: Exception) {
                        android.widget.Toast.makeText(context, failure.message ?: "The file did not open.", android.widget.Toast.LENGTH_LONG).show()
                    }
                }
            }) { item ->
                // A task list update opens the panel on Tasks, not its raw call (#702).
                if (todoTool(item.tool)) {
                    focus.clearFocus(force = true)
                    app.panelFocus = "tasks"
                    onPanelChange(true)
                } else tool = item
            }
        }
        Composer(app, running)
    }
    // The panel slides in from the right, over the chat, as on the computer.
    val panelContext = app.current ?: "home:" + (app.selectedProject ?: app.workspace)
    var shownContext by remember { mutableStateOf(panelContext) }
    if (panel) shownContext = panelContext
    AnimatedVisibility(
        panel,
        // Opaque and only moved: no transparency to composite at each frame.
        enter = slideInHorizontally(tween(300, easing = CssEase)) { it },
        exit = slideOutHorizontally(tween(240, easing = CssEase)) { it },
    ) {
        PanelScreen(app, shownContext) { onPanelChange(false) }
    }
    }
    // The call as it is now: a running command's output keeps arriving.
    tool?.let { shown -> ToolSheet(app, app.items.firstOrNull { shown.id.isNotEmpty() && it.id == shown.id } ?: shown) { tool = null } }
}

@Composable
private fun Welcome(app: RemoteApp) {
    Column(Modifier.fillMaxSize().padding(24.dp), verticalArrangement = Arrangement.Center, horizontalAlignment = Alignment.CenterHorizontally) {
        RingMark(60.dp, intro = true)
        Spacer(Modifier.height(18.dp))
        Text("What shall we build today?", style = Type.headline, textAlign = TextAlign.Center)
        Spacer(Modifier.height(4.dp))
        Text("Your project. Your model. One loop.", style = Type.small.copy(fontSize = 15.sp))
    }
}

/** The error row of a turn the user stopped, as every engine writes it (agent.StoppedText). */
private const val STOPPED_TEXT = "Response stopped."

@Composable
private fun BoxScope.Transcript(app: RemoteApp, running: Boolean, onCite: (Citation) -> Unit, onTool: (Item) -> Unit) {
    // The list and following live in the app (#686): a Transcript composed
    // again (back from Settings, a rotation) takes up where it was.
    val list = app.transcript
    var follow by app::followEnd
    val items = app.items
    val lastUser by remember { derivedStateOf { items.indexOfLast { it.kind == "user" } } }
    var editing by remember { mutableStateOf<Pair<Int, String>?>(null) } // a user message being edited: its index in the whole chat
    var comparing by remember { mutableStateOf<String?>(null) } // a compaction note being compared
    // Following the newest line until the reader scrolls up, like the desktop.
    // Only a scroll that ends decides it: the first value is no scroll at all,
    // and a list composed again is not at its end yet.
    LaunchedEffect(list) {
        snapshotFlow { list.isScrollInProgress }.drop(1).collect { scrolling -> if (!scrolling) follow = !list.canScrollForward }
    }
    // Scrolled near the top of a long chat: the page before it, the view kept
    // on the same message. Not while following the end: a chat shown again
    // (back from sleep, reconnected) starts at the top for a moment, and
    // loading the earlier page then would leave the view on an old message.
    LaunchedEffect(list) {
        snapshotFlow { list.firstVisibleItemIndex }.collect { first ->
            if (first <= 2 && app.firstItem > 0 && !follow) {
                val offset = list.firstVisibleItemScrollOffset
                val added = app.loadEarlier()
                if (added > 0) list.scrollToItem(first + added, offset)
            }
        }
    }
    val tail by remember { derivedStateOf { items.size to (items.lastOrNull()?.text?.length ?: 0) } }
    // Steered while the agent works: greyed at the end until the agent takes them in.
    // Queued ones wait in the tray above the composer (QueueTray) for the task's end (#433).
    val pending = app.meta?.steer.orEmpty()
    LaunchedEffect(tail, running, app.meta?.label, pending.size, follow) {
        if (follow && items.isNotEmpty()) list.scrollToItem(items.size + 1 + pending.size, 0)
    }
    // Items from fresh on arrived after the chat opened; older ones loaded above reset it.
    var fresh by remember(app.current) { mutableIntStateOf(items.size) }
    val appeared = remember(app.current) { mutableSetOf<Int>() }
    val first = items.firstOrNull()
    LaunchedEffect(first) { fresh = items.size; appeared.clear() }
    var referencing by remember { mutableStateOf<String?>(null) } // an issue or pull request cited, being read (#698)
    referencing?.let { ref ->
        // #12 is the project's repository: the chat's project, a worktree's own.
        val workspace = app.chats.firstOrNull { it.id == app.current }?.workspace ?: app.selectedProject ?: app.workspace
        ReferenceSheet(app, app.worktrees[workspace] ?: workspace, ref) { referencing = null }
    }
    val endsTurnSet = remember(items) {
        val set = HashSet<Int>()
        var seenAssistant = false
        for (i in items.lastIndex downTo 0) {
            when (items[i].kind) {
                "user" -> seenAssistant = false
                "assistant" -> {
                    if (!seenAssistant) set.add(i)
                    seenAssistant = true
                }
            }
        }
        set
    }
    val answeredWrapUps = remember(items) {
        val map = HashMap<Int, WrapUp>()
        for (i in items.indices) {
            if (items[i].kind == "user" && items[i].fromId.isEmpty()) {
                WrapUp.answered(items, i)?.let { map[i] = it }
            }
        }
        map
    }
    LazyColumn(
        state = list, modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(horizontal = 16.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        itemsIndexed(
            items,
            key = { index, item -> if (item.id.isNotEmpty()) "${item.id}:${app.firstItem + index}" else "${app.firstItem + index}:${item.kind}" },
            contentType = { _, item -> item.kind },
        ) { index, item ->
            // A message that arrives while the chat is on screen rises into place; those already there do not move.
            val rise = remember { index >= fresh && appeared.add(index) }
            Box(Modifier.fillMaxWidth().appear(rise), contentAlignment = Alignment.TopCenter) {
                Box(Modifier.widthIn(max = 760.dp).fillMaxWidth()) {
                    when (item.kind) {
                        "user" -> if (item.fromId.isNotEmpty()) FromChatCard(item) { app.open(item.fromId) } else Column {
                            // The question this message answers stays above it.
                            answeredWrapUps[index]?.let { NextStepCard(it, null, item.text); Spacer(Modifier.height(12.dp)) }
                            UserBubble(item, images = { if (item.images > 0) ItemImages(app, app.firstItem + index, item.images) }) {
                                MessageActions(app, item, running) { editing = app.firstItem + index to item.text }
                            }
                        }
                        "assistant" -> Column {
                            Markdown(item.text, onCite = onCite, onRef = { referencing = it })
                            // One Copy per finished answer: under its last text, not while it runs.
                            if (index in endsTurnSet && !(running && index > lastUser)) {
                                Row(verticalAlignment = Alignment.CenterVertically) {
                                    CopyChip { answerText(items, index) }
                                    MessageActions(app, item, running) { app.retryMessage(index) }
                                }
                            }
                        }
                        "tool" -> if (!WrapUp.isTool(item.tool)) Column { // a wrap_up is drawn as the next-step card
                            ToolRow(item) { onTool(item) }
                            if (item.tool == "imagegen" && item.state == "running") {
                                Row(
                                    Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp))
                                        .background(Palette.code).padding(20.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(12.dp),
                                ) {
                                    WorkRing("wait", 28.dp)
                                    Text("Creating your image…", style = Type.body)
                                }
                            }
                            // What the tool showed the model (a screenshot), as Codex shows it.
                            if (item.images > 0) ItemImages(app, app.firstItem + index, item.images, Modifier.padding(start = 32.dp, top = 2.dp))
                        }
                        "error" -> Column {
                            // The user's Stop (agent.StoppedText) is not a failure (#687).
                            Text(item.text, style = Type.body.copy(color = if (item.text == STOPPED_TEXT) Palette.muted else Palette.danger))
                            if (!(running && index > lastUser)) MessageActions(app, item, running) { app.retryMessage(index) }
                        }
                        "note" -> Column(Modifier.fillMaxWidth(), horizontalAlignment = Alignment.CenterHorizontally) {
                            Text(
                                liveNote(item), style = Type.caption, textAlign = TextAlign.Center,
                                // Another chat's report opens that chat.
                                modifier = Modifier.fillMaxWidth().then(
                                    if (item.fromId.isEmpty()) Modifier else Modifier.clickable(onClickLabel = "Open the chat") { app.open(item.fromId) }
                                ),
                            )
                            // A compaction of 1loop's: its context before and after (#697).
                            if (compactionNote(item)) Text(
                                "Compare", style = Type.caption.copy(color = Palette.amber),
                                modifier = Modifier.clip(RoundedCornerShape(8.dp)).clickable { comparing = item.text }.padding(horizontal = 8.dp, vertical = 4.dp),
                            )
                        }
                    }
                }
        
            }
        }
        // The turn's next-step card, under its last message until the user answers.
        val live = WrapUp.live(items, app.firstItem)
        val liveChat = app.current
        if (live != null) item {
            Box(Modifier.widthIn(max = 760.dp).fillMaxWidth()) {
                NextStepCard(
                    live, onReply = { if (liveChat != null) app.reply(liveChat, it) else app.send(it) },
                    onClose = liveChat?.let { chat -> { app.dismissNextStep(chat, live.index) } },
                )
            }
        }
        item {
            AnimatedVisibility(
                running,
                enter = fadeIn(motion(tween(180))) + expandVertically(motion(tween(180, easing = CssEase))),
                exit = fadeOut(motion(tween(140))) + shrinkVertically(motion(tween(180, easing = CssEase))),
            ) {
                Row(Modifier.widthIn(max = 760.dp).fillMaxWidth().padding(top = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                    WorkRing(app.meta?.mark?.ifEmpty { "wait" } ?: "wait", 38.dp)
                    Spacer(Modifier.width(12.dp))
                    // Each new activity rises in as the last one rises out.
                    AnimatedContent(
                        app.meta?.label.orEmpty(), label = "status",
                        transitionSpec = {
                            (slideInVertically(motion(tween(180, easing = CssEase))) { it / 3 } + fadeIn(motion(tween(180)))) togetherWith
                                (slideOutVertically(motion(tween(180, easing = CssEase))) { -it / 3 } + fadeOut(motion(tween(120))))
                        },
                    ) { label ->
                        Text(label, style = Type.body.copy(color = Palette.muted), maxLines = 2, overflow = TextOverflow.Ellipsis)
                    }
                }
            }
        }
        items(pending.size) { i ->
            Box(Modifier.widthIn(max = 760.dp).fillMaxWidth()) { PendingBubble(pending[i], running) }
        }
    }
    TranscriptFade(list)
    JumpToEnd(shown = !follow && list.canScrollForward) { follow = true } // the effect above scrolls
    editing?.let { (index, text) -> EditSheet(text, onSend = { app.editMessage(index, it) }) { editing = null } }
    comparing?.let { note -> app.current?.let { chat -> CompactionSheet(app, chat, note) { comparing = null } } }
}

// The jump to the end (#692, the desktop's #605): while the conversation is
// scrolled up, a small round down arrow sits just above the composer, at its
// right end. A tap brings the conversation back to its end and follows the
// live answer again.
@Composable
private fun BoxScope.JumpToEnd(shown: Boolean, onJump: () -> Unit) {
    AnimatedVisibility(
        shown, modifier = Modifier.align(Alignment.BottomEnd).padding(end = 16.dp, bottom = 10.dp),
        enter = fadeIn(motion(tween(160))) + scaleIn(motion(tween(160)), initialScale = 0.8f),
        exit = fadeOut(motion(tween(120))),
    ) {
        RoundButton(
            Icons.arrowDown, Palette.surface, Palette.muted, description = "Jump to the end",
            modifier = Modifier.border(1.dp, Palette.border, CircleShape), size = 34.dp, iconSize = 16.dp, onClick = onJump,
        )
    }
}

// The conversation fades under the composer instead of a hard edge, while
// more of it lies below: scrolled to the end, nothing is hidden and nothing
// is veiled. The fade waits a moment before it comes in: an answer being
// written grows a frame before the view follows it, which must not flicker.
@Composable
private fun BoxScope.TranscriptFade(list: LazyListState) {
    val more = list.canScrollForward
    val shown = animateFloatAsState(if (more) 1f else 0f, if (more) tween(160, delayMillis = 90) else tween(120), label = "fade")
    val fade = remember { Brush.verticalGradient(listOf(Color.Transparent, Palette.background)) }
    // Drawn, not recomposed, at each frame of the transition.
    Box(Modifier.align(Alignment.BottomCenter).fillMaxWidth().height(18.dp).drawBehind { if (shown.value > 0f) drawRect(fade, alpha = shown.value) })
}

private fun answerText(items: List<Item>, index: Int): String {
    val parts = mutableListOf<String>()
    var i = index
    while (i >= 0 && items[i].kind != "user") {
        if (items[i].kind == "assistant" && items[i].text.isNotBlank()) parts.add(0, items[i].text.trim())
        i--
    }
    return parts.joinToString("\n\n")
}

/** A message sent while the agent works: greyed until the agent takes it in at its next step. */
@Composable
private fun PendingBubble(text: String, running: Boolean) {
    Column(Modifier.fillMaxWidth(), horizontalAlignment = Alignment.End) {
        Box(Modifier.widthIn(max = 560.dp).fillMaxWidth(0.85f), contentAlignment = Alignment.CenterEnd) {
            Text(
                text,
                style = Type.body.copy(color = Palette.muted),
                modifier = Modifier.background(Palette.raised.copy(alpha = 0.5f), RoundedCornerShape(18.dp))
                    .border(1.dp, Palette.borderSoft, RoundedCornerShape(18.dp)).padding(horizontal = 14.dp, vertical = 10.dp),
            )
        }
        Text(
            if (running) "Sent at the next step" else "Not sent yet",
            style = Type.caption.copy(color = Palette.faint), modifier = Modifier.padding(top = 4.dp, end = 4.dp),
        )
    }
}

@Composable
private fun UserBubble(item: Item, images: @Composable () -> Unit = {}, actions: @Composable () -> Unit) {
    Column(Modifier.fillMaxWidth(), horizontalAlignment = Alignment.End) {
        images()
        for (name in item.files) Row(
            Modifier.padding(top = 6.dp).clip(RoundedCornerShape(10.dp)).background(Palette.raised)
                .border(1.dp, Palette.border, RoundedCornerShape(10.dp)).padding(horizontal = 10.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Icon(Icons.document, null, tint = Palette.muted, modifier = Modifier.size(16.dp))
            Text(name, style = Type.small.copy(color = Palette.text), maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.widthIn(max = 220.dp).padding(start = 8.dp))
        }
        if (item.text.isNotEmpty()) Box(Modifier.widthIn(max = 560.dp).fillMaxWidth(0.85f).padding(top = if (item.images > 0 || item.files.isNotEmpty()) 6.dp else 0.dp), contentAlignment = Alignment.CenterEnd) {
            Text(
                item.text,
                style = Type.body,
                modifier = Modifier.background(Palette.raised, RoundedCornerShape(18.dp)).padding(horizontal = 14.dp, vertical = 10.dp),
            )
        }
        Row(verticalAlignment = Alignment.CenterVertically) {
            if (item.text.isNotEmpty()) CopyChip { item.text }
            actions()
        }
    }
}

@Composable
private fun ToolRow(item: Item, onClick: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(8.dp)).clickable(onClick = onClick).padding(horizontal = 8.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(Icons.forTool(item.tool, item.verb), null, tint = Palette.muted, modifier = Modifier.size(16.dp))
        Spacer(Modifier.width(8.dp))
        Text(item.verb, style = Type.body.copy(fontSize = 14.sp, color = Palette.muted))
        Spacer(Modifier.width(6.dp))
        Text(
            item.target, style = if (item.mono) Type.mono else Type.body.copy(fontSize = 14.sp), maxLines = 1,
            overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false),
        )
        // The call's outcome (+3 −1, 2 s, Failed) slides in beside it as it ends.
        AnimatedVisibility(
            item.meta.isNotEmpty(),
            enter = fadeIn(motion(tween(180))) + slideInHorizontally(motion(tween(180, easing = CssEase))) { -it / 4 },
            exit = fadeOut(motion(tween(120))),
        ) {
            Text(item.meta, style = Type.caption.copy(fontSize = 12.5.sp, color = toneColor(item.tone)), maxLines = 1, modifier = Modifier.padding(start = 10.dp))
        }
    }
}

private fun toneColor(tone: String) = when (tone) {
    "amber" -> Palette.amber
    "danger" -> Palette.danger
    "added" -> Palette.added
    else -> Palette.faint
}

// ---------------------------------------------------------------------------
// Composer: Send when idle; while the task runs, Send queues the message for
// the next turn and the arrow steers it into the current task.

@Composable
private fun Composer(app: RemoteApp, running: Boolean) {
    val project = app.selectedProject
    // Each conversation has its own draft, saved as it is typed, and its undo history.
    val draft = app.draftKey(project)
    var value by remember(draft, app.draftRevision) { mutableStateOf(app.drafts.get(draft).let { TextFieldValue(it, TextRange(it.length)) }) }
    var steps by remember(draft) { mutableIntStateOf(0) } // recomposes the undo and redo buttons
    val text = value.text
    fun edit(next: TextFieldValue) {
        if (next.text != value.text) {
            app.drafts.history(draft).record(value.text)
            app.drafts.save(draft, next.text)
            steps++
        }
        value = next
    }
    fun walk(back: Boolean) {
        val restored = (if (back) app.drafts.undo(draft, value.text) else app.drafts.redo(draft, value.text)) ?: return
        value = TextFieldValue(restored, TextRange(restored.length))
        steps++
    }
    var models by remember { mutableStateOf(false) }
    // The message box as a tall editor over the chat, its lines numbered (#33):
    // the same draft; sending it, its button or Back put it back.
    var editor by remember { mutableStateOf(false) }
    BackHandler(enabled = editor) { editor = false }
    var textLayout by remember { mutableStateOf<TextLayoutResult?>(null) }
    val editorScroll = rememberScrollState()
    // An "@" mention being typed: the chat's mentions, asked once the menu opens.
    val typing = mentionTyped(value)
    var mentions by remember(app.current, app.server) { mutableStateOf<List<Mention>?>(null) }
    var mentionsFailed by remember(app.current, app.server) { mutableStateOf(false) } // asked again at the next "@"
    // A mention picked with the keyboard closed: the field takes the focus
    // back with the cursor after it (a tap would put it before the space).
    val promptFocus = remember { FocusRequester() }
    val keyboard = LocalSoftwareKeyboardController.current
    LaunchedEffect(typing != null, app.current, app.server) {
        if (typing != null && mentions == null) {
            mentionsFailed = false
            runCatching { app.mentions(app.current) }.onSuccess { mentions = it }.onFailure { mentionsFailed = true }
        }
    }
    // Another chat may be in another project: keep only the files its message can carry.
    // An open chat is judged by its own workspace, once known; a new one by the project chosen.
    val chatWorkspace = app.current?.let { id -> app.chats.firstOrNull { it.id == id }?.workspace }
    LaunchedEffect(app.current, chatWorkspace, project) {
        when {
            app.current == null -> app.retainAttachments(draft, project ?: app.workspace)
            chatWorkspace != null -> app.retainAttachments(draft, chatWorkspace)
            // Not listed yet: nothing is removed on a guess.
        }
    }
    val interaction = remember { MutableInteractionSource() }
    val focused by interaction.collectIsFocusedAsState()
    val border by animateColorAsState(if (focused) Palette.borderHover else Palette.overlay.copy(alpha = 0.11f), tween(160), label = "card")
    Column(
        Modifier.fillMaxWidth().then(if (editor) Modifier.fillMaxHeight() else Modifier)
            .animateContentSize(tween(280, easing = FastOutSlowInEasing))
            .navigationBarsPadding().imePadding().padding(horizontal = 12.dp).padding(bottom = 10.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        val meta = app.meta
        if (typing != null && !mentionsFailed) {
            val matches = mentions?.let { matchMentions(it, typing.second) }
            if (matches == null || matches.isNotEmpty()) {
                MentionTray(matches) {
                    edit(completeMention(value, typing.first, it.name))
                    promptFocus.requestFocus()
                    keyboard?.show()
                }
            }
        }
        if (meta != null && meta.queue.isNotEmpty()) QueueTray(app, meta)
        // The chat's question waits here, above the composer; Answer opens its sheet.
        app.current?.let { app.questions[it] }?.takeIf { it.id !in app.questionsOpen }?.let { request ->
            QuestionTray(request) { app.questionsOpen.add(request.id) }
        }
        app.problem?.let { Text(it, style = Type.small.copy(color = Palette.danger), modifier = Modifier.padding(bottom = 6.dp)) }
        // The desktop's context line: the project and the computer.
        Row(Modifier.widthIn(max = 760.dp).fillMaxWidth().padding(bottom = 4.dp), verticalAlignment = Alignment.CenterVertically) {
            ProjectChip(app, project) {
                app.selectProject(it) // the files picked stay with this project's draft
            }
            Spacer(Modifier.width(4.dp))
            TargetChip(app)
        }
        Column(
            // Focused, the card lifts in a soft amber glow.
            Modifier.widthIn(max = 760.dp).fillMaxWidth().then(if (editor) Modifier.weight(1f) else Modifier)
                .shadow(animateDpAsState(if (focused) 14.dp else 0.dp, tween(220), label = "glow").value, RoundedCornerShape(18.dp), ambientColor = Palette.amber, spotColor = Palette.amber)
                .background(Palette.surface, RoundedCornerShape(18.dp))
                // Glass catching the light: a sheen over its upper half, a hairline edge.
                .background(Brush.verticalGradient(listOf(Palette.overlay.copy(alpha = 0.06f), Color.Transparent)), RoundedCornerShape(18.dp))
                .border(1.dp, border, RoundedCornerShape(18.dp)).padding(start = 14.dp, end = 8.dp, top = 6.dp, bottom = 8.dp),
        ) {
            val staged = app.staged(draft)
            if (staged.isNotEmpty()) AttachmentTray(app, staged)
            Row(if (editor) Modifier.weight(1f) else Modifier) {
                // Open, the text and its line numbers scroll together.
                Row(Modifier.weight(1f).then(if (editor) Modifier.verticalScroll(editorScroll) else Modifier)) {
                    if (editor) LineGutter(text, textLayout)
                    BasicTextField(
                        value, ::edit,
                        Modifier.weight(1f).padding(top = 8.dp, bottom = 6.dp, end = 6.dp).focusRequester(promptFocus).onPreviewKeyEvent { event ->
                            // A hardware keyboard: Ctrl+Z, Ctrl+Y and Ctrl+Shift+Z, as on the desktop.
                            if (event.type != KeyEventType.KeyDown || !event.isCtrlPressed) false
                            else when {
                                event.key == Key.Z && !event.isShiftPressed -> { walk(true); true }
                                event.key == Key.Y || (event.key == Key.Z && event.isShiftPressed) -> { walk(false); true }
                                else -> false
                            }
                        },
                        textStyle = Type.body, cursorBrush = SolidColor(Palette.amber), maxLines = if (editor) Int.MAX_VALUE else 8, interactionSource = interaction,
                        onTextLayout = { textLayout = it },
                        decorationBox = { inner ->
                            Box {
                                if (text.isEmpty()) Text(if (running) "Queue a message…" else "Describe what you want to build…", style = Type.body.copy(color = Palette.faint))
                                inner()
                            }
                        },
                    )
                }
                RoundButton(
                    if (editor) Icons.collapseEditor else Icons.expandEditor, Color.Transparent, Palette.faint, size = 30.dp, iconSize = 15.dp,
                    description = if (editor) "Back to the message box" else "Expand the editor",
                    modifier = Modifier.padding(top = 2.dp),
                ) {
                    editor = !editor
                    promptFocus.requestFocus()
                }
            }
            Row(verticalAlignment = Alignment.CenterVertically) {
                // The chips take what the buttons leave, and the buttons sit
                // against the right edge: a long model name shrinks, not them.
                Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically) {
                    if (app.attachmentsEnabled) {
                        AttachButton(app, project) // the media sheet (MediaSheet.kt)
                    }
                    ApprovalChip(app)
                    Spacer(Modifier.width(4.dp))
                    ModelChip(app, onClick = { models = true }, modifier = Modifier.weight(1f, fill = false))
                }
                run {
                    val history = steps.let { app.drafts.history(draft) } // read again at each step
                    if (history.undo.isNotEmpty()) RoundButton(Icons.undo, Color.Transparent, Palette.muted, size = 32.dp, iconSize = 17.dp, description = "Undo") { walk(true) }
                    if (history.redo.isNotEmpty()) RoundButton(Icons.redo, Color.Transparent, Palette.muted, size = 32.dp, iconSize = 17.dp, description = "Redo") { walk(false) }
                }
                // Not while a file is still on its way, or one failed and is still listed.
                val staged = app.staged(draft)
                val blocked = staged.any { it.sending || it.problem != null }
                val ready = !blocked && (text.isNotBlank() || staged.isNotEmpty())
                val send = { mode: String ->
                    if (ready) {
                        app.send(text, mode, project)
                        // Sent: the draft empties, Undo still brings the text back.
                        app.drafts.history(draft).record(text, merge = false)
                        app.drafts.save(draft, "")
                        value = TextFieldValue("")
                        steps++
                        editor = false
                    }
                }
                if (running) {
                    if (ready) {
                        // With text, the right end sends as it always does, here
                        // queueing for when the task ends (#433); Stop steps aside so
                        // that a tap where Send usually is never stops the run (#688).
                        // The arrow joins the running task at its next step, shown greyed until then.
                        RoundButton(Icons.close, Palette.raised, Palette.text, size = 36.dp, iconSize = 18.dp, description = "Stop") { app.stop() }
                        Spacer(Modifier.width(8.dp))
                        RoundButton(Icons.arrowTurn, Palette.raised, Palette.text, size = 36.dp, iconSize = 18.dp, description = "Steer: send at the next step") { send("steer") }
                        Spacer(Modifier.width(8.dp))
                        RoundButton(Icons.send, Palette.amber, Palette.ink, size = 36.dp, description = "Queue: send when the task ends") { send("queue") }
                    } else {
                        RoundButton(Icons.close, Palette.text, Palette.ink, size = 36.dp, iconSize = 18.dp, description = "Stop") { app.stop() }
                    }
                } else {
                    RoundButton(Icons.send, if (ready) Palette.amber else Palette.raised, if (ready) Palette.ink else Palette.faint, size = 36.dp, description = "Send") { send("send") }
                }
            }
        }
    }
    if (models) ModelSheet(app) { models = false }
}

// The project a new chat starts in; an open chat shows its own.
@Composable
private fun ProjectChip(app: RemoteApp, chosen: String?, onChoose: (String) -> Unit) {
    var open by remember { mutableStateOf(false) }
    val chat = app.chats.firstOrNull { it.id == app.current }
    val path = chat?.workspace ?: chosen ?: app.selectedProject ?: app.workspace
    Box {
        Row(
            Modifier.clip(RoundedCornerShape(8.dp)).clickable(enabled = chat == null && (app.projects.isNotEmpty() || app.projectManagement)) { open = true }
                .padding(horizontal = 6.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Icon(Icons.folder, null, tint = Palette.muted, modifier = Modifier.size(16.dp))
            Spacer(Modifier.width(6.dp))
            val machine = app.machineOf(path.takeIf { it != NO_FOLDER })
            Text(app.folderName(path) + (machine?.let { " · on ${it.label}" } ?: ""), style = Type.small, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.widthIn(max = 220.dp))
        }
        if (open) GlassMenuOpen()
        DropdownMenu(open, { open = false }, containerColor = Color.Transparent, modifier = Modifier.glassMenu(Palette.popover), border = GlassEdge, shape = GlassMenuShape) {
            for (p in app.projects) DropdownMenuItem(
                text = { Text(projectName(p) + (app.machineOf(p)?.let { " · on ${it.label}" } ?: ""), style = Type.body) },
                onClick = { onChoose(p); open = false },
                leadingIcon = { Icon(if (p == path) Icons.check else Icons.folder, null, tint = Palette.muted, modifier = Modifier.size(16.dp)) },
            )
            DropdownMenuItem(
                text = { Text("No folder", style = Type.body) },
                onClick = { onChoose(NO_FOLDER); open = false },
                leadingIcon = { Icon(if (path == NO_FOLDER) Icons.check else Icons.folder, null, tint = Palette.muted, modifier = Modifier.size(16.dp)) },
            )
            if (app.projectManagement) DropdownMenuItem(text = { Text("Add project…", style = Type.body) }, onClick = { open = false; app.projectsOpen = true })
        }
    }
}

// The target a new chat runs on: another linked one can be picked, which
// opens it with the same choice of folder when it has it (no folder stays
// no folder). An open chat stays on its own.
@Composable
private fun TargetChip(app: RemoteApp) {
    var open by remember { mutableStateOf(false) }
    val here = app.server
    val icon = { kind: TargetKind -> when (kind) { TargetKind.Phone -> Icons.phone; TargetKind.Desktop -> Icons.computer; TargetKind.Server -> Icons.server } }
    val others = app.linked.filter { it.key != here?.key }
    Box {
        Row(
            Modifier.clip(RoundedCornerShape(8.dp)).clickable(enabled = app.current == null && others.isNotEmpty()) { open = true }
                .padding(horizontal = 6.dp, vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Icon(icon(here?.targetKind ?: TargetKind.Desktop), null, tint = Palette.muted, modifier = Modifier.size(15.dp))
            Spacer(Modifier.width(6.dp))
            Text(if (here?.localPhone == true) "This phone" else here?.name.orEmpty(), style = Type.small, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        if (open) GlassMenuOpen()
        DropdownMenu(open, { open = false }, containerColor = Color.Transparent, modifier = Modifier.glassMenu(Palette.popover), border = GlassEdge, shape = GlassMenuShape) {
            for (target in others) DropdownMenuItem(
                text = { Text(target.name + if (app.reaches[target.key] == Reach.Offline) " · ${offlineMark(target.kind)}" else "", style = Type.body) },
                onClick = {
                    open = false
                    app.clearAttachments() // sent to this target's folder
                    app.openOn(target.key, app.selectedProject.takeIf { it == NO_FOLDER })
                },
                leadingIcon = { Icon(icon(target.kind), null, tint = Palette.muted, modifier = Modifier.size(16.dp)) },
            )
        }
    }
}

@Composable
private fun QueueTray(app: RemoteApp, meta: Meta) {
    Column(
        Modifier.widthIn(max = 728.dp).fillMaxWidth().background(Palette.popover, RoundedCornerShape(topStart = 12.dp, topEnd = 12.dp))
            .border(1.dp, Palette.borderSoft, RoundedCornerShape(topStart = 12.dp, topEnd = 12.dp)).padding(horizontal = 12.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Text(queueTitle(meta), style = Type.caption.copy(color = Palette.muted))
        meta.queue.forEachIndexed { i, q ->
            QueueLine(q, i + 1) {
                RoundButton(Icons.send, Color.Transparent, Palette.muted, size = 32.dp, iconSize = 16.dp, description = if (meta.running) "Steer: send at the next step" else "Send now") { app.editQueue("send_now", i) }
                RoundButton(Icons.close, Color.Transparent, Palette.muted, size = 32.dp, iconSize = 16.dp, description = "Remove from the queue") { app.editQueue("remove", i) }
            }
        }
    }
}

@Composable
private fun QuestionTray(request: Questions, onOpen: () -> Unit) {
    Row(
        Modifier.widthIn(max = 728.dp).fillMaxWidth().background(Palette.popover, RoundedCornerShape(topStart = 12.dp, topEnd = 12.dp))
            .border(1.dp, Palette.borderHover, RoundedCornerShape(topStart = 12.dp, topEnd = 12.dp)).padding(start = 12.dp, end = 8.dp, top = 6.dp, bottom = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(
            request.questions.firstOrNull()?.text ?: "1loop has a question", style = Type.body.copy(fontSize = 14.sp, color = Palette.muted),
            maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f),
        )
        Spacer(Modifier.width(8.dp))
        Pill("Answer", primary = true, onClick = onOpen)
    }
}

@Composable
private fun QueueLine(text: String, number: Int?, actions: @Composable () -> Unit = {}) {
    Row(verticalAlignment = Alignment.CenterVertically) {
        Box(Modifier.size(20.dp).clip(CircleShape).background(if (number == null) Color.Transparent else Palette.border), contentAlignment = Alignment.Center) {
            if (number == null) Icon(Icons.arrowTurn, null, tint = Palette.amber, modifier = Modifier.size(15.dp))
            else Text("$number", style = Type.caption.copy(fontSize = 11.sp, color = Palette.muted))
        }
        Spacer(Modifier.width(10.dp))
        Text(text.replace('\n', ' '), style = Type.body.copy(fontSize = 14.sp, color = Palette.muted), maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
        actions()
    }
}

/** What waits, and whether it goes by itself: after a stop or a restart it waits for the user. */
internal fun queueTitle(meta: Meta): String =
    if (meta.running) "${meta.queue.size} queued for the next turn" else "Queue paused · ${meta.queue.size} waiting"

// ---------------------------------------------------------------------------
// Sheets

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun ToolSheet(app: RemoteApp, item: Item, onDone: () -> Unit) {
    val args = remember(item.args) { runCatching { JSONObject(item.args) }.getOrDefault(JSONObject()) }
    GlassBackdrop()
    ModalBottomSheet(onDismissRequest = onDone, containerColor = Palette.surface, scrimColor = GlassScrim, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true)) {
        Column(Modifier.verticalScroll(rememberScrollState()).padding(horizontal = 20.dp).padding(bottom = 28.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Icon(Icons.forTool(item.tool, item.verb), null, tint = Palette.text, modifier = Modifier.size(20.dp))
                Spacer(Modifier.width(10.dp))
                Text(if (item.tool == "shell") "${item.verb} a command" else "${item.verb} ${item.target}", style = Type.title)
            }
            Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                val (status, color) = when {
                    item.state == "pending" -> "Awaiting your approval" to Palette.amber
                    item.state == "running" -> "Running…" to Palette.amber
                    item.failed == "Stopped" -> "Stopped before it finished" to Palette.muted
                    item.failed.isNotEmpty() -> item.meta.ifEmpty { "Failed" } to Palette.danger
                    item.tool == "shell" -> "Exit 0" to Palette.added
                    else -> "Done" to Palette.added
                }
                Text(status, style = Type.small.copy(color = color))
                if (item.diff.isNotEmpty() && item.failed.isEmpty() && item.meta.isNotEmpty()) Text(item.meta, style = Type.small.copy(color = Palette.added))
                if (item.millis > 0) Text(elapsed(item.millis), style = Type.small)
            }
            if (item.questions.isNotEmpty()) QuestionsPreview(item.questions, item.state != "done")
            else if (item.tool != "shell" && item.args.isNotBlank()) CodeWell(toolPreviewText(item.args), "Arguments", wrap = true)
            val at = app.items.indexOf(item)
            if (item.images > 0 && at >= 0) ItemImages(app, app.firstItem + at, item.images)
            val running = item.state != "done"
            when (item.tool) {
                "shell" -> {
                    CodeWell(args.optString("command"), "Command", wrap = true)
                    Section("Output", item.text, if (running) "Waiting for the result…" else "No output")
                }
                "edit_file", "apply_patch" -> if (item.diff.isNotEmpty()) CodeWell(item.diff, "Changes", diff = true) else Text("No diff recorded", style = Type.small)
                "read_file" -> {
                    val hideImageText = item.verb.startsWith("Look") && (
                        item.text.isBlank() ||
                            (item.images > 0 && item.text.trim().startsWith("Showing binary file of type image/", ignoreCase = true))
                    )
                    if (!hideImageText) Section("Content", item.text, if (running) "Waiting for the result…" else "Empty file") // a picture has no text (#815)
                }
                "list_directory" -> Section("Entries", item.text, if (running) "Waiting for the result…" else "Empty directory")
                "memory" -> if (item.diff.isNotEmpty()) CodeWell(item.diff, "Changes", diff = true) else Section("Memory", item.text, if (running) "Waiting for the result…" else "Nothing saved")
                else -> if (item.questions.isEmpty()) Section("Output", item.text, "No output") // a question call: its answers are above
            }
            if (item.failed.isNotEmpty() && item.failed != "Stopped") CodeWell(item.failed, "Error", wrap = true)
        }
    }
}

@Composable
private fun Section(name: String, text: String, empty: String) {
    if (text.isEmpty()) Text(empty, style = Type.small.copy(color = Palette.faint)) else CodeWell(toolPreviewText(text.trimEnd()), name, wrap = true)
}

private fun elapsed(ms: Long) = when {
    ms < 1000 -> "$ms ms"
    ms < 60000 -> String.format(Locale.ROOT, "%.1f s", ms / 1000.0).replace(".0 s", " s")
    else -> "${ms / 60000}m ${(ms / 1000 % 60).toString().padStart(2, '0')}s"
}

// The model's questions, one at a time: each option a choice card, then the
// user's own words in the "Other" field; the send button says what is still
// missing until every question has an answer.
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun QuestionSheet(app: RemoteApp, request: Questions) {
    val state = rememberModalBottomSheetState(skipPartiallyExpanded = true, confirmValueChange = { true })
    val title = app.chats.firstOrNull { it.id == request.chat }?.title.orEmpty()
    val draft = app.questionDraft(request) // survives the sheet being set aside
    val index = draft.page.coerceIn(0, (request.questions.size - 1).coerceAtLeast(0))
    val question = request.questions.getOrNull(index) ?: return
    // Closing (swipe, back, outside tap) puts the questions back above the
    // composer: the run keeps waiting for them.
    GlassBackdrop()
    ModalBottomSheet(onDismissRequest = { app.questionsOpen.remove(request.id) }, sheetState = state, containerColor = Palette.surface, scrimColor = GlassScrim) {
        Column(Modifier.verticalScroll(rememberScrollState()).padding(horizontal = 20.dp).padding(bottom = 24.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                WorkRing("approval", 34.dp)
                Spacer(Modifier.width(12.dp))
                Column {
                    Text(if (request.questions.size > 1) "1loop has questions" else "1loop has a question", style = Type.title)
                    Text(title, style = Type.caption.copy(color = Palette.muted), maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
            QuestionPage(request, question, index, draft)
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp), verticalAlignment = Alignment.CenterVertically) {
                if (index > 0) Pill("Back") { draft.page = index - 1 }
                Spacer(Modifier.weight(1f))
                if (index + 1 < request.questions.size) Pill("Next") { draft.page = index + 1 }
                val missing = draft.firstMissing(request)
                // Until all are answered it names what is missing, and takes the user there.
                Pill(draft.sendLabel(request), primary = missing < 0) {
                    if (missing >= 0) draft.page = missing else app.answer(request, draft.answers(request))
                }
            }
        }
    }
}

/** A question: its header as a tag and its place among the others, the question, its options and Other. */
@Composable
private fun QuestionPage(request: Questions, question: Question, index: Int, draft: QuestionDraft) {
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            if (question.header.isNotEmpty()) Tag(question.header, Palette.muted, Palette.selected)
            Spacer(Modifier.weight(1f))
            if (request.questions.size > 1) Text("${index + 1}/${request.questions.size}", style = Type.caption.copy(color = Palette.muted))
        }
        Text(question.text, style = Type.body.copy(fontWeight = FontWeight.SemiBold))
        Text(if (question.multiSelect) "Pick any that apply, or add your own" else "Pick one, or write your own", style = Type.caption.copy(color = Palette.faint))
        val chosen = draft.picked[question.id].orEmpty()
        for (option in question.options) {
            val (label, recommended) = recommendedLabel(option.label)
            ChoiceCard(option.label in chosen, question.multiSelect, onClick = { draft.pick(question, option.label) }) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(label, style = Type.body.copy(fontSize = 14.5.sp), modifier = Modifier.weight(1f, fill = false))
                    if (recommended) Tag("Recommended", Palette.amber, Palette.amber.copy(alpha = 0.14f))
                }
                if (option.description.isNotEmpty()) Text(option.description, style = Type.caption.copy(color = Palette.muted))
            }
        }
        val own = draft.others[question.id].orEmpty()
        val focus = remember { FocusRequester() }
        ChoiceCard(own.isNotBlank(), question.multiSelect, onClick = { focus.requestFocus() }) {
            Field(own, { draft.write(question, it) }, "Other: type your own answer", KeyboardType.Text, Modifier.focusRequester(focus))
        }
    }
}

/** A small rounded label: a question's header, the Recommended badge. */
@Composable
fun Tag(text: String, ink: Color, fill: Color) {
    Text(
        text, style = Type.caption.copy(fontSize = 11.sp, color = ink, fontWeight = FontWeight.SemiBold),
        modifier = Modifier.clip(RoundedCornerShape(6.dp)).background(fill).padding(horizontal = 7.dp, vertical = 2.dp),
    )
}

/** An option: a radio (a checkbox on a multi-select) beside its content, lit with the accent once picked. */
@Composable
fun ChoiceCard(picked: Boolean, multi: Boolean, onClick: () -> Unit, content: @Composable ColumnScope.() -> Unit) {
    val shape = RoundedCornerShape(10.dp)
    Row(
        Modifier.fillMaxWidth().clip(shape).background(if (picked) Palette.amber.copy(alpha = 0.10f) else Palette.code)
            .border(1.dp, if (picked) Palette.amber else Palette.border, shape)
            .clickable(onClick = onClick).padding(horizontal = 12.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        ChoiceMark(picked, multi)
        Spacer(Modifier.width(12.dp))
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp), content = content)
    }
}

@Composable
private fun ChoiceMark(picked: Boolean, multi: Boolean) {
    val shape = if (multi) RoundedCornerShape(4.dp) else CircleShape
    Box(
        Modifier.size(18.dp).clip(shape).background(if (multi && picked) Palette.amber else Color.Transparent)
            .border(1.5.dp, if (picked) Palette.amber else Palette.borderHover, shape),
        contentAlignment = Alignment.Center,
    ) {
        when {
            multi && picked -> Icon(Icons.check, null, tint = Palette.ink, modifier = Modifier.size(14.dp))
            picked -> Box(Modifier.size(9.dp).clip(CircleShape).background(Palette.amber))
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun ApprovalSheet(app: RemoteApp, approval: Approval) {
    var reviewing by remember(approval.id) { mutableStateOf(false) }
    if (reviewing) return ReviewSheet(app, approval) { reviewing = false }
    // Only Deny or Allow close it: a hidden sheet left in place would block every touch.
    val state = rememberModalBottomSheetState(skipPartiallyExpanded = true, confirmValueChange = { it != SheetValue.Hidden })
    val title = app.chats.firstOrNull { it.id == approval.chat }?.title.orEmpty()
    GlassBackdrop()
    ModalBottomSheet(onDismissRequest = {}, sheetState = state, containerColor = Palette.surface, scrimColor = GlassScrim) {
        Column(Modifier.verticalScroll(rememberScrollState()).padding(horizontal = 20.dp).padding(bottom = 24.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                WorkRing("approval", 34.dp)
                Spacer(Modifier.width(12.dp))
                Column {
                    Text(approval.title, style = Type.title)
                    Text(title, style = Type.caption.copy(color = Palette.muted), maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
            // Named after the target: a server or this phone may run it, not always a computer (#689).
            Text(app.server?.name?.let { "1loop needs your approval to do this on $it." } ?: "1loop needs your approval to do this.", style = Type.small)
            CodeWell(approval.preview, "Preview", diff = approval.preview.startsWith("---"))
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp, Alignment.End)) {
                Pill("Deny") { app.answer(approval, false) }
                // An edit: its files read whole and changed before approving (#690).
                if (approval.review) Pill("Review…") { reviewing = true }
                Pill("Allow", primary = true) { app.answer(approval, true) }
            }
        }
    }
}

// Edit (a user message) or Retry (a reply), and the arrows between versions,
// as on the desktop; only when the computer offers them and no reply runs.
@Composable
private fun MessageActions(app: RemoteApp, item: Item, running: Boolean, onAction: () -> Unit) {
    if (!app.messageVersions || running) return
    val user = item.kind == "user"
    ActionChip(if (user) Icons.pencil else Icons.arrowTurn, if (user) "Edit" else "Retry", onAction)
    item.versions?.takeIf { it.total > 1 }?.let { versions ->
        Row(verticalAlignment = Alignment.CenterVertically) {
            Icon(
                Icons.back, "Previous version", tint = if (versions.current > 1) Palette.muted else Palette.faint,
                modifier = Modifier.size(28.dp).clip(RoundedCornerShape(6.dp))
                    .clickable(enabled = versions.current > 1) { app.switchVersion(versions.anchor, -1) }.padding(6.dp),
            )
            Text("${versions.current}/${versions.total}", style = Type.small)
            Icon(
                Icons.chevronRight, "Next version", tint = if (versions.current < versions.total) Palette.muted else Palette.faint,
                modifier = Modifier.size(28.dp).clip(RoundedCornerShape(6.dp))
                    .clickable(enabled = versions.current < versions.total) { app.switchVersion(versions.anchor, 1) }.padding(6.dp),
            )
        }
    }
}

@Composable
private fun ActionChip(icon: ImageVector, label: String, onClick: () -> Unit) {
    Row(
        Modifier.clip(RoundedCornerShape(6.dp)).clickable(onClick = onClick).padding(horizontal = 8.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Icon(icon, null, tint = Palette.muted, modifier = Modifier.size(15.dp))
        Text(label, style = Type.small)
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun EditSheet(original: String, onSend: (String) -> Unit, onDone: () -> Unit) {
    var text by remember { mutableStateOf(original) }
    val focus = remember { FocusRequester() }
    GlassBackdrop()
    ModalBottomSheet(onDismissRequest = onDone, containerColor = Palette.surface, scrimColor = GlassScrim, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true)) {
        Column(Modifier.padding(horizontal = 24.dp).padding(bottom = 24.dp).imePadding()) {
            Text("Edit message", style = Type.title)
            Spacer(Modifier.height(6.dp))
            Text("Sends it as a new version; the earlier one stays reachable with the arrows. Its attachments are kept.", style = Type.small)
            Spacer(Modifier.height(16.dp))
            BasicTextField(
                text, { text = it }, Modifier.fillMaxWidth().focusRequester(focus).background(Palette.code, RoundedCornerShape(10.dp))
                    .border(1.dp, Palette.border, RoundedCornerShape(10.dp)).padding(horizontal = 14.dp, vertical = 12.dp),
                textStyle = Type.body, cursorBrush = SolidColor(Palette.amber), maxLines = 10,
            )
            Spacer(Modifier.height(16.dp))
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                Pill("Cancel", onClick = onDone)
                Spacer(Modifier.width(10.dp))
                Pill("Send", primary = true, enabled = text.isNotBlank() && text != original) { onSend(text.trim()); onDone() }
            }
        }
    }
    LaunchedEffect(Unit) { focus.requestFocus() }
}

internal fun toolPreviewText(text: String): String = runCatching {
    when {
        text.trimStart().startsWith("{") -> JSONObject(text).toString(2)
        text.trimStart().startsWith("[") -> org.json.JSONArray(text).toString(2)
        else -> text
    }
}.getOrDefault(text)

/** Another chat's message: a card under its sender's title, which opens the sender, apart from the user's own bubbles (no Edit, no Retry). */
@Composable
private fun FromChatCard(item: Item, onOpen: () -> Unit) {
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Column(
            Modifier.fillMaxWidth().clip(RoundedCornerShape(14.dp)).background(Palette.code)
                .border(1.dp, Palette.borderSoft, RoundedCornerShape(14.dp)).padding(12.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Text(
                "From the chat “${item.fromTitle}”", style = Type.caption.copy(color = Palette.amber), maxLines = 1, overflow = TextOverflow.Ellipsis,
                modifier = Modifier.clickable(onClickLabel = "Open the chat that sent it", onClick = onOpen),
            )
            Text(item.text, style = Type.body)
        }
        CopyChip { item.text }
    }
}

// The open editor's line numbers: a line that wraps over several rows has its
// number on its first row, read from the text's own layout.
@Composable
private fun LineGutter(text: String, layout: TextLayoutResult?) {
    val lines = text.split('\n')
    val digits = lines.size.toString().length.coerceAtLeast(2)
    Box(Modifier.width((digits * 9 + 12).dp).padding(top = 8.dp)) {
        if (layout == null) return@Box
        var offset = 0
        lines.forEachIndexed { index, line ->
            val row = layout.getLineForOffset(offset.coerceAtMost(text.length))
            val top = layout.getLineTop(row).toInt()
            Text(
                "${index + 1}", style = Type.body.copy(color = Palette.faint, fontFamily = FontFamily.Monospace), textAlign = TextAlign.End, maxLines = 1,
                modifier = Modifier.fillMaxWidth().padding(end = 8.dp).offset { IntOffset(0, top) },
            )
            offset += line.length + 1
        }
    }
}
