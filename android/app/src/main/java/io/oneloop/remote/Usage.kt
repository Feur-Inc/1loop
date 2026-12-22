// SPDX-License-Identifier: MPL-2.0

package io.oneloop.remote

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Icon
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import org.json.JSONArray
import org.json.JSONObject
import java.net.URLEncoder
import java.text.SimpleDateFormat
import java.util.Locale

// Settings → Usage: where the tokens and the money went, as the desktop's
// Usage page shows it (internal/ui/usage_page.go), from the ledger of the
// computer or the server the agent runs on (internal/usage, GET /api/usage).

data class UsageTotals(
    // Long: a heavy user's tokens pass Int's 2.1 billion over all time.
    val calls: Int, val input: Long, val output: Long, val cacheRead: Long, val cacheWrite: Long, val reasoning: Long,
    val cost: Double, val planCost: Double, val unpriced: Long,
) {
    val total get() = input + output + cacheRead + cacheWrite

    companion object {
        fun from(o: JSONObject?) = UsageTotals(
            o?.optInt("calls") ?: 0, o?.optLong("in") ?: 0, o?.optLong("out") ?: 0, o?.optLong("cr") ?: 0, o?.optLong("cw") ?: 0,
            o?.optLong("rs") ?: 0, o?.optDouble("cost", 0.0) ?: 0.0, o?.optDouble("planCost", 0.0) ?: 0.0, o?.optLong("unpriced") ?: 0,
        )
    }
}

data class UsageRow(val key: String, val label: String, val detail: String, val totals: UsageTotals, val previous: UsageTotals?)

/** One subscription window and its pace, worded by the computer (internal/usage/limits.go). Times in epoch milliseconds. */
data class UsageLimit(
    val connection: String, val name: String, val window: String, val hours: Double,
    val start: Long, val reset: Long, val checked: Long, val left: Double, val even: Double, val leftAtReset: Double, val emptyAt: Long?,
    val points: List<Pair<Long, Double>>, val title: String, val status: String, val statusText: String,
    val advice: String, val budget: String, val resetText: String, val days: List<UsageLimitDay>,
) {
    companion object {
        internal fun time(text: String?): Long? =
            if (text.isNullOrEmpty()) null else runCatching { java.time.OffsetDateTime.parse(text).toInstant().toEpochMilli() }.getOrNull()

        internal fun points(points: org.json.JSONArray?): List<Pair<Long, Double>> =
            (0 until (points?.length() ?: 0)).mapNotNull { i -> points!!.getJSONObject(i).let { p -> time(p.optString("t"))?.let { it to p.optDouble("left", 0.0) } } }

        fun from(o: JSONObject): UsageLimit {
            return UsageLimit(
                o.optString("connection"), o.optString("name"), o.optString("window"), o.optDouble("hours", 0.0),
                time(o.optString("start")) ?: 0, time(o.optString("reset")) ?: 0, time(o.optString("checked")) ?: 0,
                o.optDouble("left", 0.0), o.optDouble("even", 0.0), o.optDouble("leftAtReset", 0.0), time(o.optString("emptyAt")),
                points(o.optJSONArray("points")),
                o.optString("title"), o.optString("status"), o.optString("statusText"), o.optString("advice"), o.optString("budget"), o.optString("resetText"),
                o.optJSONArray("days").let { a ->
                    (0 until (a?.length() ?: 0)).map { i ->
                        a!!.getJSONObject(i).let { d -> UsageLimitDay(d.optString("label"), d.optDouble("used", 0.0), d.optDouble("even", 0.0), d.optDouble("plan", 0.0), d.optBoolean("today"), d.optBoolean("ahead")) }
                    }
                },
            )
        }
    }
}

/** Every account's windows of one length added together, on 100% for each account (usage.AllLimit). */
data class UsageAllLimit(
    val limit: UsageLimit, // its words and bounds, as one account's
    val total: Double, val nextName: String, val recorded: List<Pair<Long, Double>>, val forecast: List<Pair<Long, Double>>,
    val evenPace: List<Pair<Long, Double>>, val accounts: List<UsageAllAccount>,
) {
    companion object {
        fun from(o: JSONObject): UsageAllLimit {
            val base = UsageLimit.from(o)
            val now = UsageLimit.time(o.optString("now")) ?: 0
            return UsageAllLimit(
                base.copy(reset = UsageLimit.time(o.optString("end")) ?: 0, checked = now),
                o.optDouble("total", 100.0), o.optString("nextName"),
                UsageLimit.points(o.optJSONArray("recorded")), UsageLimit.points(o.optJSONArray("forecast")), UsageLimit.points(o.optJSONArray("evenPace")),
                o.optJSONArray("accounts").let { a ->
                    (0 until (a?.length() ?: 0)).map { i ->
                        a!!.getJSONObject(i).let { UsageAllAccount(it.optString("name"), it.optDouble("left", 0.0), it.optDouble("even", 0.0), it.optString("status"), it.optString("resetText")) }
                    }
                },
            )
        }
    }
}

data class UsageAllAccount(val name: String, val left: Double, val even: Double, val status: String, val resetText: String)

/** One calendar day of a window: used, an even share, and the most to use for it to last (usage.LimitDay). */
data class UsageLimitDay(val label: String, val used: Double, val even: Double, val plan: Double, val today: Boolean, val ahead: Boolean)

data class UsageReport(
    val period: String, val offset: Int, val group: String, val label: String, val from: String, val to: String,
    val totals: UsageTotals, val rows: List<UsageRow>, val days: List<Pair<String, Double>>, val dayTokens: List<Long>,
    val compareLabel: String?, val compare: UsageTotals?, val paceSpent: Double, val paceProjected: Double, val paceDay: Int, val paceDays: Int,
    val pricesAsOf: String, val limits: List<UsageLimit>, val allLimits: List<UsageAllLimit>,
) {
    companion object {
        fun from(o: JSONObject): UsageReport {
            val rows = o.optJSONArray("rows")
            val days = o.optJSONArray("days")
            val pace = o.optJSONObject("pace")
            val compare = o.optJSONObject("compare")
            return UsageReport(
                o.optString("period"), o.optInt("offset"), o.optString("group"), o.optString("label"),
                o.optString("from"), o.optString("to"), UsageTotals.from(o.optJSONObject("totals")),
                (0 until (rows?.length() ?: 0)).map { i ->
                    rows!!.getJSONObject(i).let { UsageRow(it.optString("key"), it.optString("label"), it.optString("detail"), UsageTotals.from(it), it.optJSONObject("previous")?.let(UsageTotals::from)) }
                },
                (0 until (days?.length() ?: 0)).map { i -> days!!.getJSONObject(i).let { it.optString("date") to it.optDouble("cost", 0.0) } },
                (0 until (days?.length() ?: 0)).map { i -> days!!.getJSONObject(i).optLong("tokens") },
                compare?.optString("label"), compare?.optJSONObject("totals")?.let(UsageTotals::from),
                pace?.optDouble("spent", 0.0) ?: 0.0, pace?.optDouble("projected", 0.0) ?: 0.0, pace?.optInt("day") ?: 0, pace?.optInt("days") ?: 0,
                o.optString("pricesAsOf"),
                o.optJSONArray("limits").let { a -> (0 until (a?.length() ?: 0)).map { i -> UsageLimit.from(a!!.getJSONObject(i)) } },
                o.optJSONArray("allLimits").let { a -> (0 until (a?.length() ?: 0)).map { i -> UsageAllLimit.from(a!!.getJSONObject(i)) } },
            )
        }
    }
}

