package com.codebay.chat.core

class ApiException(message: String) : Exception(message)

object ApiParsing {
    private fun obj(value: JValue): JValue.Obj =
        value as? JValue.Obj ?: throw ApiException("expected object")

    private fun arr(value: JValue): JValue.Arr =
        value as? JValue.Arr ?: throw ApiException("expected array")

    private fun memberDto(item: WireMobileMember): MemberDto = MemberDto(
        profileId = item.profile_id.orEmpty(),
        avatar = item.avatar.orEmpty(),
        id = item.id.orEmpty(),
        handle = item.handle.orEmpty(),
        name = item.name.orEmpty(),
        remote = item.remote.orEmpty(),
        agentKind = item.agent_kind.orEmpty(),
        model = ChatFormat.modelDisplay(item.model.orEmpty()),
        enabled = item.enabled ?: true,
    )

    private fun groupDto(item: WireMobileGroup): GroupDto {
        val id = item.id?.takeIf { it.isNotEmpty() } ?: throw ApiException("group id")
        return GroupDto(
            id = id,
            kind = item.kind.orEmpty(),
            pinned = item.pinned ?: false,
            hiddenInAll = item.hidden_in_all ?: false,
            name = item.name.orEmpty(),
            avatar = item.avatar.orEmpty(),
            createdAt = item.created_at ?: 0L,
            updatedAt = item.updated_at ?: 0L,
            members = item.members.orEmpty().map(::memberDto),
        )
    }

    fun parseGroup(value: JValue): GroupDto = groupDto(WireMobileGroup.decode(value))

    fun parseGroups(value: JValue): List<GroupDto> =
        (WireMobileGroupsResponse.decode(value).groups ?: throw ApiException("groups")).map(::groupDto)

    private fun topicDto(item: WireMobileTopic): TopicDto {
        val id = item.id?.takeIf { it.isNotEmpty() } ?: throw ApiException("topic id")
        return TopicDto(
            id = id,
            title = item.title.orEmpty(),
            kind = item.kind?.ifEmpty { "general" } ?: "general",
            status = item.status?.ifEmpty { "open" } ?: "open",
            isMain = item.is_main ?: false,
            parentMsgId = item.parent_msg_id ?: 0L,
            doneMeans = item.done_means.orEmpty(),
            verifyState = item.verify_state.orEmpty(),
            createdAt = item.created_at ?: 0L,
            updatedAt = item.updated_at ?: 0L,
        )
    }

    fun parseTopic(value: JValue): TopicDto = topicDto(WireMobileTopic.decode(value))

    fun parseTopics(value: JValue): List<TopicDto> =
        (WireMobileTopicsResponse.decode(value).topics ?: throw ApiException("topics")).map(::topicDto)

    fun parseInbox(value: JValue): InboxDto {
        val root = WireMobileInboxResponse.decode(value)
        return InboxDto(
            selfAvatar = root.self_avatar.orEmpty(),
            groups = root.groups.orEmpty().map(::groupDto),
            topics = root.topics.orEmpty().mapValues { (_, rows) -> rows.map(::topicDto) },
            previews = root.previews.orEmpty().mapValues { (_, row) ->
                PreviewDto(id = row.id ?: 0L, text = row.text.orEmpty(), createdAt = row.created_at ?: 0L)
            },
        )
    }

    private fun parseTool(row: WireMobileTool, seq: Int): ToolDto? {
        val name = row.name?.trim().orEmpty()
        if (name.isEmpty()) return null
        return ToolDto(
            name = name,
            kind = row.kind ?: "",
            status = row.status ?: "",
            detail = row.detail ?: "",
            command = row.command ?: "",
            output = row.output ?: "",
            phaseIdx = (row.phase_idx ?: 0L).toInt(),
            phase = row.phase ?: "",
            startedMs = (row.started_ms ?: 0L),
            endedMs = (row.ended_ms ?: 0L),
            savedTokens = (row.saved_tokens ?: 0L),
            seq = seq,
        )
    }

