package com.codebay.chat.core

import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId

enum class Screen {
    Connect, Scan, Pairing, Denied, Failed, Home, Contacts, Me, Group, TopicChat, DmChat, NewTopic,
    AppSettings, ConnectionSettings, AboutUpdate, ManualRelay, UpdateProxy, FilePreview, ProfileDetail, MemberEditor,
    GroupSettings, TopicSettings, MessageSearch, WorkspaceOutputs, SnapshotDiff, Quota, Deliverables, DeliverableDetail, DeliverablePreview, GroupKnowledge,
}

enum class Overlay { None, Groups, Menu, DmPicker, GroupInfo, DmInfo, Confirm }

enum class ThemeMode(val key: String) {
    System("system"), Light("light"), Dark("dark");

    companion object {
        fun fromKey(value: String?): ThemeMode = entries.firstOrNull { it.key == value } ?: System
    }
}

enum class Variant { Normal, Offline, Unauthorized }

enum class HomeFilter(val key: String, val zh: String, val en: String) {
    All("all", "全部", "All"),
    Group("group", "群聊", "Groups"),
    Dm("dm", "私聊", "DM"),
    Topic("topic", "话题", "Topic");
}

enum class GroupTab { Messages, Topics }

data class MemberView(
    val key: String,
    val profile: String = "",
    val group: String = "",
    val id: String = "",
    val avatar: String = "",
    val agent: String = "",
    val name: String = "",
    val handle: String = "",
    val host: String = "",
    val model: String = "Agent",
    val color: String = "c1",
    val dmId: String? = null,
    val aliases: String = "",
    val enabled: Boolean = true,
)

data class TopicView(
    val id: String,
    val rawId: String,
    val groupId: String,
    val title: String,
    val kind: String = "general",
    val status: String = "open",
    val doneMeans: String = "",
    val parent: Long = 0L,
    val verify: String = "",
    val preview: String = "",
    val time: String = "",
    val unread: Int = 0,
    val timestamp: Long = 0L,
    val createdAt: Long = 0L,
)

data class Conversation(
    val type: String,
    val ref: String,
    val pinned: Boolean = false,
    val title: String = "",
    val preview: String = "",
    val host: String = "",
    val timestamp: Long = 0L,
    val time: String = "",
    val unread: Int = 0,
    val verify: String = "",
    val groupId: String = "",
    val topicRaw: String = "",
    val doneMeans: String = "",
    val parent: Long = 0L,
    val channelId: String = "",
    val status: String = "open",
    val hiddenInAll: Boolean = false,
)

data class Route(val groupId: String, val topicId: String)

data class PageState(
    val loaded: Boolean = false,
    val list: List<MessageDto> = emptyList(),
    val hasMore: Boolean = false,
    val busy: Boolean = false,
    val again: Boolean = false,
)

data class ToastMessage(val id: Long, val text: String)

data class DraftImage(
    val name: String,
    val mimeType: String,
    val data: String,
)

data class QuoteTarget(
    val id: Long,
    val author: String,
    val preview: String,
)

data class FilePreviewUi(
    val loading: Boolean = false,
    val loadingMore: Boolean = false,
    val error: String = "",
    val channelId: String = "",
    val topicId: String = "",
    val messageId: Long = 0L,
    val path: String = "",
    val line: Int = 0,
    val endLine: Int = 0,
    val offset: Int = 0,
    val backScreen: Screen = Screen.Home,
    val dto: FilePreviewDto? = null,
    val content: String = "",
    val startLine: Int = 0,
    val hasMore: Boolean = false,
    val nextOffset: Int = 0,
    val artifactId: Long = 0L,
    val artifactVersion: Int = 0,
)

data class LanService(
    val name: String,
    val endpoint: String,
    val deviceId: String = "",
    val version: String = "",
    val fingerprint: String = "",
    val passwordPairing: Boolean = true,
)