/** A cost as the desktop writes it (usage.Money). */
fun money(cost: Double): String = when {
    cost == 0.0 -> "$0"
    cost < 0.01 -> "<$0.01"
    cost < 100 -> String.format(Locale.US, "$%.2f", cost)
    else -> String.format(Locale.US, "$%.0f", cost)
}

/** Tokens as the desktop counts them (usage.Count): 950, 12.3k, 4.1M. */
fun tokenCount(n: Long): String = when {
    n < 1000 -> "$n"
    n < 1_000_000 -> String.format(Locale.US, "%.1f", n / 1e3).removeSuffix(".0") + "k"
    else -> String.format(Locale.US, "%.1f", n / 1e6).removeSuffix(".0") + "M"
}

private fun costText(totals: UsageTotals) =
    if (totals.cost == 0.0 && totals.unpriced > 0) "${tokenCount(totals.total)} tokens" else money(totals.cost)

private fun change(now: Double, before: Double): String {
    if (before <= 0 || now == before) return ""
    val percent = (now - before) / before * 100
    return String.format(Locale.US, " · %+.0f%%", percent)
}

private fun breakdown(t: UsageTotals): String = buildList {
    add("${tokenCount(t.input)} in"); add("${tokenCount(t.output)} out")
    if (t.cacheRead > 0) add("${tokenCount(t.cacheRead)} cached")
    if (t.cacheWrite > 0) add("${tokenCount(t.cacheWrite)} cache writes")
    if (t.reasoning > 0) add("${tokenCount(t.reasoning)} reasoning")
}.joinToString(", ")

/** A chat's line under its context breakdown, from its meta's "spent" (usage.ChatSpend.Text). */
fun spentText(o: JSONObject?): String {
    o ?: return ""
    fun amount(t: UsageTotals) = when {
        t.cost == 0.0 && t.unpriced > 0 -> "${tokenCount(t.total)} tokens, no known price"
        t.planCost > 0 && t.planCost >= t.cost * 0.99 -> money(t.cost) + " API-equivalent"
        else -> money(t.cost)
    }
    val own = UsageTotals.from(o)
    var text = "Spent in this chat: " + amount(own)
    if (own.calls > 0) text += " · ${tokenCount(own.total)} tokens in ${own.calls} model calls"
    o.optJSONObject("subchats")?.let { text += " · its subchats: " + amount(UsageTotals.from(it)) }
    return text
}

data class ModelPrice(
    val input: Double,
    val output: Double,
    val cacheRead: Double = 0.0,
    val cacheWrite: Double = 0.0,
) {
    fun toJson(): JSONObject = JSONObject().apply {
        put("in", input)
        put("out", output)
        if (cacheRead > 0.0) put("cacheRead", cacheRead)
        if (cacheWrite > 0.0) put("cacheWrite", cacheWrite)
    }

    companion object {
        fun from(o: JSONObject?) = o?.let {
            ModelPrice(
                it.optDouble("in", 0.0),
                it.optDouble("out", 0.0),
                it.optDouble("cacheRead", 0.0),
                it.optDouble("cacheWrite", 0.0),
            )
        }
    }
}

data class UsagePriceRow(
    val model: String,
    val price: ModelPrice?,
    val shipped: ModelPrice?,
    val custom: Boolean,
    val listed: Boolean,
) {
    companion object {
        fun listFrom(array: JSONArray): List<UsagePriceRow> =
            (0 until array.length()).mapNotNull { i ->
                array.optJSONObject(i)?.let { o ->
                    UsagePriceRow(
                        o.optString("model"),
                        ModelPrice.from(o.optJSONObject("price")),
                        ModelPrice.from(o.optJSONObject("shipped")),
                        o.optBoolean("custom", false),
                        o.optBoolean("listed", false),
                    )
                }
            }
    }
}

private fun priceNumber(value: Double): String {
    val text = String.format(Locale.US, "%.4f", value).trimEnd('0').trimEnd('.')
    return if (text.isEmpty() || text == "-0") "0" else text
}

private fun priceSummary(price: ModelPrice): String = buildList {
    add("$${priceNumber(price.input)} in")
    add("$${priceNumber(price.output)} out")
    if (price.cacheRead > 0.0) add("$${priceNumber(price.cacheRead)} cached")
    if (price.cacheWrite > 0.0) add("$${priceNumber(price.cacheWrite)} cache write")
}.joinToString(" · ")

private fun rowSubtitle(row: UsageRow): String = buildList {
    if (row.detail.isNotEmpty()) add(row.detail)
    add("${tokenCount(row.totals.total)} tokens")
    val read = row.totals.input + row.totals.cacheRead + row.totals.cacheWrite
    if (row.totals.cacheRead > 0 && read > 0) {
        add("${percent(100.0 * row.totals.cacheRead / read)} cached")
    }
    add(if (row.totals.calls == 1) "1 call" else "${row.totals.calls} calls")
}.joinToString(" · ")

suspend fun RemoteApp.usageReport(period: String, offset: Int, group: String, chat: String = "", compare: Int? = null): UsageReport {
    var query = "period=$period&group=$group"
    if (offset != 0) query += "&offset=$offset"
    if (chat.isNotEmpty()) query += "&chat=" + URLEncoder.encode(chat, "UTF-8")
    if (compare != null) query += "&compare=$compare"
    return UsageReport.from(extensionsCall("/api/usage?$query"))
}

suspend fun RemoteApp.usagePrices(): List<UsagePriceRow> =
    UsagePriceRow.listFrom(extensionsArray("/api/usage/prices"))

suspend fun RemoteApp.refreshUsagePrices(): List<UsagePriceRow> =
    UsagePriceRow.listFrom(extensionsArray("/api/usage/prices/refresh", post = true, timeout = 30000))

