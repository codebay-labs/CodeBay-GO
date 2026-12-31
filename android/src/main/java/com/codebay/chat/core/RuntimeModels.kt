package com.codebay.chat.core

data class RuntimeQueueItemDto(
    val id: String = "",
    val text: String = "",
    val images: Int = 0,
)

data class RuntimeMemberDto(
    val state: String = "",
    val activeMsgId: Long = 0L,
    val queued: Int = 0,
    val lastError: String = "",
    val queue: List<RuntimeQueueItemDto> = emptyList(),
    val startedAt: Long = 0L,
    val activeTask: String = "",
    val activeTool: String = "",
    val toolCount: Int = 0,
    val worktreeBranch: String = "",
    val unavailableUntil: Long = 0L,
)

data class RuntimeTopicDto(
    val groupId: String = "",
    val paused: Boolean = false,
    val members: Map<String, RuntimeMemberDto> = emptyMap(),
)

data class RuntimeRemoteHostDto(
    val host: String = "",
    val connected: Boolean = true,
    val reconnecting: Boolean = false,
    val error: String = "",
)

data class RuntimePendingOptionDto(
    val id: String = "",
    val name: String = "",
    val kind: String = "",
)

data class RuntimeElicitFieldDto(
    val name: String = "",
    val title: String = "",
    val description: String = "",
    val type: String = "string",
    val required: Boolean = false,
    val options: List<String> = emptyList(),
    val multi: Boolean = false,
)

data class RuntimePendingDto(
    val groupId: String = "",
    val topicId: String = "",
    val memberId: String = "",
    val kind: String = "",
    val requestId: Long = 0L,
    val expiresAt: Long = 0L,
    val title: String = "",
    val detail: String = "",
    val toolKind: String = "",
    val locations: List<String> = emptyList(),
    val options: List<RuntimePendingOptionDto> = emptyList(),
    val fields: List<RuntimeElicitFieldDto> = emptyList(),
)

data class RuntimeSnapshotDto(
    val runningCount: Int = 0,
    val topics: Map<String, RuntimeTopicDto> = emptyMap(),
    val remote: List<RuntimeRemoteHostDto> = emptyList(),
    val pending: List<RuntimePendingDto> = emptyList(),
    val updatedAt: Long = 0L,
)

enum class RuntimeSheet { None, Actions, Member, Queue, Elicit, Edit }

enum class RuntimeConfirmKind { DeleteMessage, CancelTopic, CancelMember, ResetMember, ClearQueue }

data class RuntimeConfirm(
    val kind: RuntimeConfirmKind,
    val groupId: String,
    val topicId: String,
    val memberId: String = "",
    val messageId: Long = 0L,
    val itemId: String = "",
) {
    val key: String
        get() = "${kind.name}|$groupId|$topicId|$memberId|$messageId|$itemId"
}

data class RuntimeUiState(
    val snapshots: Map<String, RuntimeSnapshotDto> = emptyMap(),
    val loading: Boolean = false,
    val error: String = "",
    val busy: Boolean = false,
    val sheet: RuntimeSheet = RuntimeSheet.None,
    val sheetGroupId: String = "",
    val sheetTopicId: String = "",
    val sheetMemberId: String = "",
    val editTargetId: Long = 0L,
    val editGroupId: String = "",
    val editTopicId: String = "",
    val editOriginal: String = "",
    val editText: String = "",
    val editHasImages: Boolean = false,
    val editConfirmedThrough: Long = 0L,
    val editError: String = "",
    val confirm: RuntimeConfirm? = null,
    val elicitTarget: RuntimePendingDto? = null,
    val elicitValues: Map<String, String> = emptyMap(),
    val elicitMulti: Map<String, Set<String>> = emptyMap(),
    val elicitError: String = "",
)

data class RuntimeTopicSummary(
    val running: Int = 0,
    val needsInput: Int = 0,
    val errors: Int = 0,
    val queued: Int = 0,
    val pending: Int = 0,
    val paused: Boolean = false,
    val offlineHosts: List<String> = emptyList(),
) {
    val attentionRequired: Boolean
        get() = needsInput > 0 || pending > 0 || paused || errors > 0 || queued > 0 || offlineHosts.isNotEmpty()

    val primaryOffline: Boolean
        get() = needsInput == 0 && pending == 0 && !paused && errors == 0 &&
            running == 0 && queued == 0 && offlineHosts.isNotEmpty()
}

object RuntimeApiParsing {
    private fun parseQueue(items: List<WireMobileRuntimeQueueItem>?): List<RuntimeQueueItemDto> {
        return items.orEmpty().mapNotNull { row ->
            val id = row.id?.trim().orEmpty()
            if (id.isEmpty() || id.length > 256) return@mapNotNull null
            RuntimeQueueItemDto(
                id = id,
                text = row.text ?: "",
                images = (row.images ?: 0L).toInt().coerceAtLeast(0),
            )
        }.take(64)
    }

