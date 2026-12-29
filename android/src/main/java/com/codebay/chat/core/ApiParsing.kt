package com.codebay.chat.core

class ApiException(message: String) : Exception(message)

object ApiParsing {
    private fun obj(value: JValue): JValue.Obj =
        value as? JValue.Obj ?: throw ApiException("expected object")

    private fun arr(value: JValue): JValue.Arr =
        value as? JValue.Arr ?: throw ApiException("expected array")

    private fun parseMember(value: JValue): MemberDto {
        val item = obj(value)
        return MemberDto(
            profileId = item.optString("profile_id") ?: "",
            avatar = item.optString("avatar") ?: "",
            id = item.optString("id") ?: "",
            handle = item.optString("handle") ?: "",
            name = item.optString("name") ?: "",
            remote = item.optString("remote") ?: "",
            agentKind = item.optString("agent_kind") ?: "",
            model = ChatFormat.modelDisplay(item.optString("model") ?: ""),
            enabled = item.optBool("enabled", true),
        )
    }

    fun parseGroup(value: JValue): GroupDto {
        val item = obj(value)
        val id = item.optString("id") ?: throw ApiException("group id")
        if (id.isEmpty()) throw ApiException("group id")
        val members = item.get("members")?.let { arr(it).items.map(::parseMember) } ?: emptyList()
        return GroupDto(
            id = id,
            kind = item.optString("kind") ?: "",
            pinned = item.optBool("pinned", false),
            hiddenInAll = item.optBool("hidden_in_all", false),
            name = item.optString("name") ?: "",
            avatar = item.optString("avatar") ?: "",
            createdAt = item.optLong("created_at", 0L),
            updatedAt = item.optLong("updated_at", 0L),
            members = members,
        )
    }

    fun parseGroups(value: JValue): List<GroupDto> {
        val root = obj(value)
        return root.arr("groups").items.map(::parseGroup)
    }

    fun parseTopic(value: JValue): TopicDto {
        val item = obj(value)
        val id = item.optString("id") ?: throw ApiException("topic id")
        if (id.isEmpty()) throw ApiException("topic id")
        return TopicDto(
            id = id,
            title = item.optString("title") ?: "",
            kind = item.optString("kind")?.ifEmpty { "general" } ?: "general",
            status = item.optString("status")?.ifEmpty { "open" } ?: "open",
            isMain = item.optBool("is_main", false),
            parentMsgId = item.optLong("parent_msg_id", 0L),
            doneMeans = item.optString("done_means") ?: "",
            verifyState = item.optString("verify_state") ?: "",
            createdAt = item.optLong("created_at", 0L),
            updatedAt = item.optLong("updated_at", 0L),
        )
    }

    fun parseTopics(value: JValue): List<TopicDto> =
        obj(value).arr("topics").items.map(::parseTopic)

    fun parseInbox(value: JValue): InboxDto {
        val root = obj(value)
        val groups = root.get("groups")?.let { arr(it).items.map(::parseGroup) } ?: emptyList()
        val topics = mutableMapOf<String, List<TopicDto>>()
        root.get("topics")?.let { raw ->
            for ((groupId, list) in obj(raw).fields) {
                topics[groupId] = arr(list).items.map(::parseTopic)
            }
        }
        val previews = mutableMapOf<String, PreviewDto>()
        root.get("previews")?.let { raw ->
            for ((topicId, item) in obj(raw).fields) {
                val row = obj(item)
                previews[topicId] = PreviewDto(
                    id = row.optLong("id", 0L),
                    text = row.optString("text") ?: "",
                    createdAt = row.optLong("created_at", 0L),
                )
            }
        }
        return InboxDto(
            selfAvatar = root.optString("self_avatar") ?: "",
            groups = groups,
            topics = topics,
            previews = previews,
        )
    }

    private fun parseTool(row: JValue.Obj, seq: Int): ToolDto? {
        val name = row.optString("name")?.trim().orEmpty()
        if (name.isEmpty()) return null
        return ToolDto(
            name = name,
            kind = row.optString("kind") ?: "",
            status = row.optString("status") ?: "",
            detail = row.optString("detail") ?: "",
            command = row.optString("command") ?: "",
            output = row.optString("output") ?: "",
            phaseIdx = row.optLong("phase_idx", 0L).toInt(),
            phase = row.optString("phase") ?: "",
            startedMs = row.optLong("started_ms", 0L),
            endedMs = row.optLong("ended_ms", 0L),
            savedTokens = row.optLong("saved_tokens", 0L),
            seq = seq,
        )
    }