suspend fun RemoteApp.saveUsagePrice(model: String, price: ModelPrice?): List<UsagePriceRow> {
    val body = JSONObject().put("model", model)
    if (price != null) body.put("price", price.toJson()) else body.put("price", JSONObject.NULL)
    return UsagePriceRow.listFrom(extensionsArray("/api/usage/prices", post = true, body = body))
}

private val periodNames = listOf("day" to "Today", "week" to "Week", "month" to "Month", "all" to "All time")
private val groupNames = listOf("day" to "Day", "model" to "Model", "connection" to "Connection", "project" to "Project", "branch" to "Branch", "chat" to "Chat")

@Composable
private fun Chip(text: String, selected: Boolean, onClick: () -> Unit) {
    val shape = RoundedCornerShape(50)
    Box(
        Modifier.clip(shape).background(if (selected) Palette.selected else Color.Transparent, shape)
            .border(1.dp, if (selected) Palette.borderHot else Palette.border, shape).clickable(onClick = onClick)
            .height(36.dp).padding(horizontal = 14.dp),
        contentAlignment = Alignment.Center,
    ) { Text(text, style = Type.small.copy(color = if (selected) Palette.text else Palette.muted, fontWeight = FontWeight.Medium)) }
}

@Composable
private fun UsageCard(content: @Composable ColumnScope.() -> Unit) {
    Column(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(14.dp)).background(Palette.surface)
            .border(1.dp, Palette.borderSoft, RoundedCornerShape(14.dp)).padding(horizontal = 16.dp, vertical = 14.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) { content() }
}

@Composable
fun UsageScreen(app: RemoteApp, onBack: () -> Unit) {
    var period by rememberSaveable { mutableStateOf("month") }
    var offset by rememberSaveable { mutableIntStateOf(0) }
    var group by rememberSaveable { mutableStateOf("model") }
    var comparing by rememberSaveable { mutableStateOf(false) }
    var chat by remember { mutableStateOf<UsageRow?>(null) } // a chat whose turns are open
    var showPrices by rememberSaveable { mutableStateOf(false) }
    var pricesVersion by rememberSaveable { mutableIntStateOf(0) }
    // One account's subscription windows at a time, a tab per account, as on the desktop (#701, #415).
    var account by rememberSaveable { mutableStateOf("") }
    var report by remember { mutableStateOf<UsageReport?>(null) }
    var problem by remember { mutableStateOf<String?>(null) }
    if (showPrices) {
        UsagePricesScreen(app) {
            showPrices = false
            pricesVersion++
        }
        return
    }
    val leave = { if (chat != null) chat = null else onBack() }
    val back = predictiveBack(onBack = leave)
    LaunchedEffect(period, offset, group, comparing, chat, app.server?.key, pricesVersion) {
        problem = null
        report = try {
            val open = chat
            if (open != null) app.usageReport(period, offset, "turn", chat = open.key)
            else app.usageReport(period, offset, group, compare = if (comparing && period != "all") offset - 1 else null)
        } catch (e: CancellationException) { throw e } catch (e: Exception) {
            problem = e.message ?: "The usage could not be read."
            null
        }
    }
    Column(back.fillMaxSize().background(Palette.background).windowInsetsPadding(WindowInsets.safeDrawing)) {
        Row(Modifier.padding(12.dp), verticalAlignment = Alignment.CenterVertically) {
            RoundButton(Icons.back, Color.Transparent, Palette.muted, description = "Back", onClick = leave)
            Text(chat?.label ?: "Usage", style = Type.title, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f).padding(start = 12.dp, end = 8.dp))
            if (chat == null) {
                Chip("Prices", false) { showPrices = true }
            }
        }
        LazyColumn(Modifier.weight(1f), contentPadding = PaddingValues(horizontal = 16.dp, vertical = 4.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            // Whose usage this is: the target's chats and accounts, not this phone's others (#701, a37604c).
            if (chat == null) app.server?.let { target ->
                item {
                    Text(
                        if (target.localPhone) "The chats run on this phone, and its accounts' subscription limits."
                        else "The chats run on ${target.name}, and its accounts' subscription limits.",
                        style = Type.caption.copy(color = Palette.muted),
                    )
                }
            }
            val limits = report?.limits.orEmpty()
            if (chat == null && limits.isNotEmpty()) {
                val accounts = limits.groupBy { it.connection }
                val all = report?.allLimits.orEmpty() // none from a computer too old to add them
                val together = all.isNotEmpty() && (account.isEmpty() || account == ALL_ACCOUNTS)
                val shownAccount = account.takeIf { it in accounts } ?: accounts.keys.first()
                item {
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        Text("Subscription limits", style = Type.title.copy(fontSize = 15.sp))
                        Text("How much of each subscription window is left, and the pace that makes it last until it resets.", style = Type.caption.copy(color = Palette.muted))
                    }
                }
                if (accounts.size > 1) item {
                    Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        if (all.isNotEmpty()) Chip("All", together) { account = ALL_ACCOUNTS }
                        for ((id, windows) in accounts) Chip(windows.first().name.ifEmpty { "Subscription" }, !together && id == shownAccount) { account = id }
                    }
                }
                if (together) item(key = "limits/all") { AllLimitsCard(all) }
                else item(key = "limits/$shownAccount") { LimitsCard(accounts.getValue(shownAccount)) }
            }
            if (chat == null) item { Text("Spend", style = Type.title.copy(fontSize = 15.sp), modifier = Modifier.padding(top = if (limits.isEmpty()) 0.dp else 8.dp)) }
            if (chat == null) item {
                Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    for ((id, name) in periodNames) Chip(name, period == id) { period = id; offset = 0 }
                }
            }
            val shown = report
            if (chat == null && period != "all") item {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    RoundButton(Icons.back, Color.Transparent, Palette.muted, description = "Earlier", size = 36.dp) { offset-- }
                    Text(shown?.label ?: "", style = Type.body.copy(fontWeight = FontWeight.SemiBold), modifier = Modifier.padding(horizontal = 4.dp))
                    if (offset < 0) RoundButton(Icons.chevronRight, Color.Transparent, Palette.muted, description = "Later", size = 36.dp) { offset++ }
                    Spacer(Modifier.weight(1f))
                    Chip("Compare", comparing) { comparing = !comparing }
                }
            }
            problem?.let { item { Text(it, style = Type.small.copy(color = Palette.danger)) } }
            if (shown == null) {
                if (problem == null) item { Text("Loading…", style = Type.small) }
                return@LazyColumn
            }
            item { UsageSummary(shown) }
            if (chat == null) item { UsageChart(shown) }
            if (chat == null) item {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text("Where it went", style = Type.title.copy(fontSize = 15.sp))
                    Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        for ((id, name) in groupNames) Chip(name, group == id) { group = id }
                    }
                }
            } else item { Text("Turns, latest first", style = Type.title.copy(fontSize = 15.sp)) }
            if (shown.rows.isEmpty()) item { Text(if (chat == null) "No model calls in this period." else "No turns in this period.", style = Type.small) }
            items(shown.rows, key = { it.key + "/" + it.label }) { row ->
                val opens = chat == null && shown.group == "chat" && row.key.isNotEmpty()
                Row(
                    Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(Palette.surface)
                        .border(1.dp, Palette.borderSoft, RoundedCornerShape(12.dp))
                        .then(if (opens) Modifier.clickable { chat = row } else Modifier).padding(horizontal = 14.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                        Text(row.label, style = Type.body, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        if (chat != null) {
                            val calls = (if (row.totals.calls == 1) "1 model call" else "${row.totals.calls} model calls") + " · "
                            Text(calls + listOf(row.detail, breakdown(row.totals)).filter { it.isNotEmpty() }.joinToString(" · "), style = Type.caption.copy(color = Palette.muted))
                        } else {
                            Text(rowSubtitle(row), style = Type.caption.copy(color = Palette.muted))
                            val part = share(row.totals, shown.totals)
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                LeftBar(part * 100, null, Palette.amber, Modifier.weight(1f))
                                Text(percent(part * 100), style = Type.caption.copy(color = Palette.muted), modifier = Modifier.width(44.dp).padding(start = 8.dp))
                            }
                        }
                    }
                    Column(horizontalAlignment = Alignment.End, modifier = Modifier.padding(start = 12.dp)) {
                        Text(costText(row.totals), style = Type.body.copy(fontWeight = FontWeight.SemiBold))
                        row.previous?.let { Text("was " + costText(it) + change(row.totals.cost, it.cost), style = Type.caption.copy(color = Palette.muted)) }
                    }
                    if (opens) Icon(Icons.chevronRight, null, tint = Palette.muted, modifier = Modifier.padding(start = 6.dp).size(16.dp))
                }
            }
            item {
                Text(
                    "A call costs what its provider reported (OpenRouter), else your own price, else the price its provider lists, else the model's automatic API list price from models.dev (as of ${shown.pricesAsOf}); \":free\" models cost nothing. Subscriptions are not billed by the token: their cost is what the same tokens would cost on the API.",
                    style = Type.caption, modifier = Modifier.padding(top = 4.dp, bottom = 24.dp),
                )
            }
        }
    }
}