data class ChatUiState(
    val inboxLoaded: Boolean = false,
    val showInboxRefresh: Boolean = false,
    val screen: Screen = Screen.Connect,
    val overlay: Overlay = Overlay.None,
    val themeMode: ThemeMode = ThemeMode.System,
    val pairedBefore: Boolean = false,
    val restoreNotice: String = "",
    val variant: Variant = Variant.Normal,
    val pageError: Int = 0,
    val homeFilter: HomeFilter = HomeFilter.All,
    val homeQuery: String = "",
    val contactQuery: String = "",
    val groupTab: GroupTab = GroupTab.Messages,
    val computer: String = "",
    val active: Boolean = false,
    val selfAvatar: String = "",
    val groups: List<GroupDto> = emptyList(),
    val members: Map<String, MemberView> = emptyMap(),
    val memberList: List<MemberView> = emptyList(),
    val topics: Map<String, List<TopicView>> = emptyMap(),
    val convs: List<Conversation> = emptyList(),
    val routes: Map<String, Route> = emptyMap(),
    val pages: Map<String, PageState> = emptyMap(),
    val pendingMessages: Map<String, List<MessageDto>> = emptyMap(),
    val drafts: Map<String, String> = emptyMap(),
    val draftImages: Map<String, List<DraftImage>> = emptyMap(),
    val quotes: Map<String, QuoteTarget> = emptyMap(),
    val showExecutionDetails: Boolean = false,
    val openTools: Map<String, Boolean> = emptyMap(),
    val loadingTools: Set<String> = emptySet(),
    val sending: Set<String> = emptySet(),
    val failedKey: String = "",
    val previews: Map<String, PreviewDto> = emptyMap(),
    val seen: Map<String, Long> = emptyMap(),
    val groupId: String = "",
    val topicId: String = "",
    val topicFromHome: Boolean = false,
    val dmKey: String = "",
    val newTopicGroup: String = "",
    val newTopicDraft: String = "",
    val repair: Boolean = false,
    val unpairing: Boolean = false,
    val unpairFailed: Boolean = false,
    val lanScanning: Boolean = false,
    val lanServices: List<LanService> = emptyList(),
    val lanPairing: Boolean = false,
    val lanPairError: String = "",
    val route: RouteStatus = RouteStatus(),
    val routePreference: RoutePreference = RoutePreference.Auto,
    val manualRelayReturn: Screen = Screen.Connect,
    val updateProxyReturn: Screen = Screen.Me,
    val manualRelayBusy: Boolean = false,
    val manualRelayError: String = "",
    val update: UpdateUiState = UpdateUiState(),
    val updateProxy: UpdateProxyConfig = UpdateProxyConfig(),
    val preview: FilePreviewUi = FilePreviewUi(),
    val highlightMessageId: Long = 0L,
    val highlightSeq: Long = 0L,
    val memberMgmt: MemberManagementState = MemberManagementState(),
    val runtime: RuntimeUiState = RuntimeUiState(),
    val workspaceMgmt: WorkspaceManageState = WorkspaceManageState(),
    val delivery: DeliveryState = DeliveryState(),
    val knowledge: KnowledgeState = KnowledgeState(),
    val quota: QuotaUiState = QuotaUiState(),
    val backgroundSyncEnabled: Boolean = true,
    val toast: ToastMessage? = null,
)

object ChatKeys {
    fun identity(vararg parts: String): String =
        parts.joinToString("|") { "${it.length}:$it" }

    fun memberKey(groupId: String, member: MemberDto): String =
        if (member.id.isNotEmpty()) identity(groupId, member.id)
        else identity(member.handle, member.remote)

    fun topicKey(groupId: String, rawId: String): String = identity(groupId, rawId)

    fun routeKey(type: String, ref: String): String = "$type:$ref"

    fun verifyState(raw: String): String = when (raw) {
        "running" -> "run"
        "error" -> "fail"
        else -> raw
    }
}

object ChatHelpers {
    fun stamp(ms: Long): String {
        if (ms <= 0L) return ""
        val zone = ZoneId.systemDefault()
        val time = Instant.ofEpochMilli(ms).atZone(zone)
        return if (time.toLocalDate() == LocalDate.now(zone)) {
            "%02d:%02d".format(time.hour, time.minute)
        } else {
            "${time.monthValue}/${time.dayOfMonth}"
        }
    }

    fun chatTimeLabel(previous: Long, current: Long, zone: ZoneId = ZoneId.systemDefault(), today: LocalDate = LocalDate.now(zone)): String? {
        if (current <= 0L) return null
        val time = Instant.ofEpochMilli(current).atZone(zone)
        val date = time.toLocalDate()
        if (previous > 0 && current - previous in 0L until 300_000L &&
            Instant.ofEpochMilli(previous).atZone(zone).toLocalDate() == date
        ) return null
        val clock = "%02d:%02d".format(time.hour, time.minute)
        return when {
            date == today -> clock
            date == today.minusDays(1) -> Loc.t("昨天 $clock", "Yesterday $clock")
            date.year == today.year -> "${date.monthValue}/${date.dayOfMonth} $clock"
            else -> "${date.year}/${date.monthValue}/${date.dayOfMonth} $clock"
        }
    }