    private fun parseMember(row: WireMobileRuntimeMember): RuntimeMemberDto = RuntimeMemberDto(
        state = row.state?.trim().orEmpty(),
        activeMsgId = (row.active_msg_id ?: 0L).coerceAtLeast(0L),
        queued = (row.queued ?: 0L).toInt().coerceAtLeast(0),
        lastError = row.last_error ?: "",
        queue = parseQueue(row.queue),
        startedAt = (row.started_at ?: 0L),
        activeTask = row.active_task ?: "",
        activeTool = row.active_tool ?: "",
        toolCount = (row.tool_count ?: 0L).toInt().coerceAtLeast(0),
        worktreeBranch = row.worktree_branch ?: "",
        unavailableUntil = (row.unavailable_until ?: 0L),
    )

    private fun parsePending(row: WireMobileRuntimePending): RuntimePendingDto? {
        val groupId = row.group_id?.trim().orEmpty()
        val topicId = row.topic_id?.trim().orEmpty()
        val memberId = row.member_id?.trim().orEmpty()
        val kind = row.kind?.trim().orEmpty()
        val requestId = (row.request_id ?: 0L)
        if (groupId.isEmpty() || topicId.isEmpty() || memberId.isEmpty() || requestId <= 0L) return null
        if (kind != "permission" && kind != "elicit") return null
        val options = row.options?.mapNotNull { option ->
            val id = option.id?.trim().orEmpty()
            if (id.isEmpty()) return@mapNotNull null
            RuntimePendingOptionDto(
                id = id,
                name = option.name ?: id,
                kind = option.kind ?: "",
            )
        }.orEmpty().take(16)
        val fields = row.fields?.mapNotNull { field ->
            val name = field.name?.trim().orEmpty()
            if (name.isEmpty()) return@mapNotNull null
            val type = field.type ?: "string"
            RuntimeElicitFieldDto(
                name = name,
                title = field.title?.ifEmpty { null } ?: name,
                description = field.description ?: "",
                type = type,
                required = (field.required ?: false),
                options = field.options.orEmpty().take(32),
                multi = (field.multi ?: false) || type == "array",
            )
        }.orEmpty().take(10)
        val locations = row.locations.orEmpty().take(8)
        return RuntimePendingDto(
            groupId = groupId,
            topicId = topicId,
            memberId = memberId,
            kind = kind,
            requestId = requestId,
            expiresAt = (row.expires_at ?: 0L),
            title = row.title ?: "",
            detail = row.detail ?: "",
            toolKind = row.tool_kind ?: "",
            locations = locations,
            options = options,
            fields = fields,
        )
    }

    fun parseSnapshot(value: JValue): RuntimeSnapshotDto {
        val root = WireMobileRuntimeView.decode(value)
        val topics = LinkedHashMap<String, RuntimeTopicDto>()
        root.topics?.forEach { (topicId, row) ->
            val members = LinkedHashMap<String, RuntimeMemberDto>()
            row.members?.forEach { (memberId, member) ->
                members[memberId] = parseMember(member)
            }
            if (topicId.isNotEmpty()) {
                topics[topicId] = RuntimeTopicDto(
                    groupId = row.group_id?.trim().orEmpty(),
                    paused = (row.paused ?: false),
                    members = members,
                )
            }
            if (topics.size >= 64) return@forEach
        }
        val remote = root.remote?.mapNotNull { row ->
            val host = row.host?.trim().orEmpty()
            if (host.isEmpty()) return@mapNotNull null
            RuntimeRemoteHostDto(
                host = host,
                connected = (row.connected ?: false),
                reconnecting = (row.reconnecting ?: false),
                error = row.error ?: "",
            )
        }.orEmpty().take(32)
        val pending = root.pending?.mapNotNull(::parsePending).orEmpty().take(32)
        return RuntimeSnapshotDto(
            runningCount = (root.running_count ?: 0L).toInt().coerceAtLeast(0),
            topics = topics,
            remote = remote,
            pending = pending,
            updatedAt = (root.updated_at ?: 0L),
        )
    }

    fun requireOk(value: JValue) {
        val root = WireMobileOkResponse.decode(value)
        if (!(root.ok ?: false)) throw JsonException("ok")
    }

    fun parseMessageId(value: JValue): Long {
        val root = WireMobileRuntimeEditResponse.decode(value)
        val id = (root.message_id ?: 0L)
        if (id <= 0L) throw JsonException("message_id")
        return id
    }
}

object RuntimeHelpers {
    fun snapshot(state: ChatUiState, groupId: String): RuntimeSnapshotDto? =
        state.runtime.snapshots[groupId]