@Composable
private fun UsagePricesScreen(app: RemoteApp, onBack: () -> Unit) {
    val scope = rememberCoroutineScope()
    var rows by remember { mutableStateOf<List<UsagePriceRow>?>(null) }
    var problem by remember { mutableStateOf<String?>(null) }
    var status by remember { mutableStateOf<String?>(null) }
    var refreshing by remember { mutableStateOf(false) }
    var editing by remember { mutableStateOf<UsagePriceRow?>(null) }
    val back = predictiveBack(onBack = onBack)

    LaunchedEffect(app.server?.key) {
        problem = null
        rows = try {
            app.usagePrices()
        } catch (e: CancellationException) { throw e } catch (e: Exception) {
            problem = e.message ?: "Prices could not be loaded."
            null
        }
    }

    Column(back.fillMaxSize().background(Palette.background).windowInsetsPadding(WindowInsets.safeDrawing)) {
        Row(Modifier.padding(12.dp), verticalAlignment = Alignment.CenterVertically) {
            RoundButton(Icons.back, Color.Transparent, Palette.muted, description = "Back", onClick = onBack)
            Text("Prices", style = Type.title, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f).padding(start = 12.dp))
        }
        LazyColumn(Modifier.weight(1f), contentPadding = PaddingValues(horizontal = 16.dp, vertical = 4.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            item {
                Text(
                    "US dollars per million tokens. Automatic prices sync from models.dev and apply to past calls too.",
                    style = Type.caption.copy(color = Palette.muted),
                )
            }
            item {
                Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Chip(if (refreshing) "Refreshing…" else "Refresh prices", refreshing) {
                        if (refreshing) return@Chip
                        refreshing = true
                        status = "Refreshing automatic list prices…"
                        problem = null
                        scope.launch {
                            try {
                                rows = app.refreshUsagePrices()
                                status = "Automatic list prices updated."
                            } catch (e: CancellationException) {
                                throw e
                            } catch (e: Exception) {
                                status = "Could not refresh prices: ${e.message ?: "unknown error"}"
                            } finally {
                                refreshing = false
                            }
                        }
                    }
                    Chip("Price another model", false) {
                        editing = UsagePriceRow("", null, null, custom = false, listed = false)
                    }
                }
            }
            status?.let { item { Text(it, style = Type.caption.copy(color = Palette.muted)) } }
            problem?.let { item { Text(it, style = Type.small.copy(color = Palette.danger)) } }
            val current = rows
            if (current == null) {
                if (problem == null) item { Text("Loading…", style = Type.small) }
            } else if (current.isEmpty()) {
                item { Text("No model has been used yet.", style = Type.small) }
            } else {
                items(current, key = { it.model }) { row ->
                    val detail = when {
                        row.price == null -> "No price known: counted in tokens only"
                        row.custom -> "Your price · ${priceSummary(row.price)}"
                        row.listed -> "The provider's listed price · ${priceSummary(row.price)}"
                        else -> priceSummary(row.price)
                    }
                    Row(
                        Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(Palette.surface)
                            .border(1.dp, Palette.borderSoft, RoundedCornerShape(12.dp))
                            .clickable { editing = row }.padding(horizontal = 14.dp, vertical = 12.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                            Text(row.model, style = Type.body, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            Text(detail, style = Type.caption.copy(color = Palette.muted))
                        }
                        Text("Edit", style = Type.small.copy(color = Palette.amber, fontWeight = FontWeight.Medium), modifier = Modifier.padding(start = 12.dp))
                    }
                }
            }
            item { Spacer(Modifier.height(16.dp)) }
        }
    }

    editing?.let { row ->
        EditPriceDialog(
            row = row,
            onDismiss = { editing = null },
            onSave = { model, price ->
                scope.launch {
                    try {
                        rows = app.saveUsagePrice(model, price)
                        status = if (price == null) "Reset price for $model." else "Saved price for $model."
                        editing = null
                    } catch (e: CancellationException) {
                        throw e
                    } catch (e: Exception) {
                        status = e.message ?: "Could not save price."
                    }
                }
            },
        )
    }
}