    fun findGroup(state: ChatUiState, id: String): GroupDto? =
        state.groups.firstOrNull { it.id == id } ?: state.groups.firstOrNull()

    fun findTopic(state: ChatUiState, topicKey: String): Pair<TopicView, GroupDto?>? {
        for (group in state.groups) {
            val topic = state.topics[group.id]?.firstOrNull { it.id == topicKey } ?: continue
            return topic to group
        }
        val fallbackGroup = state.groups.firstOrNull()
        return if (topicKey.isNotEmpty()) {
            TopicView(
                id = topicKey,
                rawId = topicKey,
                groupId = fallbackGroup?.id ?: "",
                title = "",
            ) to fallbackGroup
        } else null
    }

    fun memberOf(state: ChatUiState, key: String): MemberView {
        state.members[key]?.let { return it }
        state.members.values.firstOrNull { it.handle == key }?.let { return it }
        return MemberView(key = key, name = key, color = "c1")
    }

    fun membersOf(state: ChatUiState, groupId: String): List<MemberView> =
        state.members.values.filter { it.group == groupId }

    fun topicOf(state: ChatUiState, topicKey: String): TopicView? {
        for (list in state.topics.values) {
            list.firstOrNull { it.id == topicKey || it.rawId == topicKey }?.let { return it }
        }
        return null
    }

    fun memberLabel(handleOrName: String): String {
        return handleOrName.trim().trimStart('@')
    }

    fun memberKeyOf(state: ChatUiState, handleOrKey: String): String {
        if (state.members.containsKey(handleOrKey)) return handleOrKey
        return state.members.values.firstOrNull { it.handle == handleOrKey }?.key ?: handleOrKey
    }

    fun unreadTotal(state: ChatUiState): Int =
        state.convs.filterNot { it.type == "topic" && it.status == "resolved" }.sumOf { it.unread }

    fun unreadBadgeText(count: Int): String = when {
        count > 99 -> "99+"
        count > 0 -> count.toString()
        else -> "0"
    }

    fun rebuildDirectory(members: Map<String, MemberView>): List<MemberView> {
        data class Entry(var member: MemberView, val aliases: LinkedHashSet<String>)
        val entries = LinkedHashMap<String, Entry>()
        for (member in members.values) {
            if (member.group.isEmpty()) continue
            val id = if (member.profile.isNotEmpty()) {
                "profile:${member.profile}"
            } else {
                listOf(
                    member.name.trim().lowercase(),
                    member.host,
                    member.agent,
                    member.model,
                    member.avatar,
                ).joinToString("\u0000")
            }
            val entry = entries.getOrPut(id) { Entry(member, linkedSetOf()) }
            entry.aliases.add(member.handle)
            val replace = when {
                member.enabled && !entry.member.enabled -> true
                !member.enabled && entry.member.enabled -> false
                else -> member.dmId != null
            }
            if (replace) entry.member = member
        }
        return entries.values.map { it.member.copy(aliases = it.aliases.joinToString(" ")) }
    }

    fun filteredConvs(state: ChatUiState, query: String): List<Conversation> {
        val q = query.trim().lowercase()
        return state.convs.filter { conv ->
            val filter = state.homeFilter
            if (filter != HomeFilter.All && conv.type != filter.key) return@filter false
            if (filter == HomeFilter.All && q.isEmpty()) {
                if (conv.type == "topic" && conv.status == "resolved") return@filter false
                if ((conv.type == "group" || conv.type == "dm") && conv.hiddenInAll) return@filter false
            }
            if (q.isEmpty()) return@filter true
            var extra = conv.host
            if (conv.type == "group") {
                val group = findGroup(state, conv.ref)
                extra = group?.memberKeys?.joinToString(" ") { key ->
                    val member = memberOf(state, key)
                    "${member.name} ${member.host}"
                } ?: ""
            }
            "${conv.title} ${conv.preview} $extra".lowercase().contains(q)
        }
    }

    fun firstTimestamp(vararg values: Long): Long = values.firstOrNull { it > 0L } ?: 0L

    fun contactGroups(state: ChatUiState, query: String): List<GroupDto> {
        val q = query.trim().lowercase()
        return state.groups.filter { group ->
            if (q.isEmpty()) true
            else {
                val names = group.memberKeys.joinToString(" ") { key ->
                    val member = memberOf(state, key)
                    "${member.name} ${member.host}"
                }
                "${group.name} $names".lowercase().contains(q)
            }
        }
    }