    internal fun messageDto(item: WireMobileMessage): MessageDto {
        val id = (item.id ?: 0L)
        if (id <= 0L) throw ApiException("message id")
        val toolNames = item.tool_names.orEmpty()
        val parsedTools = item.tools.orEmpty().mapNotNull { parseTool(it, -1) }
        val declaredCount = (item.tool_count ?: 0L).toInt().coerceAtLeast(0)
        val tools = if (parsedTools.isNotEmpty()) {
            val total = maxOf(declaredCount, parsedTools.size)
            val base = total - parsedTools.size
            parsedTools.mapIndexed { index, tool -> tool.copy(seq = base + index) }
        } else {
            // Cached rows and legacy payloads carry only the newest tool names.
            // When the total is declared, the names occupy the newest window;
            // old payloads without tool_count start at sequence zero.
            val base = maxOf(0, declaredCount - toolNames.size)
            toolNames.mapIndexed { index, name -> ToolDto(name = name, seq = base + index) }
        }
        val toolCount = maxOf(declaredCount, tools.size)
        val names = if (tools.isNotEmpty()) tools.map { it.name } else toolNames
        val images = item.images.orEmpty().mapNotNull { row ->
            val mime = row.mime_type?.trim().orEmpty()
            val data = row.data.orEmpty()
            if (mime.isEmpty() || data.isEmpty() || data.length > 4_000_000) null else MessageImageDto(mime, data)
        }
        val mentions = item.mentions.orEmpty().filter { it.isNotBlank() }.take(32)
        val context = item.context?.let { row ->
            val size = (row.size ?: 0L)
            if (size <= 0L) null else TurnContextDto(
                used = (row.used ?: 0L),
                size = size,
                managed = (row.managed ?: false),
                proxyInput = (row.proxy_input ?: 0L),
                proxyOutput = (row.proxy_output ?: 0L),
                compact = row.compact ?: "",
                afterUsed = (row.after_used ?: 0L),
                afterSize = (row.after_size ?: 0L),
                builtinHealth = row.builtin_health ?: "",
                builtinReason = row.builtin_reason ?: "",
                proxyUsage = row.proxy_usage ?: "",
                foldedItems = row.folded_items ?: 0L,
                savedTokens = row.saved_tokens ?: 0L,
                storageBytes = row.storage_bytes ?: 0L,
            )
        }
        return MessageDto(
            id = id,
            senderId = item.sender_id ?: "",
            sender = item.sender ?: "",
            senderRemote = item.sender_remote ?: "",
            kind = item.kind ?: "",
            text = item.text ?: "",
            status = item.status ?: "",
            createdAt = (item.created_at ?: 0L),
            toolNames = names,
            tools = tools,
            toolCount = toolCount,
            images = images,
            mentions = mentions,
            triggerId = (item.trigger_id ?: 0L),
            durationMs = (item.duration_ms ?: 0L),
            workAction = item.work_action ?: "",
            dispatchMode = item.dispatch_mode ?: "",
            hop = (item.hop ?: 0L).toInt(),
            context = context,
            editable = (item.editable ?: false),
            retryable = (item.retryable ?: false),
            deletable = (item.deletable ?: false),
            progressText = item.progress_text.orEmpty(),
            toolWindowLoaded = parsedTools.isNotEmpty(),
            inputReceipts = item.input_receipts?.mapIndexedNotNull { index, row ->
                parseTool(row, -1 - index)?.takeIf(TurnPresentation::isInputReceipt)
            },
            inputReceiptCount = item.input_receipt_count?.coerceIn(0L, Int.MAX_VALUE.toLong())?.toInt(),
            toolIssueCount = item.tool_issue_count?.coerceIn(0L, Int.MAX_VALUE.toLong())?.toInt(),
        )
    }

    fun parseMessagePage(value: JValue): MessagePageDto {
        val root = WireMobileMessagesResponse.decode(value)
        return MessagePageDto(
            split = (root.split ?: false),
            nextPart = root.next_part ?: "",
            messages = root.messages.orEmpty().map(::messageDto),
            hasMore = (root.has_more ?: false),
        )
    }