@Composable
private fun EditPriceDialog(
    row: UsagePriceRow,
    onDismiss: () -> Unit,
    onSave: (String, ModelPrice?) -> Unit,
) {
    var model by remember(row) { mutableStateOf(row.model) }
    var inputText by remember(row) { mutableStateOf(row.price?.let { priceNumber(it.input) }.orEmpty()) }
    var outputText by remember(row) { mutableStateOf(row.price?.let { priceNumber(it.output) }.orEmpty()) }
    var cacheReadText by remember(row) { mutableStateOf(row.price?.let { priceNumber(it.cacheRead) }.orEmpty()) }
    var cacheWriteText by remember(row) { mutableStateOf(row.price?.let { priceNumber(it.cacheWrite) }.orEmpty()) }
    var error by remember(row) { mutableStateOf<String?>(null) }

    fun parseNumber(raw: String, label: String): Double? {
        val trimmed = raw.trim()
        if (trimmed.isEmpty()) return 0.0
        val value = trimmed.replace(',', '.').toDoubleOrNull()
        if (value == null || value < 0.0) {
            error = "$label must be a non-negative number."
            return null
        }
        return value
    }

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(if (row.model.isEmpty()) "Price a model" else row.model, style = Type.title) },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text("US dollars per million tokens.", style = Type.caption.copy(color = Palette.muted))
                if (row.model.isEmpty()) {
                    OutlinedTextField(
                        value = model,
                        onValueChange = { model = it; error = null },
                        label = { Text("Model") },
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
                OutlinedTextField(
                    value = inputText,
                    onValueChange = { inputText = it; error = null },
                    label = { Text("Input") },
                    singleLine = true,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Decimal),
                    modifier = Modifier.fillMaxWidth(),
                )
                OutlinedTextField(
                    value = outputText,
                    onValueChange = { outputText = it; error = null },
                    label = { Text("Output") },
                    singleLine = true,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Decimal),
                    modifier = Modifier.fillMaxWidth(),
                )
                OutlinedTextField(
                    value = cacheReadText,
                    onValueChange = { cacheReadText = it; error = null },
                    label = { Text("Cache read") },
                    singleLine = true,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Decimal),
                    modifier = Modifier.fillMaxWidth(),
                )
                OutlinedTextField(
                    value = cacheWriteText,
                    onValueChange = { cacheWriteText = it; error = null },
                    label = { Text("Cache write") },
                    singleLine = true,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Decimal),
                    modifier = Modifier.fillMaxWidth(),
                )
                error?.let { Text(it, style = Type.caption.copy(color = Palette.danger)) }
            }
        },
        confirmButton = {
            TextButton(onClick = {
                val name = model.trim()
                if (name.isEmpty()) {
                    error = "Name a model."
                    return@TextButton
                }
                error = null
                val inp = parseNumber(inputText, "Input") ?: return@TextButton
                val out = parseNumber(outputText, "Output") ?: return@TextButton
                val cr = parseNumber(cacheReadText, "Cache read") ?: return@TextButton
                val cw = parseNumber(cacheWriteText, "Cache write") ?: return@TextButton
                onSave(name, ModelPrice(inp, out, cr, cw))
            }) { Text("Save") }
        },
        dismissButton = {
            Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                if (row.custom && row.model.isNotEmpty()) {
                    TextButton(onClick = { onSave(row.model, null) }) { Text("Reset") }
                }
                TextButton(onClick = onDismiss) { Text("Cancel") }
            }
        },
    )
}

/** A row's part of the period: of the cost, or of the tokens when nothing has a price. */
private fun share(row: UsageTotals, total: UsageTotals): Double = when {
    total.cost > 0 -> row.cost / total.cost
    total.total > 0 -> row.total.toDouble() / total.total
    else -> 0.0
}

/** A share of a window as the desktop writes it (usage.Percent): "64%", "0.5%". */
fun percent(value: Double): String =
    if (value > 0 && value < 1) String.format(Locale.US, "%.1f%%", value) else String.format(Locale.US, "%.0f%%", value)

private fun points(value: Double): String =
    if (value < 1.5) String.format(Locale.US, "%.1f points", value) else String.format(Locale.US, "%.0f points", value)

@Composable
private fun StatTile(label: String, value: String, under: String, ink: Color = Palette.text, modifier: Modifier = Modifier) {
    Column(modifier, verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Text(label, style = Type.caption.copy(color = Palette.muted))
        Text(value, style = Type.headline.copy(fontSize = 21.sp, fontWeight = FontWeight.SemiBold, color = ink), maxLines = 1)
        if (under.isNotEmpty()) Text(under, style = Type.caption.copy(color = Palette.muted))
    }
}

/** Tiles two by two, as the phone has room for. */
@Composable
private fun Tiles(tiles: List<@Composable (Modifier) -> Unit>) {
    Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
        tiles.chunked(2).forEach { pair ->
            Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                pair.forEach { tile -> tile(Modifier.weight(1f)) }
                if (pair.size == 1) Spacer(Modifier.weight(1f))
            }
        }
    }
}

@Composable
private fun UsageSummary(report: UsageReport) {
    val t = report.totals
    val spentUnder = when {
        t.cost > 0 && t.planCost >= t.cost * 0.99 -> "API-equivalent: subscriptions"
        t.planCost > 0 -> "${money(t.planCost)} of it API-equivalent"
        t.cost == 0.0 && t.calls == 0 -> "no model calls"
        else -> "billed by the token"
    }
    val read = t.input + t.cacheRead + t.cacheWrite
    val cache = if (read > 0) percent(100.0 * t.cacheRead / read) else "—"
    val compare = report.compare
    val fourth: @Composable (Modifier) -> Unit = when {
        compare != null -> { m ->
            val moved = if (compare.cost > 0 && t.cost != compare.cost) String.format(Locale.US, "%+.0f%%", (t.cost - compare.cost) / compare.cost * 100) else "same as"
            StatTile("Against " + (report.compareLabel ?: "").replaceFirstChar { it.lowercase() }, moved, "was " + money(compare.cost), if (t.cost > compare.cost && compare.cost > 0) Palette.amber else Palette.text, m)
        }
        report.paceDays > 0 && report.paceDay < report.paceDays -> { m -> StatTile("Month forecast", money(report.paceProjected), "at this pace · day ${report.paceDay} of ${report.paceDays}", modifier = m) }
        else -> { m -> StatTile("A day", money(t.cost / periodDays(report)), "on average", modifier = m) }
    }
    UsageCard {
        Tiles(listOf(
            { m -> StatTile("Spent", money(t.cost), spentUnder, modifier = m) },
            { m -> StatTile("Tokens", tokenCount(t.total), if (t.calls == 1) "in 1 model call" else "in ${t.calls} model calls", modifier = m) },
            { m -> StatTile("From the cache", cache, "of the prompt tokens read", modifier = m) },
            fourth,
        ))
        if (t.unpriced > 0) Text("${tokenCount(t.unpriced)} tokens are on models with no known price and are not in the cost.", style = Type.caption.copy(color = Palette.muted))
    }
}