    fun contactMembers(state: ChatUiState, query: String): List<MemberView> {
        val q = query.trim().lowercase()
        return state.memberList.filter { member ->
            if (!member.enabled) return@filter false
            if (q.isEmpty()) true
            else "${member.name} ${member.handle} ${member.aliases} ${member.host} ${member.model}"
                .lowercase().contains(q)
        }
    }

    fun currentChatKey(state: ChatUiState): String = when (state.screen) {
        Screen.TopicChat -> "topic:${state.topicId}"
        Screen.DmChat -> "dm:${memberKeyOf(state, state.dmKey)}"
        Screen.Group -> "group:${state.groupId}"
        else -> ""
    }

    fun showingMessages(state: ChatUiState): Boolean {
        val key = currentChatKey(state)
        return key.isNotEmpty() && (state.screen != Screen.Group || state.groupTab == GroupTab.Messages)
    }

    fun chatTitle(state: ChatUiState): String = when (state.screen) {
        Screen.Group -> findGroup(state, state.groupId)?.name ?: ""
        Screen.TopicChat -> findTopic(state, state.topicId)?.first?.title ?: ""
        Screen.DmChat -> memberOf(state, state.dmKey).name
        else -> ""
    }
}

object ChatFormat {
    private fun flattenModel(value: JValue): List<String> = when (value) {
        is JValue.Str -> listOf(modelDisplay(value.value))
        is JValue.Arr -> value.items.flatMap(::flattenModel)
        else -> emptyList()
    }

    /** Unwraps JSON-quoted strings and string arrays into one readable label. */
    fun modelDisplay(raw: String): String {
        var value = raw.trim()
        var guard = 0
        while (guard++ < 6 && value.isNotEmpty()) {
            val direct = runCatching { Json.parse(value) }.getOrNull()
            val parsed = direct ?: runCatching {
                Json.parse(value.replace("\\\"", "\""))
            }.getOrNull()
            if (parsed is JValue.Str) {
                val next = parsed.value.trim()
                if (next == value) break
                value = next
                continue
            }
            if (parsed is JValue.Arr) {
                val parts = parsed.items.flatMap(::flattenModel)
                    .map { it.trim() }
                    .filter { it.isNotEmpty() }
                    .distinct()
                value = parts.joinToString(" / ")
                break
            }
            if (value.length >= 2 && value.startsWith("\"") && value.endsWith("\"")) {
                value = value.substring(1, value.length - 1).trim()
                continue
            }
            break
        }
        return value.trim('"', ' ', '\\')
    }

    fun duration(ms: Long): String {
        if (ms <= 0L) return ""
        if (ms < 1000L) return "${ms}ms"
        if (ms < 60_000L) return String.format(java.util.Locale.ROOT, "%.1fs", ms / 1000.0)
        val sec = ms / 1000L
        if (ms < 3_600_000L) return "${sec / 60}m${(sec % 60).toString().padStart(2, '0')}s"
        return "${sec / 3600}h${((sec % 3600) / 60).toString().padStart(2, '0')}m"
    }

    fun tokenCount(n: Long): String = when {
        n >= 1_000_000L -> String.format(java.util.Locale.ROOT, "%.1fM", n / 1_000_000.0)
        n >= 10_000L -> "${Math.round(n / 1000.0)}k"
        n >= 1_000L -> String.format(java.util.Locale.ROOT, "%.1fk", n / 1000.0)
        else -> n.toString()
    }

    fun contextUsed(ctx: TurnContextDto): Long =
        if (contextMeasured(ctx)) ctx.proxyInput + ctx.proxyOutput else ctx.used

    fun contextMeasured(ctx: TurnContextDto): Boolean =
        ctx.proxyUsage == "measured" || (ctx.proxyUsage.isEmpty() && ctx.proxyInput > 0L)

    fun contextSource(ctx: TurnContextDto): String = if (contextMeasured(ctx)) Loc.t("实测 ", "Measured ")
        else Loc.t("客户端 ", "Client ")

    fun contextWarning(ctx: TurnContextDto): Boolean =
        ctx.builtinHealth in setOf("budget", "storage", "tools")