    fun pendingForGroup(state: ChatUiState, groupId: String): List<RuntimePendingDto> =
        snapshot(state, groupId)?.pending.orEmpty()

    fun pendingForTopic(state: ChatUiState, groupId: String, topicId: String): List<RuntimePendingDto> {
        if (topicId.isEmpty()) return pendingForGroup(state, groupId)
        return pendingForGroup(state, groupId).filter { it.topicId == topicId }
    }

    fun pendingForConv(state: ChatUiState, conv: Conversation): List<RuntimePendingDto> {
        val groupId = conv.channelId
        if (groupId.isEmpty()) return emptyList()
        val pending = pendingForGroup(state, groupId)
        return when (conv.type) {
            "topic" -> pending.filter { it.topicId == conv.topicRaw }
            "dm" -> {
                val topicId = state.routes["dm:${conv.ref}"]?.topicId.orEmpty()
                if (topicId.isEmpty()) pending else pending.filter { it.topicId == topicId }
            }
            else -> pending
        }
    }

    fun totalPending(state: ChatUiState): Int {
        val seen = HashSet<String>()
        var total = 0
        for (snapshot in state.runtime.snapshots.values) {
            for (item in snapshot.pending) {
                val key = "${item.groupId}|${item.topicId}|${item.memberId}|${item.kind}|${item.requestId}"
                if (seen.add(key)) total += 1
            }
        }
        return total
    }

    private fun priority(member: RuntimeMemberDto): Int = when (member.state) {
        "running" -> 4
        "needs_input" -> 5
        "error", "quota_exhausted" -> 3
        else -> if (member.queued > 0) 2 else 0
    }

    fun memberRuntime(state: ChatUiState, member: MemberView): RuntimeMemberDto? {
        val groupIds = buildList {
            if (member.group.isNotEmpty()) add(member.group)
            val dmId = member.dmId.orEmpty()
            if (dmId.isNotEmpty() && dmId != member.group) add(dmId)
        }
        var best: RuntimeMemberDto? = null
        var bestPriority = 0
        for (groupId in groupIds) {
            val snapshot = snapshot(state, groupId) ?: continue
            for (topic in snapshot.topics.values) {
                val runtime = topic.members[member.id] ?: continue
                val score = priority(runtime)
                if (score > bestPriority) {
                    best = runtime
                    bestPriority = score
                }
            }
        }
        return best
    }

    // Current group-chat avatars reflect the selected topic rather than
    // stale errors from another topic, channel or direct message.
    fun avatarRuntime(state: ChatUiState, member: MemberView, route: Route?): RuntimeMemberDto? {
        if (route == null) return memberRuntime(state, member)
        if (member.id.isEmpty() || (member.group != route.groupId && member.dmId != route.groupId)) return null
        return memberRuntimeInTopic(state, route.groupId, route.topicId, member.id)
    }

    fun isMemberError(runtime: RuntimeMemberDto?): Boolean =
        runtime?.state == "error" || runtime?.state == "quota_exhausted"

    fun memberRuntimeInTopic(
        state: ChatUiState,
        groupId: String,
        topicId: String,
        memberId: String,
    ): RuntimeMemberDto? = snapshot(state, groupId)?.topics?.get(topicId)?.members?.get(memberId)

    fun topicPaused(state: ChatUiState, groupId: String, topicId: String): Boolean =
        snapshot(state, groupId)?.topics?.get(topicId)?.paused == true

    fun topicMembers(
        state: ChatUiState,
        groupId: String,
        topicId: String,
    ): Map<String, RuntimeMemberDto> = snapshot(state, groupId)?.topics?.get(topicId)?.members.orEmpty()

    fun disconnectedRemote(state: ChatUiState, groupId: String): List<RuntimeRemoteHostDto> =
        snapshot(state, groupId)?.remote.orEmpty().filter { !it.connected || it.reconnecting }

    fun topicSummary(state: ChatUiState, groupId: String, topicId: String): RuntimeTopicSummary {
        val members = topicMembers(state, groupId, topicId)
        return RuntimeTopicSummary(
            running = members.values.count { it.state == "running" },
            needsInput = members.values.count { it.state == "needs_input" },
            errors = members.values.count { it.state == "error" || it.state == "quota_exhausted" },
            queued = members.values.sumOf { it.queue.size.coerceAtLeast(it.queued) },
            pending = pendingForTopic(state, groupId, topicId).size,
            paused = topicPaused(state, groupId, topicId),
            offlineHosts = disconnectedRemote(state, groupId).map { it.host },
        )
    }

    fun stateLabel(state: String): Pair<String, String> = when (state) {
        "running" -> "运行中" to "Running"
        "needs_input" -> "待响应" to "Needs input"
        "error" -> "出错" to "Error"
        "quota_exhausted" -> "额度耗尽" to "Quota exhausted"
        else -> "空闲" to "Idle"
    }
}