/** How many days of the period have begun, at least one (as the desktop counts them). The
 *  bounds carry their offset ("+01:00"), which Instant.parse reads only from Android 14. */
private fun periodDays(report: UsageReport): Double {
    val day = SimpleDateFormat("yyyy-MM-dd", Locale.US)
    val now = System.currentTimeMillis()
    val to = runCatching { java.time.OffsetDateTime.parse(report.to).toInstant().toEpochMilli() }.getOrNull()
    val end = if (to != null && to < now) to else now
    val from = runCatching { java.time.OffsetDateTime.parse(report.from).toInstant().toEpochMilli() }.getOrNull()
        ?: report.days.firstOrNull { it.second > 0 }?.let { runCatching { day.parse(it.first)!!.time }.getOrNull() }
        ?: return 1.0
    return maxOf(1.0, kotlin.math.ceil((end - from) / 86_400_000.0))
}

@Composable
private fun UsageChart(report: UsageReport) {
    val byTokens = report.days.none { it.second > 0 }
    val values = if (byTokens) report.dayTokens.map { it.toDouble() } else report.days.map { it.second }
    val highest = values.maxOrNull() ?: 0.0
    val active = values.filter { it > 0 }
    fun scale(v: Double) = if (byTokens) tokenCount(v.toLong()) else money(v)
    val day = SimpleDateFormat("yyyy-MM-dd", Locale.US)
    val from = report.from.take(10)
    val to = report.to.take(10)
    val lit = report.days.map { (date, _) -> report.period == "all" || (date >= from && date < to) }
    val accent = Palette.amber
    val dim = Palette.border
    val grid = Palette.borderSoft
    val faint = Palette.faint
    val measurer = androidx.compose.ui.text.rememberTextMeasurer()
    val small = Type.caption.copy(color = faint, fontSize = 10.sp)
    UsageCard {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text((if (byTokens) "Tokens a day" else "Cost a day") + " · last 30 days", style = Type.small.copy(color = Palette.text, fontWeight = FontWeight.SemiBold), modifier = Modifier.weight(1f))
            if (report.period != "all") {
                Box(Modifier.size(9.dp).clip(RoundedCornerShape(2.dp)).background(accent))
                Text(report.label.replaceFirstChar { it.lowercase() }, style = Type.caption.copy(color = Palette.muted), modifier = Modifier.padding(start = 5.dp))
            }
        }
        if (active.isNotEmpty()) Text("peak ${scale(highest)} · ${scale(active.sum() / active.size)} on an active day", style = Type.caption.copy(color = Palette.muted))
        fun short(text: String) = runCatching { SimpleDateFormat("d MMM", Locale.US).format(day.parse(text)!!) }.getOrDefault(text)
        Canvas(Modifier.fillMaxWidth().height(132.dp)) {
            if (values.isEmpty()) return@Canvas
            val axis = 44.dp.toPx()
            val top = 8.dp.toPx()
            val bottom = 18.dp.toPx()
            val plotH = size.height - top - bottom
            val plotW = size.width - axis
            for (i in 0..2) {
                val y = top + plotH * i / 2
                drawLine(grid, Offset(axis, y), Offset(size.width, y), 1.dp.toPx())
                if (i < 2 && highest > 0) {
                    val label = measurer.measure(scale(if (i == 0) highest else highest / 2), small)
                    drawText(label, topLeft = Offset(axis - 6.dp.toPx() - label.size.width, y - label.size.height / 2f))
                }
            }
            val slot = plotW / values.size
            val gap = minOf(3.dp.toPx(), slot / 3)
            values.forEachIndexed { i, value ->
                val height = if (highest > 0 && value > 0) maxOf(3.dp.toPx(), (value / highest * plotH).toFloat()) else 2.dp.toPx()
                drawRoundRect(if (lit[i]) accent else dim, Offset(axis + i * slot, top + plotH - height), Size(slot - gap, height), CornerRadius(2.dp.toPx()))
                if ((values.size - 1 - i) % 7 == 0) {
                    val label = measurer.measure(short(report.days[i].first), small)
                    val x = (axis + i * slot + (slot - gap) / 2 - label.size.width / 2f).coerceIn(axis, size.width - label.size.width)
                    drawText(label, topLeft = Offset(x, top + plotH + 4.dp.toPx()))
                }
            }
        }
    }
}

/** A track filled to [value] percent, with a tick at [mark] percent when there is one. */
@Composable
private fun LeftBar(value: Double, mark: Double?, ink: Color, modifier: Modifier = Modifier) {
    val track = Palette.track
    val tick = Palette.text
    Canvas(modifier.height(10.dp)) {
        val h = 6.dp.toPx()
        val y = (size.height - h) / 2
        drawRoundRect(track, Offset(0f, y), Size(size.width, h), CornerRadius(h / 2))
        drawRoundRect(ink, Offset(0f, y), Size((size.width * value / 100).toFloat().coerceIn(0f, size.width), h), CornerRadius(h / 2))
        if (mark != null) drawRect(tick, Offset((size.width * mark / 100).toFloat() - 1.dp.toPx(), 0f), Size(2.dp.toPx(), size.height))
    }
}

@Composable
private fun statusInk(status: String): Color = when (status) {
    "out" -> Palette.danger
    "fast" -> Palette.amber
    "spare" -> Palette.added
    else -> Palette.textSoft
}

@Composable
private fun StatusPill(limit: UsageLimit) {
    val ink = statusInk(limit.status)
    Box(Modifier.clip(RoundedCornerShape(50)).background(ink.copy(alpha = 0.15f)).padding(horizontal = 10.dp, vertical = 3.dp)) {
        Text(limit.statusText, style = Type.caption.copy(color = ink, fontWeight = FontWeight.SemiBold))
    }
}