    fun contextDetails(ctx: TurnContextDto): String = buildString {
        val pct = contextPercent(ctx)
        append(contextSource(ctx))
        append(Loc.t("上下文 $pct% (${tokenCount(contextUsed(ctx))} / ${tokenCount(ctx.size)} tokens，模型有效窗口)",
            "Context $pct% (${tokenCount(contextUsed(ctx))} / ${tokenCount(ctx.size)} tokens, effective model window)"))
        append("\n")
        if (contextMeasured(ctx)) {
            append(Loc.t("代理实际输入 ${ctx.proxyInput}，输出 ${ctx.proxyOutput}。客户端记录 ${ctx.used} tokens。",
                "Proxy input ${ctx.proxyInput}, output ${ctx.proxyOutput}. Client history ${ctx.used} tokens."))
        } else if (ctx.managed || ctx.proxyUsage.isNotEmpty()) {
            append(Loc.t("本轮缺少代理用量，仅显示客户端记录。", "No proxy sample for this turn. Showing client history."))
            append(when (ctx.proxyUsage) {
                "no_main_request" -> Loc.t("未观察到主模型请求。", " No main model request observed.")
                "missing_sample" -> Loc.t("请求未返回可识别的用量。", " Request returned no recognizable usage.")
                "store_unavailable" -> Loc.t("代理用量存储不可用。", " Proxy usage store unavailable.")
                else -> ""
            })
        } else {
            append(Loc.t("客户端记录。", "Client record."))
        }
        if (ctx.managed) {
            append("\n")
            append(Loc.t("内置引擎可管理更长历史，不扩大模型有效窗口。", "The built-in engine can manage longer history; it does not enlarge the effective model window."))
        }
        if (ctx.builtinHealth.isNotEmpty()) {
            val storage = String.format(java.util.Locale.ROOT, "%.1f", ctx.storageBytes / 1048576.0)
            append("\n")
            append(Loc.t("内置引擎：末次请求折叠 ${ctx.foldedItems} 项，本轮累计预计节省 ${ctx.savedTokens} tokens。引擎存储占用 $storage MiB。",
                "Built-in engine: last request folded ${ctx.foldedItems} items. Estimated turn savings: ${ctx.savedTokens} tokens. Engine storage: $storage MiB."))
            val reason = when (ctx.builtinReason) {
                "unknown_window" -> Loc.t("尚未确认模型有效窗口。", "Effective model window has not been confirmed.")
                "unsupported_request" -> Loc.t("本次请求格式不支持改写。", "This request format does not support rewriting.")
                "unparsable_request" -> Loc.t("无法解析本次请求格式。", "The request format could not be parsed.")
                "recovery_tools_unavailable" -> Loc.t("恢复工具不可用，已暂停新增折叠。", "Recovery tools unavailable. New folds paused.")
                "reserve_exceeds_window" -> Loc.t("预留输出预算超过模型窗口。", "Reserved output budget exceeds the model window.")
                "storage_unavailable" -> Loc.t("存储不足或写入失败，下次请求会重试。", "Storage is full or unavailable. Retrying on the next request.")
                "over_budget" -> Loc.t("折叠后仍超过预估输入预算。", "Still above estimated input budget after folding.")
                "plan_conflict" -> Loc.t("折叠计划冲突，本次保留原始请求。", "Folding plan conflicted. Original request retained.")
                "no_main_request" -> Loc.t("本轮未观察到可识别的主模型请求。", "No identifiable main model request this turn.")
                else -> ""
            }
            val status = when (ctx.builtinHealth) {
                "observe" -> Loc.t("仅观察，未执行改写。", "Observing only. No request rewrite.") +
                    reason.ifEmpty { Loc.t("原因未上报。", "Reason not reported.") }
                "budget" -> reason.ifEmpty { Loc.t("折叠后仍超出预估输入预算。", "Still above estimated input budget.") }
                "storage" -> reason.ifEmpty { Loc.t("存储不足或写入失败，下次请求会重试。", "Storage is full or unavailable. Retrying on the next request.") }
                "tools" -> reason.ifEmpty { Loc.t("恢复工具不可用，已暂停新增折叠。", "Recovery tools unavailable. New folds paused.") }
                "missing" -> Loc.t("未收到本轮内置引擎状态。", "No built-in status for this turn.")
                else -> reason
            }
            if (status.isNotEmpty()) append("\n$status")
        }
    }

    fun contextPercent(ctx: TurnContextDto): Int {
        if (ctx.size <= 0L) return 0
        val pct = 100.0 * contextUsed(ctx) / ctx.size
        return pct.toInt().coerceIn(0, 100)
    }