    private fun parseMessage(value: JValue): MessageDto {
        val item = obj(value)
        val id = item.optLong("id", 0L)
        if (id <= 0L) throw ApiException("message id")
        val toolNames = item.get("tool_names")?.let { runCatching { arr(it).strings() }.getOrNull() } ?: emptyList()
        val parsedTools = item.get("tools")?.let { raw ->
            arr(raw).items.mapNotNull { entry ->
                val row = entry as? JValue.Obj ?: return@mapNotNull null
                parseTool(row, -1)
            }
        } ?: emptyList()
        val declaredCount = item.optLong("tool_count", 0L).toInt().coerceAtLeast(0)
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
        val images = item.get("images")?.let { raw ->
            runCatching {
                arr(raw).items.mapNotNull { entry ->
                    val row = entry as? JValue.Obj ?: return@mapNotNull null
                    val mime = row.optString("mime_type")?.trim().orEmpty()
                    val data = row.optString("data") ?: ""
                    if (mime.isEmpty() || data.isEmpty() || data.length > 4_000_000) return@mapNotNull null
                    MessageImageDto(mime, data)
                }
            }.getOrNull() ?: emptyList()
        } ?: emptyList()
        val mentions = item.get("mentions")?.let { raw ->
            runCatching { arr(raw).strings().filter { it.isNotBlank() }.take(32) }.getOrNull() ?: emptyList()
        } ?: emptyList()
        val context = (item.get("context") as? JValue.Obj)?.let { row ->
            val size = row.optLong("size", 0L)
            if (size <= 0L) null else TurnContextDto(
                used = row.optLong("used", 0L),
                size = size,
                managed = row.optBool("managed", false),
                proxyInput = row.optLong("proxy_input", 0L),
                proxyOutput = row.optLong("proxy_output", 0L),
                compact = row.optString("compact") ?: "",
                afterUsed = row.optLong("after_used", 0L),
                afterSize = row.optLong("after_size", 0L),
            )
        }
        return MessageDto(
            id = id,
            senderId = item.optString("sender_id") ?: "",
            sender = item.optString("sender") ?: "",
            senderRemote = item.optString("sender_remote") ?: "",
            kind = item.optString("kind") ?: "",
            text = item.optString("text") ?: "",
            status = item.optString("status") ?: "",
            createdAt = item.optLong("created_at", 0L),
            toolNames = names,
            tools = tools,
            toolCount = toolCount,
            images = images,
            mentions = mentions,
            triggerId = item.optLong("trigger_id", 0L),
            durationMs = item.optLong("duration_ms", 0L),
            workAction = item.optString("work_action") ?: "",
            dispatchMode = item.optString("dispatch_mode") ?: "",
            hop = item.optLong("hop", 0L).toInt(),
            context = context,
            editable = item.optBool("editable", false),
            retryable = item.optBool("retryable", false),
            deletable = item.optBool("deletable", false),
        )
    }

    fun parseMessagePage(value: JValue): MessagePageDto {
        val root = obj(value)
        return MessagePageDto(
            split = root.optBool("split", false),
            nextPart = root.optString("next_part") ?: "",
            messages = root.get("messages")?.let { arr(it).items.map(::parseMessage) } ?: emptyList(),
            hasMore = root.optBool("has_more", false),
        )
    }

    fun parseStoredMessages(value: JValue): List<MessageDto> =
        arr(value).items.map(::parseMessage)

    fun parseMessagePart(value: JValue): MessagePartDto {
        val root = obj(value)
        return MessagePartDto(
            id = root.optLong("id", 0L),
            text = root.optString("text") ?: "",
            nextPart = root.optString("next_part") ?: "",
        )
    }

    fun parseMessageTools(value: JValue): MessageToolPageDto {
        val root = obj(value)
        val start = root.optLong("start", 0L).toInt().coerceAtLeast(0)
        val parsed = root.get("tools")?.let { raw ->
            arr(raw).items.mapNotNull { entry ->
                val row = entry as? JValue.Obj ?: return@mapNotNull null
                parseTool(row, -1)
            }
        } ?: emptyList()
        val tools = parsed.mapIndexed { index, tool -> tool.copy(seq = start + index) }
        val total = maxOf(root.optLong("total", 0L).toInt(), start + tools.size)
        return MessageToolPageDto(
            tools = tools,
            total = total,
            start = start,
            hasMore = root.optBool("has_more", false),
        )
    }

    fun parseTopicCreate(value: JValue): TopicCreateDto {
        val root = obj(value)
        val id = root.optString("id") ?: throw ApiException("topic id")
        if (id.isEmpty()) throw ApiException("topic id")
        return TopicCreateDto(
            id = id,
            title = root.optString("title") ?: "",
            kind = root.optString("kind")?.ifEmpty { "general" } ?: "general",
            status = root.optString("status")?.ifEmpty { "open" } ?: "open",
            createdAt = root.optLong("created_at", 0L),
            updatedAt = root.optLong("updated_at", 0L),
        )
    }

    fun parseDmCreate(value: JValue): DmCreateDto {
        val root = obj(value)
        val id = root.optString("id") ?: throw ApiException("dm id")
        if (id.isEmpty()) throw ApiException("dm id")
        return DmCreateDto(id)
    }

    fun parseFilePreview(value: JValue): FilePreviewDto {
        val root = obj(value)
        val kind = root.optString("kind")?.ifEmpty { "text" } ?: "text"
        return FilePreviewDto(
            path = root.optString("path") ?: "",
            name = root.optString("name") ?: "",
            remote = root.optString("remote") ?: "",
            kind = kind,
            mimeType = root.optString("mime_type") ?: "",
            bytes = root.optLong("bytes", 0L),
            modTime = root.optLong("mod_time", 0L),
            text = root.optString("text") ?: "",
            startLine = root.optLong("start_line", 0L).toInt(),
            endLine = root.optLong("end_line", 0L).toInt(),
            totalLines = root.optLong("total_lines", 0L).toInt(),
            targetLine = root.optLong("target_line", 0L).toInt(),
            targetEndLine = root.optLong("target_end_line", 0L).toInt(),
            truncated = root.optBool("truncated", false),
            hasMore = root.optBool("has_more", false),
            nextOffset = root.optLong("next_offset", 0L).toInt(),
            data = root.optString("data") ?: "",
            width = root.optLong("width", 0L).toInt(),
            height = root.optLong("height", 0L).toInt(),
        )
    }

    fun parseOk(value: JValue) {
        val root = obj(value)
        if (!root.bool("ok")) throw ApiException("not ok")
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