/** A subscription's windows: the long ones with their chart, the short ones as a bar. */
@Composable
private fun LimitsCard(windows: List<UsageLimit>) {
    UsageCard {
        Text(windows.first().name.ifEmpty { "Subscription" }, style = Type.body.copy(fontWeight = FontWeight.SemiBold))
        windows.forEachIndexed { i, limit ->
            if (i > 0) Box(Modifier.fillMaxWidth().padding(vertical = 6.dp).height(1.dp).background(Palette.borderSoft))
            if (limit.hours >= 24) LimitPace(limit) else LimitLine(limit)
        }
    }
}

/** The tab of every account's limits added together. */
private const val ALL_ACCOUNTS = "all"

/** Every account's windows added, one chart per length, then each account's part (the desktop's allLimitsCard). */
@Composable
private fun AllLimitsCard(all: List<UsageAllLimit>) {
    UsageCard {
        Text("All accounts", style = Type.body.copy(fontWeight = FontWeight.SemiBold))
        all.forEachIndexed { i, one ->
            val limit = one.limit
            if (i > 0) Box(Modifier.fillMaxWidth().padding(vertical = 6.dp).height(1.dp).background(Palette.borderSoft))
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(limit.title, style = Type.body, modifier = Modifier.weight(1f))
                    StatusPill(limit)
                }
                if (limit.hours >= 24) {
                    val reset = limit.resetText.split(" · ")
                    Tiles(listOf(
                        { m -> StatTile("Left", percent(limit.left), "of " + percent(one.total), if (limit.status == "out") Palette.danger else Palette.text, m) },
                        { m -> StatTile("Even pace", percent(limit.even), "where an even pace would be", modifier = m) },
                        { m -> StatTile("To last until the resets", limit.budget, "at most", modifier = m) },
                        { m -> StatTile("Next reset", reset.first(), one.nextName + (reset.getOrNull(1)?.let { " · $it" } ?: ""), modifier = m) },
                    ))
                    PaceChart(limit, one)
                } else LeftBar(limit.left / one.total * 100, limit.even / one.total * 100, statusInk(limit.status), Modifier.fillMaxWidth())
                Text(limit.advice, style = Type.small.copy(color = Palette.textSoft))
                for (part in one.accounts) Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    Row {
                        Text(part.name, style = Type.small.copy(color = Palette.text), maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                        Text(percent(part.left) + " left · " + part.resetText, style = Type.caption.copy(color = Palette.muted))
                    }
                    LeftBar(part.left, part.even, statusInk(part.status), Modifier.fillMaxWidth())
                }
            }
        }
    }
}

@Composable
private fun LimitPace(limit: UsageLimit) {
    var byDay by rememberSaveable(limit.connection + "/" + limit.window) { mutableStateOf(false) }
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(limit.title, style = Type.body, modifier = Modifier.weight(1f))
            StatusPill(limit)
        }
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Chip("Curve", !byDay) { byDay = false }
            Chip("By day", byDay) { byDay = true }
        }
        val gap = limit.left - limit.even
        val evenUnder = when {
            gap <= -1 -> points(-gap) + " more used than even"
            gap >= 1 -> points(gap) + " less used than even"
            else -> "where an even pace would be"
        }
        Tiles(listOf(
            { m -> StatTile("Left", percent(limit.left), "of the window", if (limit.status == "out") Palette.danger else Palette.text, m) },
            { m -> StatTile("Even pace", percent(limit.even), evenUnder, modifier = m) },
            { m -> StatTile("To last until reset", limit.budget, "at most", modifier = m) },
            { m -> StatTile("Resets", limit.resetText.substringBefore(" · "), limit.resetText, modifier = m) },
        ))
        if (byDay) DayBars(limit) else PaceChart(limit)
        Text(limit.advice, style = Type.small.copy(color = Palette.textSoft))
    }
}

@Composable
private fun LimitLine(limit: UsageLimit) {
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(limit.title, style = Type.body, modifier = Modifier.weight(1f))
            StatusPill(limit)
        }
        LeftBar(limit.left, limit.even, statusInk(limit.status), Modifier.fillMaxWidth())
        val reset = limit.resetText.split(" · ")
        Text("${percent(limit.left)} left · even pace ${percent(limit.even)} · up to ${limit.budget} · resets ${reset.first()}" + (reset.getOrNull(1)?.let { " ($it)" } ?: ""), style = Type.caption.copy(color = Palette.muted))
    }
}