    fun quotePreview(text: String, hasImages: Boolean): String {
        val cleaned = text.replace(Regex("\\[\\[topic:[^\\]\\n]*\\]\\]"), "")
            .replace(Regex("\\s+"), " ").trim()
        val base = if (cleaned.isEmpty() && hasImages) Loc.t("图片或附件", "Image or attachment") else cleaned
        if (base.isEmpty()) return Loc.t("空消息", "Empty message")
        val cps = base.codePoints().toArray()
        return if (cps.size > 96) String(cps, 0, 96) + "…" else base
    }

    data class TopicKindStyle(
        val icon: String,
        val zh: String,
        val en: String,
    )

    fun topicKind(kind: String, title: String): TopicKindStyle {
        if (title.startsWith("[定时]")) return TopicKindStyle("clock", "定时", "Cron")
        return when (kind.trim().lowercase()) {
            "feature" -> TopicKindStyle("sparkles", "需求", "Feature")
            "bug" -> TopicKindStyle("bug", "Bug", "Bug")
            "investigate" -> TopicKindStyle("search", "排查", "Debug")
            else -> TopicKindStyle("channels", "常规", "General")
        }
    }
}

object MentionLogic {
    data class MentionRange(val start: Int, val end: Int, val memberKey: String)
    private data class Candidate(val token: String, val memberKey: String, val lower: String)

    private fun isHandleChar(ch: Char): Boolean =
        ch.code < 128 && (ch.isLetterOrDigit() || ch == '_' || ch == '-')

    private fun candidates(members: List<MemberView>): List<Candidate> {
        val out = mutableListOf<Candidate>()
        val seen = HashSet<String>()
        for (member in members) {
            for (raw in listOf(member.name, member.handle)) {
                val token = raw.trim().trimStart('@')
                if (token.isEmpty()) continue
                val full = "@$token"
                val key = full.lowercase()
                if (!seen.add(key)) continue
                out.add(Candidate(full, member.key, key))
            }
        }
        return out.sortedWith(compareByDescending<Candidate> { it.token.length }.thenBy { it.lower })
    }

    fun ranges(text: String, members: List<MemberView>): List<MentionRange> {
        if ('@' !in text || members.isEmpty()) return emptyList()
        val cands = candidates(members)
        val out = mutableListOf<MentionRange>()
        var i = 0
        while (i < text.length) {
            if (text[i] != '@') {
                i++
                continue
            }
            if (i > 0 && isHandleChar(text[i - 1])) {
                i++
                continue
            }
            var matched: Candidate? = null
            for (cand in cands) {
                if (i + cand.token.length > text.length) continue
                if (!text.regionMatches(i, cand.token, 0, cand.token.length, ignoreCase = true)) continue
                val end = i + cand.token.length
                if (end < text.length && isHandleChar(text[end])) continue
                matched = cand
                break
            }
            if (matched != null) {
                val end = i + matched.token.length
                out.add(MentionRange(i, end, matched.memberKey))
                i = end
            } else {
                i++
            }
        }
        return out
    }

    fun isMentioned(text: String, member: MemberView, members: List<MemberView>): Boolean =
        ranges(text, members).any { it.memberKey == member.key }

    fun tokenFor(member: MemberView, members: List<MemberView>): String {
        val label = "@" + member.name.trim()
        if (member.name.isNotBlank()) {
            val hits = ranges(label, members)
            if (hits.size == 1 && hits[0].start == 0 && hits[0].end == label.length && hits[0].memberKey == member.key) {
                return label
            }
        }
        return "@" + member.handle
    }

    fun insert(text: String, member: MemberView, members: List<MemberView>): String {
        val token = tokenFor(member, members) + " "
        return when {
            text.isEmpty() -> token
            text.endsWith(" ") || text.endsWith("\n") -> text + token
            else -> "$text $token"
        }
    }

    fun remove(text: String, memberKey: String, members: List<MemberView>): String {
        val hits = ranges(text, members).filter { it.memberKey == memberKey }
        if (hits.isEmpty()) return text
        val sb = StringBuilder(text)
        for (hit in hits.sortedByDescending { it.start }) {
            var end = hit.end
            if (end < sb.length && sb[end] == ' ') end++
            sb.delete(hit.start, end)
        }
        return sb.toString()
    }

    fun toggle(text: String, member: MemberView, members: List<MemberView>): String =
        if (isMentioned(text, member, members)) remove(text, member.key, members)
        else insert(text, member, members)
}
