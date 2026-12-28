package com.codebay.chat.core

import android.content.SharedPreferences
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.lifecycle.ViewModel
import androidx.lifecycle.ViewModelProvider
import androidx.lifecycle.viewModelScope
import com.codebay.chat.Bridge
import com.codebay.chat.HttpFailure
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlin.math.min

class ChatViewModel(
    private val prefs: SharedPreferences,
    private val sessions: SessionStore,
) : ViewModel() {
    class Factory(
        private val prefs: SharedPreferences,
        private val sessions: SessionStore,
    ) : ViewModelProvider.Factory {
        @Suppress("UNCHECKED_CAST")
        override fun <T : ViewModel> create(modelClass: Class<T>): T = ChatViewModel(prefs, sessions) as T
    }

    @Volatile
    private var bridge: Bridge? = null
    private var generation = 0
    private var refreshing = false
    private var creating = false
    private var opening = false
    private var foreground = false
    private var delayMs = 0L
    private var retryAt = 0L
    private var ticks = 0
    private var toastSeq = 0L
    private var localMessageSeq = 0L
    private val focusedInputs = HashSet<String>()

    private val repository = ChatRepository { action, args ->
        withContext(Dispatchers.IO) {
            val current = bridge ?: throw HttpFailure(401)
            current.call(action, args)
        }
    }

    var state by mutableStateOf(
        ChatUiState(
            themeMode = ThemeMode.fromKey(prefs.getString("theme", "system")),
            pairedBefore = prefs.getBoolean("pairedBefore", false),
        ),
    )
        private set

    init {
        restoreSession()
        viewModelScope.launch {
            while (isActive) {
                delay(2500)
                poll()
            }
        }
    }

    private fun restoreSession() {
        val saved = sessions.load() ?: return
        val restored = runCatching { Bridge.restore(saved.endpoint, saved.token) }.getOrNull()
        if (restored == null) {
            sessions.clear()
            return
        }
        bridge = restored
        prefs.edit().putBoolean("pairedBefore", true).apply()
        state = state.copy(
            screen = Screen.Home,
            overlay = Overlay.None,
            variant = Variant.Normal,
            active = true,
            computer = restored.address,
            pairedBefore = true,
        )
        refresh()
    }

    private fun now(): Long = System.currentTimeMillis()

    private fun toast(text: String) {
        state = state.copy(toast = ToastMessage(++toastSeq, text))
    }

    fun clearToast(id: Long) {
        if (state.toast?.id == id) state = state.copy(toast = null)
    }

    fun onForegroundChanged(active: Boolean) {
        foreground = active
        if (active) {
            ticks = 0
            retryAt = 0L
            poll()
        }
    }

    fun onInputFocus(id: String, focused: Boolean) {
        if (focused) focusedInputs.add(id) else focusedInputs.remove(id)
    }

    fun setThemeMode(mode: ThemeMode) {
        prefs.edit().putString("theme", mode.key).apply()
        state = state.copy(themeMode = mode)
    }

    private fun resetSession(screen: Screen) {
        generation++
        bridge = null
        sessions.clear()
        refreshing = false
        creating = false
        opening = false
        delayMs = 0L
        retryAt = 0L
        ticks = 0
        focusedInputs.clear()
        val theme = state.themeMode
        val paired = state.pairedBefore
        state = ChatUiState(screen = screen, themeMode = theme, pairedBefore = paired)
    }

    private fun openScreen(screen: Screen) {
        if (screen == Screen.Connect || screen == Screen.Scan) {
            resetSession(screen)
            return
        }
        state = state.copy(screen = screen, overlay = Overlay.None)
        if (ChatHelpers.showingMessages(state)) loadMessages()
    }

    fun openConnect() = openScreen(Screen.Connect)

    fun openScan() = openScreen(Screen.Scan)

    fun showDenied() {
        if (state.screen == Screen.Scan) state = state.copy(screen = Screen.Denied)
    }

    fun showFailed() {
        if (state.screen == Screen.Scan) state = state.copy(screen = Screen.Failed)
    }

    private fun guardUnauthorized(): Boolean {
        if (state.variant == Variant.Unauthorized) {
            openConnect()
            return true
        }
        return false
    }

    fun openHome() {
        if (!guardUnauthorized()) openScreen(Screen.Home)
    }

    fun openContacts() {
        if (!guardUnauthorized()) openScreen(Screen.Contacts)
    }

    fun openMe() {
        if (!guardUnauthorized()) openScreen(Screen.Me)
    }

    fun openSettings() {
        // Handled by the Activity through the screen callback.
    }

    fun submitQr(qr: String) {
        if (state.screen != Screen.Scan) return
        val gen = generation
        state = state.copy(screen = Screen.Pairing, overlay = Overlay.None)
        viewModelScope.launch {
            val result = withContext(Dispatchers.IO) { runCatching { Bridge.pair(qr) } }
            if (gen != generation) return@launch
            val paired = result.getOrNull()
            if (paired == null) {
                state = state.copy(screen = Screen.Failed)
                return@launch
            }
            bridge = paired
            val credential = paired.credential()
            sessions.save(credential.first, credential.second)
            prefs.edit().putBoolean("pairedBefore", true).apply()
            state = state.copy(pairedBefore = true, computer = paired.address, active = true)
            openScreen(Screen.Home)
            refresh()
        }
    }

    private fun pageFingerprint(): String {
        val s = state
        return "${s.screen}|${ChatHelpers.currentChatKey(s)}|${
            if (s.screen == Screen.Group) s.groupTab else s.homeFilter
        }"
    }

    private fun refresh(manual: Boolean = false) {
        if (!state.active) return
        if (manual || !state.inboxLoaded) state = state.copy(showInboxRefresh = true)
        if (refreshing) return
        val gen = generation
        val fingerprint = pageFingerprint()
        refreshing = true
        viewModelScope.launch {
            try {
                val inbox = repository.loadChannels()
                if (gen != generation || creating || opening) return@launch
                // The first index is shared by all tabs, even if a search started in flight.
                if (state.inboxLoaded && pageFingerprint() != fingerprint) return@launch
                if (state.inboxLoaded && !state.showInboxRefresh && state.variant == Variant.Normal && focusedInputs.isNotEmpty()) return@launch
                applyIndex(inbox)
                if (gen != generation) return@launch
                if (state.screen == Screen.Group && state.groupTab == GroupTab.Messages &&
                    !state.routes.containsKey("group:${state.groupId}")
                ) {
                    state = state.copy(groupTab = GroupTab.Topics)
                }
                val key = ChatHelpers.currentChatKey(state)
                val missingRoute = key.isNotEmpty() && !state.routes.containsKey(key) &&
                    !(state.screen == Screen.Group && state.topics.containsKey(state.groupId))
                val missingTopic = state.screen == Screen.NewTopic &&
                    !state.topics.containsKey(state.newTopicGroup)
                if (missingRoute || missingTopic) {
                    state = state.copy(screen = Screen.Home, overlay = Overlay.None)
                }
                delayMs = 0L
                retryAt = 0L
                state = state.copy(pageError = 0, variant = Variant.Normal)
                if (ChatHelpers.showingMessages(state)) loadMessages()
            } catch (failure: HttpFailure) {
                if (failure.status == 401) {
                    handleUnauthorized(ChatHelpers.showingMessages(state))
                    return@launch
                }
                if (gen == generation && (!state.inboxLoaded || pageFingerprint() == fingerprint)) {
                    backoff()
                    state = state.copy(variant = Variant.Offline)
                }
            } catch (_: Exception) {
                if (gen == generation && (!state.inboxLoaded || pageFingerprint() == fingerprint)) {
                    backoff()
                    state = state.copy(variant = Variant.Offline)
                }
            } finally {
                if (gen == generation) {
                    refreshing = false
                    if (state.showInboxRefresh) state = state.copy(showInboxRefresh = false)
                }
            }
        }
    }

    private fun applyIndex(inbox: InboxDto) {
        val members = mutableMapOf<String, MemberView>()
        val groups = mutableListOf<GroupDto>()
        val topics = mutableMapOf<String, List<TopicView>>()
        val routes = mutableMapOf<String, Route>()
        val convs = mutableListOf<Conversation>()

        fun registerMember(member: MemberDto, group: GroupDto): MemberView {
            val key = ChatKeys.memberKey(group.id, member)
            members[key]?.let { return it }
            val view = MemberView(
                key = key,
                profile = member.profileId,
                group = group.id,
                id = member.id,
                avatar = member.avatar,
                agent = member.agentKind,
                name = member.name.ifEmpty { member.handle },
                handle = member.handle,
                host = member.remote.ifEmpty { Loc.t("本机", "Local") },
                model = ChatFormat.modelDisplay(member.model).ifEmpty { member.agentKind.ifEmpty { "Agent" } },
                color = "c${1 + (members.size % 5)}",
            )
            members[key] = view
            return view
        }

        for ((group, groupTopics) in inbox.groups.map { it to (inbox.topics[it.id] ?: emptyList()) }) {
            val memberViews = group.members.map { registerMember(it, group) }
            val dm = group.kind == "dm"
            if (dm && memberViews.isEmpty()) continue
            val main = groupTopics.firstOrNull { it.isMain } ?: if (dm) groupTopics.firstOrNull() else null
            val type = if (dm) "dm" else "group"
            val peer = memberViews.firstOrNull()
            val ref = if (dm) peer!!.key else group.id
            if (dm) {
                members[ref] = members.getValue(ref).copy(dmId = group.id)
            } else {
                groups.add(group.copy(memberKeys = memberViews.map { it.key }))
            }
            if (main != null) routes["$type:$ref"] = Route(group.id, main.id)
            convs.add(
                Conversation(
                    type = type,
                    ref = ref,
                    pinned = group.pinned,
                    title = if (dm) peer!!.name else group.name,
                    preview = if (dm) peer!!.model else memberViews.joinToString("、") { it.name },
                    host = memberViews.joinToString(" ") { it.host },
                ),
            )
            if (dm) continue
            val topicList = groupTopics.filter { !it.isMain }.map { topic ->
                TopicView(
                    id = ChatKeys.topicKey(group.id, topic.id),
                    rawId = topic.id,
                    groupId = group.id,
                    title = topic.title,
                    kind = topic.kind,
                    status = topic.status,
                    doneMeans = topic.doneMeans,
                    parent = topic.parentMsgId,
                    verify = ChatKeys.verifyState(topic.verifyState),
                )
            }
            topics[group.id] = topicList
            for (topic in topicList) {
                routes["topic:${topic.id}"] = Route(group.id, topic.rawId)
                convs.add(
                    Conversation(
                        type = "topic",
                        ref = topic.id,
                        title = topic.title,
                        preview = group.name,
                        groupId = group.id,
                        topicRaw = topic.rawId,
                        doneMeans = topic.doneMeans,
                        parent = topic.parent,
                        verify = topic.verify,
                    ),
                )
            }
        }

        val working = state.copy(
            groups = groups,
            members = members,
            topics = topics,
            routes = routes,
            convs = convs,
            previews = inbox.previews,
            selfAvatar = inbox.selfAvatar,
        )
        val seen = state.seen.toMutableMap()
        val updatedTopics = topics.mapValues { it.value.toMutableList() }.toMutableMap()
        val updatedConvs = convs.map { conv ->
            val key = "${conv.type}:${conv.ref}"
            val route = routes[key]
            val latest = route?.let { inbox.previews[it.topicId] }
            val cached = state.pages[key]?.list?.lastOrNull()
            val preview = when {
                cached != null && (latest == null || cached.id >= latest.id) ->
                    PreviewDto(cached.id, cached.text, cached.createdAt)
                else -> latest
            }
            if (!seen.containsKey(key)) seen[key] = preview?.id ?: 0L
            if (preview == null) return@map conv
            if (key == ChatHelpers.currentChatKey(working) && ChatHelpers.showingMessages(working) && foreground) {
                seen[key] = preview.id
            }
            val unread = if (preview.id > (seen[key] ?: 0L)) 1 else 0
            val time = ChatHelpers.stamp(preview.createdAt)
            if (conv.type == "topic") {
                val list = updatedTopics[conv.groupId]
                val index = list?.indexOfFirst { it.id == conv.ref } ?: -1
                if (list != null && index >= 0) {
                    list[index] = list[index].copy(preview = preview.text, time = time, unread = unread)
                }
            }
            conv.copy(
                unread = unread,
                preview = preview.text,
                timestamp = preview.createdAt,
                time = time,
            )
        }.sortedWith(compareByDescending { it.timestamp })

        state = state.copy(
            groups = groups,
            members = members,
            inboxLoaded = true,
            memberList = ChatHelpers.rebuildDirectory(members),
            topics = updatedTopics,
            convs = updatedConvs,
            routes = routes,
            previews = inbox.previews,
            selfAvatar = inbox.selfAvatar,
            seen = seen,
        )
    }

    private fun latestPreview(key: String): PreviewDto? {
        val route = state.routes[key] ?: return null
        val latest = state.previews[route.topicId]
        val cached = state.pages[key]?.list?.lastOrNull()
        return when {
            cached != null && (latest == null || cached.id >= latest.id) ->
                PreviewDto(cached.id, cached.text, cached.createdAt)
            else -> latest
        }
    }

    private fun applyPreviewForKey(key: String) {
        val conv = state.convs.firstOrNull { "${it.type}:${it.ref}" == key } ?: return
        val preview = latestPreview(key)
        val seen = state.seen.toMutableMap()
        if (!seen.containsKey(key)) seen[key] = preview?.id ?: 0L
        if (preview == null) {
            state = state.copy(seen = seen)
            return
        }
        if (key == ChatHelpers.currentChatKey(state) && ChatHelpers.showingMessages(state) && foreground) {
            seen[key] = preview.id
        }
        val unread = if (preview.id > (seen[key] ?: 0L)) 1 else 0
        val time = ChatHelpers.stamp(preview.createdAt)
        var updatedTopics = state.topics
        if (conv.type == "topic") {
            val list = state.topics[conv.groupId]?.toMutableList()
            val index = list?.indexOfFirst { it.id == conv.ref } ?: -1
            if (list != null && index >= 0) {
                list[index] = list[index].copy(preview = preview.text, time = time, unread = unread)
                updatedTopics = state.topics + (conv.groupId to list)
            }
        }
        state = state.copy(
            seen = seen,
            convs = state.convs.map {
                if (it === conv) {
                    it.copy(
                        unread = unread,
                        preview = preview.text,
                        timestamp = preview.createdAt,
                        time = time,
                    )
                } else it
            },
            topics = updatedTopics,
        )
    }

    private fun backoff() {
        delayMs = min(16000L, (if (delayMs == 0L) 1250L else delayMs) * 2)
        retryAt = now() + delayMs
    }

    private fun handleUnauthorized(showingMessages: Boolean) {
        sessions.clear()
        if (showingMessages) {
            generation++
            bridge = null
            state = state.copy(active = false, variant = Variant.Unauthorized, overlay = Overlay.None)
        } else {
            resetSession(Screen.Connect)
            toast(Loc.t("会话已失效，请重新扫码", "Session expired. Please scan again."))
        }
    }

    fun loadMessages(older: Boolean = false, force: Boolean = false) {
        val key = ChatHelpers.currentChatKey(state)
        if (!state.active || !ChatHelpers.showingMessages(state)) return
        val route = state.routes[key]
        if (route == null) {
            refresh(manual = true)
            return
        }
        val page = state.pages[key] ?: PageState()
        if (page.busy) {
            if (force) {
                state = state.copy(pages = state.pages + (key to page.copy(again = true)))
            }
            return
        }
        state = state.copy(pages = state.pages + (key to page.copy(busy = true)))
        val gen = generation
        viewModelScope.launch {
            try {
                val before = if (older && (state.pages[key]?.list?.isNotEmpty() == true)) {
                    state.pages.getValue(key).list.first().id
                } else 0L
                val isCurrent = {
                    gen == generation && ChatHelpers.currentChatKey(state) == key
                }
                var data: MessagePageDto = repository.fetchPage(route, before, isCurrent) ?: return@launch
                if (gen != generation || ChatHelpers.currentChatKey(state) != key) return@launch
                val incoming = data.messages.toMutableList()
                val currentPage = state.pages[key] ?: PageState()
                val boundary = currentPage.list.lastOrNull()?.id
                if (!older && boundary != null && incoming.isNotEmpty()) {
                    var cursor = incoming.minOf { it.id }
                    while (data.hasMore && cursor > boundary) {
                        if (!foreground || gen != generation || ChatHelpers.currentChatKey(state) != key) {
                            return@launch
                        }
                        data = repository.fetchPage(route, cursor, isCurrent) ?: return@launch
                        if (data.messages.isEmpty()) break
                        val next = data.messages.minOf { it.id }
                        if (next >= cursor) throw ApiException("invalid pagination cursor")
                        incoming.addAll(data.messages)
                        cursor = next
                    }
                }
                val floor = incoming.minOfOrNull { it.id } ?: Long.MAX_VALUE
                val keep = when {
                    older -> currentPage.list
                    data.hasMore -> currentPage.list.filter { it.id < floor }
                    else -> emptyList()
                }
                val merged = LinkedHashMap<Long, MessageDto>()
                keep.forEach { merged[it.id] = it }
                incoming.forEach { message ->
                    val old = merged[message.id]
                    merged[message.id] = if (old != null) ToolWindows.reconcile(old, message) else message
                }
                val sorted = merged.values.sortedBy { it.id }
                val knownIds = state.pages[key]?.list?.map { it.id }?.toSet().orEmpty()
                val freshServer = if (older) emptyList() else sorted.filter { it.id !in knownIds }
                val pendingAfter = reconcilePending(state.pendingMessages[key].orEmpty(), freshServer)
                val more = if (older || keep.isEmpty()) {
                    data.hasMore && incoming.isNotEmpty()
                } else {
                    currentPage.hasMore
                }
                state = state.copy(
                    pages = state.pages + (key to currentPage.copy(list = sorted, hasMore = more, loaded = true)),
                    pendingMessages = if (pendingAfter.isEmpty()) {
                        state.pendingMessages - key
                    } else {
                        state.pendingMessages + (key to pendingAfter)
                    },
                )
                applyPreviewForKey(key)
                if (key == ChatHelpers.currentChatKey(state)) {
                    delayMs = 0L
                    retryAt = 0L
                    if (state.variant == Variant.Offline) {
                        state = state.copy(variant = Variant.Normal, pageError = 0)
                    }
                }
            } catch (failure: HttpFailure) {
                if (failure.status == 401) {
                    handleUnauthorized(ChatHelpers.showingMessages(state))
                    return@launch
                }
                if (key == ChatHelpers.currentChatKey(state)) {
                    state = state.copy(pageError = failure.status)
                    backoff()
                    if (state.variant != Variant.Offline) {
                        state = state.copy(variant = Variant.Offline)
                    }
                }
            } catch (_: Exception) {
                if (key == ChatHelpers.currentChatKey(state)) {
                    state = state.copy(pageError = 0)
                    backoff()
                    if (state.variant != Variant.Offline) {
                        state = state.copy(variant = Variant.Offline)
                    }
                }
            } finally {
                if (gen == generation) {
                    val latest = state.pages[key]
                    if (latest != null) {
                        val again = latest.again
                        state = state.copy(
                            pages = state.pages + (key to latest.copy(busy = false, again = false)),
                        )
                        if (again && key == ChatHelpers.currentChatKey(state)) {
                            loadMessages(false, true)
                        }
                    }
                }
            }
        }
    }

    fun sendMessage() {
        val key = ChatHelpers.currentChatKey(state)
        val route = state.routes[key]
        if (!state.active || route == null || state.sending.contains(key)) return
        val text = (state.drafts[key] ?: "").replace('\u00a0', ' ').trim()
        val images = state.draftImages[key].orEmpty()
        if (text.isEmpty() && images.isEmpty()) return
        if (text.isNotEmpty() && (text.codePointCount(0, text.length) > 16000 ||
                text.toByteArray(Charsets.UTF_8).size > 16384)
        ) {
            toast(Loc.t("消息过长，请分段发送", "Message too long. Split it into parts."))
            return
        }
        val draft = state.drafts[key] ?: ""
        val quote = state.quotes[key]
        val gen = generation
        val localId = --localMessageSeq
        val pending = MessageDto(
            id = localId,
            kind = "user",
            text = text,
            status = "sending",
            createdAt = System.currentTimeMillis(),
            images = images.map { MessageImageDto(it.mimeType, it.data) },
            triggerId = quote?.id ?: 0L,
        )
        state = state.copy(
            sending = state.sending + key,
            pendingMessages = state.pendingMessages + (key to (state.pendingMessages[key].orEmpty() + pending)),
            drafts = state.drafts - key,
            draftImages = state.draftImages - key,
            quotes = state.quotes - key,
        )
        fun restoreDraft() {
            val currentDraft = state.drafts[key] ?: ""
            val currentImages = state.draftImages[key].orEmpty()
            val pendingLeft = state.pendingMessages[key].orEmpty().filterNot { it.id == localId }
            state = state.copy(
                pendingMessages = if (pendingLeft.isEmpty()) {
                    state.pendingMessages - key
                } else {
                    state.pendingMessages + (key to pendingLeft)
                },
                drafts = if (currentDraft.isEmpty()) state.drafts + (key to draft) else state.drafts,
                draftImages = if (currentImages.isEmpty()) state.draftImages + (key to images) else state.draftImages,
                quotes = if (quote != null && state.quotes[key] == null) {
                    state.quotes + (key to quote)
                } else {
                    state.quotes
                },
            )
        }
        viewModelScope.launch {
            try {
                repository.send(route, text, images, quote?.id ?: 0L)
                if (gen != generation) return@launch
                val pendingSent = state.pendingMessages[key].orEmpty().map {
                    if (it.id == localId) it.copy(status = "sent") else it
                }
                if (pendingSent.isNotEmpty()) {
                    state = state.copy(pendingMessages = state.pendingMessages + (key to pendingSent))
                }
                if (ChatHelpers.currentChatKey(state) == key) loadMessages(false, true)
            } catch (failure: HttpFailure) {
                if (failure.status == 401) {
                    if (gen == generation) restoreDraft()
                    handleUnauthorized(ChatHelpers.showingMessages(state))
                    return@launch
                }
                if (gen == generation) {
                    restoreDraft()
                    state = state.copy(failedKey = key)
                    toast(Loc.t("发送未确认，草稿已保留", "Send unconfirmed. Draft kept."))
                }
            } catch (_: Exception) {
                if (gen == generation) {
                    restoreDraft()
                    state = state.copy(failedKey = key)
                    toast(Loc.t("发送未确认，草稿已保留", "Send unconfirmed. Draft kept."))
                }
            } finally {
                if (gen == generation) {
                    state = state.copy(sending = state.sending - key)
                }
            }
        }
    }

    private fun reconcilePending(pending: List<MessageDto>, server: List<MessageDto>): List<MessageDto> {
        if (pending.isEmpty()) return pending
        val available = server.filter { it.kind == "user" }.toMutableList()
        val remaining = mutableListOf<MessageDto>()
        for (item in pending) {
            val match = available.indexOfFirst { message ->
                message.text == item.text &&
                    message.images.size == item.images.size &&
                    message.triggerId == item.triggerId
            }
            if (match >= 0) available.removeAt(match) else remaining += item
        }
        return remaining
    }

    fun createTopic() {
        val title = state.newTopicDraft.trim()
        val groupId = state.newTopicGroup
        if (title.isEmpty() || creating) return
        if (title.toByteArray(Charsets.UTF_8).size > 512) {
            toast(Loc.t("标题过长，请缩短后重试", "Shorten the title and retry"))
            return
        }
        creating = true
        val gen = generation
        viewModelScope.launch {
            try {
                val item = repository.createTopic(groupId, title)
                if (gen != generation) return@launch
                val group = ChatHelpers.findGroup(state, groupId) ?: throw ApiException("group")
                val topic = TopicView(
                    id = ChatKeys.topicKey(groupId, item.id),
                    rawId = item.id,
                    groupId = groupId,
                    title = item.title,
                    kind = item.kind,
                    status = item.status,
                )
                val topicList = listOf(topic) + (state.topics[groupId] ?: emptyList())
                val conv = Conversation(
                    type = "topic",
                    ref = topic.id,
                    title = topic.title,
                    preview = group.name,
                    groupId = groupId,
                    topicRaw = item.id,
                )
                state = state.copy(
                    topics = state.topics + (groupId to topicList),
                    convs = listOf(conv) + state.convs,
                    routes = state.routes + ("topic:${topic.id}" to Route(groupId, item.id)),
                )
                if (state.screen == Screen.NewTopic && state.newTopicGroup == groupId) {
                    openTopicChat(topic.id)
                }
            } catch (failure: HttpFailure) {
                if (failure.status == 401) {
                    handleUnauthorized(ChatHelpers.showingMessages(state))
                } else if (gen == generation) {
                    toast(Loc.t("创建未确认，请刷新话题列表", "Creation unconfirmed. Refresh topics."))
                }
            } catch (_: Exception) {
                if (gen == generation) {
                    toast(Loc.t("创建未确认，请刷新话题列表", "Creation unconfirmed. Refresh topics."))
                }
            } finally {
                if (gen == generation) creating = false
            }
        }
    }

    fun openDM(memberKey: String) {
        val member = state.members[memberKey]
        if (member == null || member.id.isEmpty()) {
            toast(Loc.t("请更新电脑端后再试", "Update the desktop app first"))
            return
        }
        if (opening) return
        opening = true
        val gen = generation
        val page = state.screen
        val origin = state.overlay
        viewModelScope.launch {
            try {
                val lookup = repository.openDm(member.group, member.id)
                if (gen != generation) return@launch
                val group = lookup.group
                val peerDto = group.members.first()
                val key = ChatKeys.memberKey(group.id, peerDto)
                val existing = state.members[key]
                val peer = (existing ?: MemberView(
                    key = key,
                    profile = peerDto.profileId,
                    group = group.id,
                    id = peerDto.id,
                    avatar = peerDto.avatar,
                    agent = peerDto.agentKind,
                    name = peerDto.name.ifEmpty { peerDto.handle },
                    handle = peerDto.handle,
                    host = peerDto.remote.ifEmpty { Loc.t("本机", "Local") },
                    model = ChatFormat.modelDisplay(peerDto.model).ifEmpty { peerDto.agentKind.ifEmpty { "Agent" } },
                    color = "c${1 + (state.members.size % 5)}",
                )).copy(dmId = group.id)
                val members = state.members + (key to peer)
                var convs = state.convs
                if (convs.none { it.type == "dm" && it.ref == key }) {
                    convs = listOf(
                        Conversation(
                            type = "dm",
                            ref = key,
                            title = peer.name,
                            host = peer.host,
                            preview = peer.model,
                        ),
                    ) + convs
                }
                state = state.copy(
                    members = members,
                    memberList = ChatHelpers.rebuildDirectory(members),
                    routes = state.routes + ("dm:$key" to Route(group.id, lookup.topic.id)),
                    convs = convs,
                )
                if (state.screen == page && state.overlay == origin) openDmChat(key)
            } catch (failure: HttpFailure) {
                if (failure.status == 401) {
                    handleUnauthorized(ChatHelpers.showingMessages(state))
                } else if (gen == generation) {
                    toast(Loc.t("无法开启私聊，请检查成员和连接", "Cannot open chat. Check member and connection."))
                }
            } catch (_: Exception) {
                if (gen == generation) {
                    toast(Loc.t("无法开启私聊，请检查成员和连接", "Cannot open chat. Check member and connection."))
                }
            } finally {
                if (gen == generation) opening = false
            }
        }
    }

    fun openGroup(groupId: String) {
        if (guardUnauthorized()) return
        val id = groupId.ifEmpty { state.groupId }
        val tab = if (state.routes.containsKey("group:$id")) GroupTab.Messages else GroupTab.Topics
        state = state.copy(groupId = id, groupTab = tab, screen = Screen.Group, overlay = Overlay.None)
        if (ChatHelpers.showingMessages(state)) loadMessages()
    }

    fun openGroupTopics(groupId: String? = null) {
        if (guardUnauthorized()) return
        val id = groupId ?: state.groupId
        state = state.copy(groupId = id, groupTab = GroupTab.Topics, screen = Screen.Group, overlay = Overlay.None)
    }

    fun openTopicChat(topicKey: String) {
        if (guardUnauthorized()) return
        val found = ChatHelpers.findTopic(state, topicKey) ?: return
        val group = found.second ?: return
        val fromHome = when (state.screen) {
            Screen.Home -> true
            Screen.TopicChat -> state.topicFromHome
            else -> false
        }
        state = state.copy(
            topicId = topicKey,
            groupId = group.id,
            screen = Screen.TopicChat,
            topicFromHome = fromHome,
            overlay = Overlay.None,
        )
        if (ChatHelpers.showingMessages(state)) loadMessages()
    }

    fun openDmChat(memberKey: String) {
        if (guardUnauthorized()) return
        val key = ChatHelpers.memberKeyOf(state, memberKey)
        if (!state.routes.containsKey("dm:$key")) {
            openDM(key)
            return
        }
        state = state.copy(dmKey = key, screen = Screen.DmChat, overlay = Overlay.None)
        if (ChatHelpers.showingMessages(state)) loadMessages()
    }

    fun openNewTopic(groupId: String?) {
        if (guardUnauthorized()) return
        if (groupId.isNullOrEmpty()) {
            toast(Loc.t("请先在电脑创建群聊", "Create a group on your computer first"))
            return
        }
        state = state.copy(
            newTopicGroup = groupId,
            newTopicDraft = "",
            screen = Screen.NewTopic,
            overlay = Overlay.None,
        )
    }

    fun goNewTopic() {
        if (guardUnauthorized()) return
        if (state.screen != Screen.Home) {
            openNewTopic(state.groupId)
        } else if (state.groups.size > 1) {
            state = state.copy(overlay = Overlay.Groups)
        } else {
            openNewTopic(state.groups.firstOrNull()?.id)
        }
    }

    fun openOverlay(overlay: Overlay) {
        if (guardUnauthorized()) return
        state = state.copy(overlay = overlay)
    }

    fun closeOverlay() {
        state = state.copy(overlay = Overlay.None)
    }

    fun openConfirm(repair: Boolean) {
        state = state.copy(repair = repair, unpairFailed = false, overlay = Overlay.Confirm)
    }

    fun openDmPicker() {
        if (state.memberList.isEmpty()) {
            toast(Loc.t("暂无成员", "No members yet"))
            return
        }
        openOverlay(Overlay.DmPicker)
    }

    fun switchGroupTab(tab: GroupTab) {
        if (guardUnauthorized()) return
        if (tab == GroupTab.Messages && !state.routes.containsKey(ChatHelpers.currentChatKey(state))) {
            toast(Loc.t("该群暂无主话题", "No main topic in this group"))
            return
        }
        state = state.copy(groupTab = tab)
        if (ChatHelpers.showingMessages(state)) loadMessages()
    }

    fun unpair() {
        if (state.unpairing) return
        val gen = generation
        val repair = state.repair
        state = state.copy(unpairing = true)
        viewModelScope.launch {
            try {
                repository.unpair()
                if (gen != generation) return@launch
                sessions.clear()
                prefs.edit().remove("pairedBefore").apply()
                state = state.copy(pairedBefore = false)
                if (repair) {
                    openScreen(Screen.Scan)
                } else {
                    openScreen(Screen.Connect)
                    toast(Loc.t("已取消配对", "Unpaired"))
                }
            } catch (failure: HttpFailure) {
                if (failure.status == 401) {
                    handleUnauthorized(ChatHelpers.showingMessages(state))
                } else if (gen == generation) {
                    state = state.copy(unpairing = false, unpairFailed = true)
                }
            } catch (_: Exception) {
                if (gen == generation) {
                    state = state.copy(unpairing = false, unpairFailed = true)
                }
            }
        }
    }

    fun forgetLocal() {
        sessions.clear()
        prefs.edit().remove("pairedBefore").apply()
        state = state.copy(pairedBefore = false)
        openScreen(Screen.Connect)
    }

    fun toggleTool(toolKey: String) {
        if (guardUnauthorized()) return
        val current = state.openTools[toolKey] ?: false
        state = state.copy(openTools = state.openTools + (toolKey to !current))
    }

    fun loadOlderTools(messageId: Long) {
        if (!state.active || messageId <= 0L) return
        val key = ChatHelpers.currentChatKey(state)
        val route = state.routes[key] ?: return
        val loadKey = "$key:$messageId"
        if (state.loadingTools.contains(loadKey)) return
        val currentPage = state.pages[key] ?: return
        val message = currentPage.list.firstOrNull { it.id == messageId } ?: return
        val loaded = ToolWindows.normalize(message.tools)
        if (loaded.isEmpty()) return
        val before = ToolWindows.loadCursor(loaded)
        val total = maxOf(message.toolCount, loaded.size)
        if (before <= 0 || total <= loaded.size) return
        state = state.copy(loadingTools = state.loadingTools + loadKey)
        val gen = generation
        viewModelScope.launch {
            try {
                val isCurrent = { gen == generation && ChatHelpers.currentChatKey(state) == key }
                val page = repository.fetchTools(route, messageId, before, isCurrent) ?: return@launch
                if (gen != generation || ChatHelpers.currentChatKey(state) != key) return@launch
                val latestPage = state.pages[key] ?: return@launch
                val updated = latestPage.list.map { item ->
                    if (item.id != messageId) {
                        item
                    } else {
                        val merged = ToolWindows.mergeOlder(item.tools, page.tools)
                        item.copy(
                            tools = merged,
                            toolNames = merged.map { it.name },
                            toolCount = maxOf(item.toolCount, page.total, merged.size),
                            toolHistory = true,
                        )
                    }
                }
                state = state.copy(pages = state.pages + (key to latestPage.copy(list = updated)))
            } catch (failure: HttpFailure) {
                if (failure.status == 401) {
                    handleUnauthorized(ChatHelpers.showingMessages(state))
                    return@launch
                }
                if (gen == generation) toast(Loc.t("加载更早工具记录失败", "Failed to load earlier tool calls"))
            } catch (_: Exception) {
                if (gen == generation) toast(Loc.t("加载更早工具记录失败", "Failed to load earlier tool calls"))
            } finally {
                if (gen == generation && state.loadingTools.contains(loadKey)) {
                    state = state.copy(loadingTools = state.loadingTools - loadKey)
                }
            }
        }
    }

    fun setFilter(filter: HomeFilter) {
        state = state.copy(homeFilter = filter)
    }

    fun setHomeQuery(query: String) {
        state = state.copy(homeQuery = query)
    }

    fun setContactQuery(query: String) {
        state = state.copy(contactQuery = query)
    }

    fun setDraft(key: String, text: String) {
        if (key.isEmpty()) return
        state = state.copy(drafts = if (text.isEmpty()) state.drafts - key else state.drafts + (key to text))
    }

    fun setNewTopicDraft(text: String) {
        state = state.copy(newTopicDraft = text)
    }

    fun insertMention(handle: String) {
        val key = ChatHelpers.currentChatKey(state)
        if (key.isEmpty()) return
        val route = state.routes[key]
        val members = route?.let { ChatHelpers.membersOf(state, it.groupId) }.orEmpty()
        val member = members.firstOrNull { it.handle == handle || it.key == handle || it.name == handle }
        if (member != null) {
            val current = state.drafts[key] ?: ""
            if (MentionLogic.isMentioned(current, member, members)) return
            val next = MentionLogic.insert(current, member, members)
            state = state.copy(drafts = if (next.isEmpty()) state.drafts - key else state.drafts + (key to next))
            return
        }
        val current = state.drafts[key] ?: ""
        val next = if (current.isEmpty() || current.endsWith(" ") || current.endsWith("\n")) {
            "$current@$handle "
        } else {
            "$current @$handle "
        }
        state = state.copy(drafts = state.drafts + (key to next))
    }

    fun toggleMention(memberKey: String) {
        val key = ChatHelpers.currentChatKey(state)
        if (key.isEmpty()) return
        val route = state.routes[key] ?: return
        val members = ChatHelpers.membersOf(state, route.groupId)
        val member = members.firstOrNull { it.key == memberKey || it.handle == memberKey } ?: return
        val current = state.drafts[key] ?: ""
        val next = MentionLogic.toggle(current, member, members)
        state = state.copy(drafts = if (next.isEmpty()) state.drafts - key else state.drafts + (key to next))
    }

    fun addDraftImage(image: DraftImage) {
        val key = ChatHelpers.currentChatKey(state)
        if (key.isEmpty()) return
        val current = state.draftImages[key].orEmpty()
        if (current.size >= 4) {
            toast(Loc.t("最多添加 4 张图片", "Up to 4 images"))
            return
        }
        val mime = image.mimeType.lowercase()
        if (mime !in setOf("image/png", "image/jpeg", "image/webp", "image/gif")) {
            toast(Loc.t("图片读取失败或超过大小限制", "Could not read image or image too large"))
            return
        }
        val bytes = runCatching { java.util.Base64.getDecoder().decode(image.data) }.getOrNull()
        if (bytes == null || bytes.isEmpty()) {
            toast(Loc.t("图片读取失败或超过大小限制", "Could not read image or image too large"))
            return
        }
        val existing = current.sumOf {
            runCatching { java.util.Base64.getDecoder().decode(it.data).size }.getOrDefault(0)
        }
        if (existing + bytes.size > 2 * 1024 * 1024) {
            toast(Loc.t("图片总大小超过限制", "Images are too large in total"))
            return
        }
        state = state.copy(draftImages = state.draftImages + (key to (current + image)))
    }

    fun removeDraftImage(key: String, index: Int) {
        val current = state.draftImages[key].orEmpty()
        if (index !in current.indices) return
        val next = current.toMutableList().also { it.removeAt(index) }
        state = state.copy(
            draftImages = if (next.isEmpty()) state.draftImages - key else state.draftImages + (key to next),
        )
    }

    fun quoteMessage(message: MessageDto) {
        val key = ChatHelpers.currentChatKey(state)
        val route = state.routes[key] ?: return
        val members = ChatHelpers.membersOf(state, route.groupId)
        val sender = members.firstOrNull { it.id == message.senderId }
            ?: members.firstOrNull { it.name == message.sender || it.handle == message.sender }
        val author = when (message.kind) {
            "user" -> Loc.t("你", "You")
            "member" -> sender?.name ?: message.sender.ifEmpty { Loc.t("成员", "Member") }
            else -> message.sender
        }
        val preview = ChatFormat.quotePreview(message.text, message.images.isNotEmpty())
        state = state.copy(quotes = state.quotes + (key to QuoteTarget(message.id, author, preview)))
        if (message.kind == "member" && sender != null && state.screen != Screen.DmChat) {
            val draft = state.drafts[key] ?: ""
            if (!MentionLogic.isMentioned(draft, sender, members)) {
                val next = MentionLogic.insert(draft, sender, members)
                state = state.copy(drafts = state.drafts + (key to next))
            }
        }
    }

    fun clearQuote() {
        val key = ChatHelpers.currentChatKey(state)
        if (key.isEmpty() || !state.quotes.containsKey(key)) return
        state = state.copy(quotes = state.quotes - key)
    }

    fun notify(text: String) {
        toast(text)
    }

    fun refreshAction() {
        if (guardUnauthorized()) return
        if (state.overlay != Overlay.None) state = state.copy(overlay = Overlay.None)
        refresh(manual = true)
    }

    fun retryConnection() {
        if (guardUnauthorized()) return
        if (ChatHelpers.showingMessages(state)) loadMessages(false, true) else refresh(manual = true)
    }

    fun goBack(): Boolean {
        val current = state
        if (current.unpairing) return true
        if (current.overlay != Overlay.None) {
            state = current.copy(overlay = Overlay.None)
            return true
        }
        if (current.screen == Screen.Connect || current.screen == Screen.Home) return false
        if (!current.active) {
            openScreen(Screen.Connect)
            return true
        }
        if (current.screen == Screen.TopicChat) {
            if (current.topicFromHome) openScreen(Screen.Home) else openGroupTopics(current.groupId)
            return true
        }
        if (current.screen == Screen.NewTopic) {
            openGroupTopics(current.newTopicGroup)
            return true
        }
        openScreen(Screen.Home)
        return true
    }

    private fun poll() {
        if (!state.active || !foreground || state.unpairing || creating || opening) return
        if (now() < retryAt) return
        val showing = ChatHelpers.showingMessages(state)
        if (showing) {
            loadMessages()
        } else if ((state.variant == Variant.Offline || ++ticks % 6 == 0) &&
            state.overlay == Overlay.None && state.screen != Screen.NewTopic && focusedInputs.isEmpty()
        ) {
            refresh()
        }
    }
}