/** The window from its start to its reset, on 0–100%: the readings, where the pace leads, and the even pace (the desktop's paceChart); [all] draws every account's instead, on 100% for each. */
@Composable
private fun PaceChart(limit: UsageLimit, all: UsageAllLimit? = null) {
    val ink = statusInk(limit.status)
    val grid = Palette.borderSoft
    val faint = Palette.faint
    val nowInk = Palette.border
    val planInk = Palette.text
    val measurer = androidx.compose.ui.text.rememberTextMeasurer()
    val small = Type.caption.copy(color = faint, fontSize = 10.sp)
    val nowStyle = Type.caption.copy(color = Palette.muted, fontSize = 10.sp, fontWeight = FontWeight.SemiBold)
    val now = remember(limit) { System.currentTimeMillis() }
    val scale = all?.total ?: 100.0
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Row(horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.CenterVertically) {
            LegendKey("Recorded", ink, false)
            LegendKey("Forecast", ink, true)
            if (all == null) LegendKey("To last", planInk, true)
            LegendKey("Even pace", faint, true)
        }
        Canvas(Modifier.fillMaxWidth().height(180.dp)) {
            val axis = 36.dp.toPx()
            val top = 16.dp.toPx()
            val bottom = 18.dp.toPx()
            val plotW = size.width - axis - 4.dp.toPx()
            val plotH = size.height - top - bottom
            val total = (limit.reset - limit.start).toFloat().coerceAtLeast(1f)
            fun x(at: Long) = axis + plotW * ((at - limit.start) / total).coerceIn(0f, 1f)
            fun y(left: Double) = top + plotH * (1f - (left / scale).toFloat().coerceIn(0f, 1f))
            val dash = androidx.compose.ui.graphics.PathEffect.dashPathEffect(floatArrayOf(5.dp.toPx(), 4.dp.toPx()))
            for (value in listOf(1.0, 0.75, 0.5, 0.25, 0.0).map { it * scale }) {
                drawLine(grid, Offset(axis, y(value)), Offset(axis + plotW, y(value)), 1.dp.toPx())
                val label = measurer.measure(percent(value), small)
                drawText(label, topLeft = Offset(axis - 6.dp.toPx() - label.size.width, y(value) - label.size.height / 2f))
            }
            // A day's name at each midnight inside the window, at most eight.
            val zone = java.time.ZoneId.systemDefault()
            val step = maxOf(1L, kotlin.math.ceil((limit.reset - limit.start) / 86_400_000.0 / 8).toLong())
            var midnight = java.time.Instant.ofEpochMilli(limit.start).atZone(zone).toLocalDate().plusDays(1)
            while (true) {
                val at = midnight.atStartOfDay(zone).toInstant().toEpochMilli()
                if (at >= limit.reset) break
                val label = measurer.measure(midnight.dayOfWeek.getDisplayName(java.time.format.TextStyle.SHORT, Locale.US), small)
                drawText(label, topLeft = Offset(x(at) - label.size.width / 2f, top + plotH + 4.dp.toPx()))
                midnight = midnight.plusDays(step)
            }
            fun line(points: List<Pair<Long, Double>>, ink: Color, width: Float, dashed: Boolean) = points.zipWithNext().forEach { (a, b) ->
                drawLine(ink, Offset(x(a.first), y(a.second)), Offset(x(b.first), y(b.second)), width, pathEffect = if (dashed) dash else null, cap = if (dashed) androidx.compose.ui.graphics.StrokeCap.Butt else androidx.compose.ui.graphics.StrokeCap.Round)
            }
            if (all != null) {
                line(all.evenPace, faint, 1.5.dp.toPx(), true)
                line(all.forecast, ink, 2.dp.toPx(), true)
                line(all.recorded, ink, 2.5.dp.toPx(), false)
            } else drawLine(faint, Offset(x(limit.start), y(100.0)), Offset(x(limit.reset), y(0.0)), 1.5.dp.toPx(), pathEffect = dash)
            limit.points.zipWithNext().forEach { (a, b) -> drawLine(ink, Offset(x(a.first), y(a.second)), Offset(x(b.first), y(b.second)), 2.5.dp.toPx(), cap = androidx.compose.ui.graphics.StrokeCap.Round) }
            val from = Offset(x(limit.checked), y(limit.left))
            if (all == null) {
                val end = limit.emptyAt?.let { Offset(x(it), y(0.0)) } ?: Offset(x(limit.reset), y(limit.leftAtReset))
                drawLine(ink, from, end, 2.dp.toPx(), pathEffect = dash)
                drawLine(planInk, from, Offset(x(limit.reset), y(0.0)), 1.5.dp.toPx(), pathEffect = dash) // the even pace from now that lasts exactly
            }
            val nowX = x(now)
            drawLine(nowInk, Offset(nowX, top - 2.dp.toPx()), Offset(nowX, top + plotH), 1.dp.toPx())
            val nowLabel = measurer.measure("Now", nowStyle)
            drawText(nowLabel, topLeft = Offset((nowX - nowLabel.size.width / 2f).coerceIn(axis, size.width - nowLabel.size.width), 0f))
            drawCircle(ink, 4.5.dp.toPx(), from)
        }
    }
}

@Composable
private fun LegendKey(name: String, ink: Color, dashed: Boolean) {
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
        Canvas(Modifier.width(16.dp).height(8.dp)) {
            val effect = if (dashed) androidx.compose.ui.graphics.PathEffect.dashPathEffect(floatArrayOf(4.dp.toPx(), 3.dp.toPx())) else null
            drawLine(ink, Offset(0f, size.height / 2), Offset(size.width, size.height / 2), 2.dp.toPx(), pathEffect = effect)
        }
        Text(name, style = Type.caption.copy(color = Palette.muted))
    }
}

/** A window day by day: used (solid), the most each day still to come can use (outlined, green), an even day's share (white tick). */
@Composable
private fun DayBars(limit: UsageLimit) {
    val amber = Palette.amber
    val danger = Palette.danger
    val green = Palette.added
    val tick = Palette.text
    val muted = Palette.muted
    val measurer = androidx.compose.ui.text.rememberTextMeasurer()
    val small = Type.caption.copy(color = muted, fontSize = 10.sp)
    val bold = Type.caption.copy(color = Palette.text, fontSize = 10.sp, fontWeight = FontWeight.SemiBold)
    val faint = Type.caption.copy(color = Palette.faint, fontSize = 10.sp)
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Row(horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.CenterVertically) {
            Row(verticalAlignment = Alignment.CenterVertically) { Box(Modifier.size(9.dp).clip(RoundedCornerShape(2.dp)).background(amber)); Text("Used", style = Type.caption.copy(color = muted), modifier = Modifier.padding(start = 5.dp)) }
            Row(verticalAlignment = Alignment.CenterVertically) { Box(Modifier.size(9.dp).border(1.5.dp, green, RoundedCornerShape(2.dp))); Text("Most to use", style = Type.caption.copy(color = muted), modifier = Modifier.padding(start = 5.dp)) }
            LegendKey("Even share", tick, false)
        }
        Canvas(Modifier.fillMaxWidth().height(180.dp)) {
            val days = limit.days
            if (days.isEmpty()) return@Canvas
            val top = 16.dp.toPx()
            val bottom = 18.dp.toPx()
            val plotH = size.height - top - bottom
            val highest = maxOf(1.0, days.maxOf { maxOf(it.even, it.used + it.plan) })
            fun h(v: Double) = (plotH * v / highest).toFloat()
            val slot = size.width / days.size
            val width = minOf(40.dp.toPx(), slot * 0.62f)
            days.forEachIndexed { i, day ->
                val x = i * slot + (slot - width) / 2
                val base = top + plotH
                val used = h(day.used)
                if (!day.ahead) drawRoundRect(if (day.used > day.even * 1.15) danger else amber, Offset(x, base - maxOf(used, 2f)), Size(width, maxOf(used, 2f)), CornerRadius(3.dp.toPx()))
                val plan = h(day.plan)
                if (day.plan > 0) drawRoundRect(green, Offset(x, base - used - plan), Size(width, plan), CornerRadius(3.dp.toPx()), style = androidx.compose.ui.graphics.drawscope.Stroke(1.5.dp.toPx()))
                val evenY = base - h(day.even)
                drawLine(tick, Offset(x - 3.dp.toPx(), evenY), Offset(x + width + 3.dp.toPx(), evenY), 2.dp.toPx())
                val value = when {
                    day.today -> percent(day.used) + "+" + percent(day.plan)
                    day.ahead -> "≤" + percent(day.plan)
                    else -> percent(day.used)
                }
                val text = measurer.measure(value, small)
                drawText(text, topLeft = Offset(i * slot + (slot - text.size.width) / 2, minOf(base - used - plan, evenY) - text.size.height - 2.dp.toPx()))
                val label = measurer.measure(if (day.today) "Today" else day.label, if (day.today) bold else faint)
                drawText(label, topLeft = Offset(i * slot + (slot - label.size.width) / 2, base + 4.dp.toPx()))
            }
        }
    }
}