    fun parseStoredMessages(value: JValue): List<MessageDto> =
        arr(value).items.map { messageDto(WireMobileMessage.decode(it)) }

    fun parseMessagePart(value: JValue): MessagePartDto {
        val root = WireMobileTextPart.decode(value)
        return MessagePartDto(
            id = (root.id ?: 0L),
            text = root.text ?: "",
            nextPart = root.next_part ?: "",
        )
    }

    fun parseMessageTools(value: JValue): MessageToolPageDto {
        val root = WireMobileToolPageResponse.decode(value)
        val start = (root.start ?: 0L).toInt().coerceAtLeast(0)
        val parsed = root.tools.orEmpty().mapNotNull { parseTool(it, -1) }
        val tools = parsed.mapIndexed { index, tool -> tool.copy(seq = start + index) }
        val total = maxOf((root.total ?: 0L).toInt(), start + tools.size)
        return MessageToolPageDto(
            tools = tools,
            total = total,
            start = start,
            hasMore = (root.has_more ?: false),
        )
    }

    fun parseTopicCreate(value: JValue): TopicCreateDto {
        val topic = topicDto(WireMobileTopic.decode(value))
        return TopicCreateDto(
            id = topic.id,
            title = topic.title,
            kind = topic.kind,
            status = topic.status,
            createdAt = topic.createdAt,
            updatedAt = topic.updatedAt,
        )
    }

    fun parseDmCreate(value: JValue): DmCreateDto {
        val root = WireMobileDmResponse.decode(value)
        val id = root.id ?: throw ApiException("dm id")
        if (id.isEmpty()) throw ApiException("dm id")
        return DmCreateDto(id)
    }

    fun parseFilePreview(value: JValue): FilePreviewDto {
        val root = WireMobileFilePreview.decode(value)
        val kind = root.kind?.ifEmpty { "text" } ?: "text"
        return FilePreviewDto(
            path = root.path ?: "",
            name = root.name ?: "",
            remote = root.remote ?: "",
            kind = kind,
            mimeType = root.mime_type ?: "",
            bytes = (root.bytes ?: 0L),
            modTime = (root.mod_time ?: 0L),
            text = root.text ?: "",
            startLine = (root.start_line ?: 0L).toInt(),
            endLine = (root.end_line ?: 0L).toInt(),
            totalLines = (root.total_lines ?: 0L).toInt(),
            targetLine = (root.target_line ?: 0L).toInt(),
            targetEndLine = (root.target_end_line ?: 0L).toInt(),
            truncated = (root.truncated ?: false),
            hasMore = (root.has_more ?: false),
            nextOffset = (root.next_offset ?: 0L).toInt(),
            data = root.data ?: "",
            width = (root.width ?: 0L).toInt(),
            height = (root.height ?: 0L).toInt(),
            immutable = (value as JValue.Obj).optBool("immutable"),
            source = value.optString("source").orEmpty(),
            digest = value.optString("digest").orEmpty(),
        )
    }

    fun parseOk(value: JValue) {
        val root = WireMobileOkResponse.decode(value)
        if (root.ok != true) throw ApiException("not ok")
    }

    /** Parses the authenticated desktop direct-capability response. */
    fun parseDirectInfo(value: JValue): DirectInfo {
        val root = obj(value)
        val version = (root.get("v") as? JValue.Num)?.longOrNull()
        if (version != 1L) throw ApiException("direct version")
        val direct = root.optBool("direct", false)
        val id = root.optString("id") ?: ""
        if (!direct) return DirectInfo(id = id, direct = false, tlsPort = 0, tlsFingerprint = "")
        if (!id.matches(Regex("[A-Za-z0-9_-]{8,64}"))) throw ApiException("direct id")
        val port = (root.get("tls_port") as? JValue.Num)?.longOrNull()
        if (port == null || port !in 1..65535) throw ApiException("direct port")
        val fingerprint = root.optString("tls_fingerprint") ?: ""
        if (!fingerprint.matches(Regex("[a-f0-9]{64}"))) throw ApiException("direct fingerprint")
        return DirectInfo(id, true, port.toInt(), fingerprint)
    }
}
