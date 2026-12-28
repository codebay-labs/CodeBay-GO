package com.codebay.chat.core

import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId

enum class Screen {
    Connect, Scan, Pairing, Denied, Failed, Home, Contacts, Me, Group, TopicChat, DmChat, NewTopic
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
)

data class TopicView(
    val id: String,
    val rawId: String,
    val groupId: String,
    val title: String,
    val doneMeans: String = "",
    val parent: Long = 0L,
    val verify: String = "",
    val preview: String = "",
    val time: String = "",
    val unread: Int = 0,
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
)

data class Route(val groupId: String, val topicId: String)

data class PageState(
    val list: List<MessageDto> = emptyList(),
    val hasMore: Boolean = false,
    val busy: Boolean = false,
    val again: Boolean = false,
)

data class ToastMessage(val id: Long, val text: String)

data class ChatUiState(
    val screen: Screen = Screen.Connect,
    val overlay: Overlay = Overlay.None,
    val themeMode: ThemeMode = ThemeMode.System,
    val pairedBefore: Boolean = false,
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
    val drafts: Map<String, String> = emptyMap(),
    val openTools: Map<String, Boolean> = emptyMap(),
    val sending: Set<String> = emptySet(),
    val failedKey: String = "",
    val previews: Map<String, PreviewDto> = emptyMap(),
    val seen: Map<String, Long> = emptyMap(),
    val groupId: String = "",
    val topicId: String = "",
    val dmKey: String = "",
    val newTopicGroup: String = "",
    val newTopicDraft: String = "",
    val repair: Boolean = false,
    val unpairing: Boolean = false,
    val unpairFailed: Boolean = false,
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

    fun memberKeyOf(state: ChatUiState, handleOrKey: String): String {
        if (state.members.containsKey(handleOrKey)) return handleOrKey
        return state.members.values.firstOrNull { it.handle == handleOrKey }?.key ?: handleOrKey
    }

    fun unreadTotal(state: ChatUiState): Int = state.convs.sumOf { it.unread }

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
            if (member.dmId != null) entry.member = member
        }
        return entries.values.map { it.member.copy(aliases = it.aliases.joinToString(" ")) }
    }

    fun filteredConvs(state: ChatUiState, query: String): List<Conversation> {
        val q = query.trim().lowercase()
        return state.convs.filter { conv ->
            if (state.homeFilter != HomeFilter.All && conv.type != state.homeFilter.key) return@filter false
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
