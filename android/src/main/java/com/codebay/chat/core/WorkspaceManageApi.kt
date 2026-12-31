package com.codebay.chat.core

/** Maps workspace management, search, artifact, and diff actions to chatbridge HTTP routes. */
object WorkspaceManageBridgeActions {
    val WRITE_ACTIONS: Set<String> = setOf(
        "group_create",
        "group_update",
        "group_delete",
        "topic_create_ext",
        "topic_update",
        "topic_clear",
        "topic_delete",
        "topic_verify",
        "artifact_upload",
    )

    private fun requireId(args: Map<String, Any?>, key: String): String {
        val value = args[key] as? String ?: throw IllegalArgumentException(key)
        val bytes = value.toByteArray(Charsets.UTF_8)
        require(bytes.size in 1..200 && value.none { it.isISOControl() })
        return value
    }

    internal fun dispatchOrNull(
        action: String,
        args: Map<String, Any?>,
        request: (String, Map<String, Any?>?) -> JValue,
        encodeQuery: (String) -> String,
    ): JValue? = when (action) {
        "group_detail" -> {
            val groupId = requireId(args, "group_id")
            request("groups/detail?group_id=${encodeQuery(groupId)}", null)
        }
        "group_create" -> {
            val name = (args["name"] as? String)?.trim().orEmpty()
            val projectKey = (args["project_key"] as? String)?.trim().orEmpty()
            require(name.isNotEmpty() && name.toByteArray(Charsets.UTF_8).size <= WorkspaceConstants.MAX_NAME_BYTES)
            require(projectKey.isNotEmpty() && projectKey.toByteArray(Charsets.UTF_8).size <= WorkspaceConstants.MAX_PROJECT_BYTES)
            val hops = (args["max_auto_hops"] as? Number)?.toInt() ?: WorkspaceConstants.DEFAULT_AUTO_HOPS
            require(hops in 1..WorkspaceConstants.MAX_AUTO_HOPS)
            request("groups/create", args)
        }
        "group_update" -> {
            requireId(args, "group_id")
            val hops = (args["max_auto_hops"] as? Number)?.toInt()
            if (hops != null) require(hops in 1..WorkspaceConstants.MAX_AUTO_HOPS)
            request("groups/update", args)
        }
        "group_delete" -> {
            val groupId = requireId(args, "group_id")
            request("groups/delete", linkedMapOf("group_id" to groupId))
        }
        "topic_create_ext" -> {
            val groupId = requireId(args, "group_id")
            val title = (args["title"] as? String)?.trim().orEmpty()
            require(title.isNotEmpty() && title.toByteArray(Charsets.UTF_8).size <= WorkspaceConstants.MAX_TITLE_BYTES)
            val kind = (args["kind"] as? String).orEmpty()
            if (kind.isNotEmpty()) require(kind in WorkspaceConstants.TOPIC_KINDS)
            val payload = linkedMapOf<String, Any?>("group_id" to groupId, "title" to title)
            if (kind.isNotEmpty()) payload["kind"] = kind
            val doneMeans = (args["done_means"] as? String).orEmpty()
            if (doneMeans.isNotEmpty()) {
                require(doneMeans.toByteArray(Charsets.UTF_8).size <= WorkspaceConstants.MAX_DONE_MEANS_BYTES)
                payload["done_means"] = doneMeans
            }
            request("topics", payload)
        }
        "topic_detail" -> {
            val groupId = requireId(args, "group_id")
            val topicId = requireId(args, "topic_id")
            request("topics/detail?group_id=${encodeQuery(groupId)}&topic_id=${encodeQuery(topicId)}", null)
        }
        "topic_update" -> {
            requireId(args, "group_id")
            requireId(args, "topic_id")
            val kind = args["kind"] as? String
            if (kind != null) require(kind in WorkspaceConstants.TOPIC_KINDS)
            request("topics/update", args)
        }
        "topic_clear" -> {
            val groupId = requireId(args, "group_id")
            val topicId = requireId(args, "topic_id")
            val payload = linkedMapOf<String, Any?>("group_id" to groupId, "topic_id" to topicId)
            val backup = args["backup"] as? Boolean ?: false
            if (backup) {
                payload["backup"] = true
                val title = (args["title"] as? String)?.trim().orEmpty()
                if (title.isNotEmpty()) {
                    require(title.toByteArray(Charsets.UTF_8).size <= WorkspaceConstants.MAX_ARCHIVE_TITLE_BYTES)
                    payload["title"] = title
                }
            }
            request("topics/clear", payload)
        }
        "topic_delete" -> {
            val groupId = requireId(args, "group_id")
            val topicId = requireId(args, "topic_id")
            request("topics/delete", linkedMapOf("group_id" to groupId, "topic_id" to topicId))
        }
        "topic_verify" -> {
            val groupId = requireId(args, "group_id")
            val topicId = requireId(args, "topic_id")
            val payload = linkedMapOf<String, Any?>("group_id" to groupId, "topic_id" to topicId)
            val timeoutSec = (args["timeout_sec"] as? Number)?.toInt()
            if (timeoutSec != null) {
                require(timeoutSec in 1..15)
                payload["timeout_sec"] = timeoutSec
            }
            request("topics/verify", payload)
        }
        "workspace_search" -> {
            val groupId = requireId(args, "group_id")
            val query = (args["q"] as? String)?.trim().orEmpty()
            require(query.isNotEmpty() && query.toByteArray(Charsets.UTF_8).size <= WorkspaceConstants.MAX_QUERY_BYTES)
            val topicId = (args["topic_id"] as? String)?.trim().orEmpty()
            val topicPart = if (topicId.isNotEmpty()) {
                requireId(args, "topic_id")
                "&topic_id=${encodeQuery(topicId)}"
            } else ""
            request("workspace/search?group_id=${encodeQuery(groupId)}$topicPart&q=${encodeQuery(query)}", null)
        }
        "message_context" -> {
            val groupId = requireId(args, "group_id")
            val topicId = requireId(args, "topic_id")
            val messageId = (args["message_id"] as? Number)?.toLong() ?: 0L
            require(messageId > 0L)
            request("messages/context?group_id=${encodeQuery(groupId)}&topic_id=${encodeQuery(topicId)}&message_id=$messageId", null)
        }
        "workspace_artifacts" -> {
            val groupId = requireId(args, "group_id")
            val topicId = requireId(args, "topic_id")
            request("workspace/artifacts?group_id=${encodeQuery(groupId)}&topic_id=${encodeQuery(topicId)}", null)
        }
        "artifact_read" -> {
            val groupId = requireId(args, "group_id")
            val topicId = requireId(args, "topic_id")
            val id = (args["id"] as? Number)?.toLong() ?: 0L
            require(id > 0L)
            val version = (args["version"] as? Number)?.toInt() ?: 0
            val offset = (args["offset"] as? Number)?.toInt() ?: 0
            val suffix = buildString {
                if (version > 0) append("&version=$version")
                if (offset > 0) append("&offset=$offset")
            }
            request("workspace/artifact/read?group_id=${encodeQuery(groupId)}&topic_id=${encodeQuery(topicId)}&id=$id$suffix", null)
        }
        "artifact_upload" -> {
            val groupId = requireId(args, "group_id")
            val topicId = requireId(args, "topic_id")
            val name = (args["name"] as? String)?.trim().orEmpty()
            require(WorkspaceConstants.isValidArtifactName(name))
            val data = args["data"] as? ByteArray ?: throw IllegalArgumentException("data")
            require(data.isNotEmpty() && data.size <= WorkspaceConstants.MAX_UPLOAD_BYTES)
            request(
                "workspace/artifact/upload",
                linkedMapOf("group_id" to groupId, "topic_id" to topicId, "name" to name, "data" to data),
            )
        }
        "workspace_snapshots" -> {
            val groupId = requireId(args, "group_id")
            val topicId = requireId(args, "topic_id")
            request("workspace/snapshots?group_id=${encodeQuery(groupId)}&topic_id=${encodeQuery(topicId)}", null)
        }
        "snapshot_diff" -> {
            val groupId = requireId(args, "group_id")
            val topicId = requireId(args, "topic_id")
            val messageId = (args["message_id"] as? Number)?.toLong() ?: 0L
            require(messageId > 0L)
            val toCurrent = if (args["to_current"] == true) "&to_current=1" else ""
            request("workspace/snapshot/diff?group_id=${encodeQuery(groupId)}&topic_id=${encodeQuery(topicId)}&message_id=$messageId$toCurrent", null)
        }
        else -> null
    }
}

object WorkspaceManageApiParsing {
    fun parseGroupDetail(value: JValue): GroupDetailDto {
        val o = WireMobileGroupDetail.decode(value)
        val id = o.id?.takeIf { it.isNotEmpty() } ?: throw ApiException("group id")
        val members = o.members?.let { raw ->
            raw.map { m ->
                MemberDto(
                    profileId = m.profile_id ?: "",
                    avatar = m.avatar ?: "",
                    id = m.id ?: "",
                    handle = m.handle ?: "",
                    name = m.name ?: "",
                    remote = m.remote ?: "",
                    agentKind = m.agent_kind ?: "",
                    model = ChatFormat.modelDisplay(m.model ?: ""),
                    enabled = (m.enabled ?: true),
                )
            }
        } ?: emptyList()
        val projects = o.projects.orEmpty()
        return GroupDetailDto(
            id = id,
            kind = o.kind ?: "group",
            name = o.name ?: "",
            avatar = o.avatar ?: "",
            projectKey = o.project_key ?: "",
            pinned = (o.pinned ?: false),
            hiddenInAll = (o.hidden_in_all ?: false),
            leadMemberId = o.lead_member_id ?: "",
            maxAutoHops = (o.max_auto_hops ?: WorkspaceConstants.DEFAULT_AUTO_HOPS.toLong()).toInt(),
            isolationMode = WorkspaceConstants.normalizeIsolationMode(o.isolation_mode ?: "auto"),
            collabMode = WorkspaceConstants.normalizeCollabMode(o.collab_mode ?: "normal"),
            instructions = o.instructions ?: "",
            members = members,
            projects = projects,
        )
    }

    fun parseTopicVerify(value: JValue): TopicVerifyDto {
        val o = WireMobileTopicVerifyResult.decode(value)
        return TopicVerifyDto(
            state = o.state.orEmpty(), exitCode = (o.exit_code ?: 0L).toInt(),
            output = o.output.orEmpty(), command = o.command.orEmpty(),
            at = o.at ?: 0L, durationMs = o.duration_ms ?: 0L,
            truncated = o.truncated ?: false, timedOut = o.timed_out ?: false,
            cwd = o.cwd.orEmpty(),
        )
    }

    private fun verifyDto(o: WireMobileTopicVerifyInfo): TopicVerifyDto {
        return TopicVerifyDto(
            state = o.state ?: "",
            exitCode = (o.exit_code ?: 0L).toInt(),
            output = o.output ?: "",
            remote = o.remote ?: "",
            command = o.command ?: "",
            at = (o.at ?: 0L),
        )
    }

    fun parseTopicDetail(value: JValue): TopicDetailDto {
        val o = WireMobileTopicDetail.decode(value)
        val id = o.id?.takeIf { it.isNotEmpty() } ?: throw ApiException("topic id")
        val verify = o.verify?.let(::verifyDto) ?: TopicVerifyDto()
        return TopicDetailDto(
            id = id,
            groupId = o.group_id ?: "",
            title = o.title ?: "",
            kind = WorkspaceConstants.normalizeTopicKind(o.kind ?: "general"),
            status = o.status ?: "open",
            isMain = (o.is_main ?: false),
            doneMeans = o.done_means ?: "",
            readOnly = (o.read_only ?: false),
            verifyCommand = o.verify_command ?: "",
            verifyRemote = o.verify_remote ?: "",
            verifyWorkDir = o.verify_workdir ?: "",
            canVerify = (o.can_verify ?: false),
            verifyDisabledReason = o.verify_disabled_reason ?: "",
            verify = verify,
            createdAt = (o.created_at ?: 0L),
            updatedAt = (o.updated_at ?: 0L),
        )
    }

    fun parseTopicClearResult(value: JValue): TopicClearResultDto {
        val o = WireMobileTopicClearResult.decode(value)
        return TopicClearResultDto(
            ok = (o.ok ?: false),
            archiveId = o.archive_id ?: "",
            archiveTitle = o.archive_title ?: "",
        )
    }

    fun parseSearchResult(value: JValue): MessageSearchResultDto {
        val o = WireMobileWorkspaceSearchResponse.decode(value)
        val hits = o.hits?.let { raw ->
            raw.mapNotNull { row ->
                val topicId = row.topic_id.orEmpty()
                val msgId = (row.message_id ?: 0L)
                if (topicId.isEmpty() || msgId <= 0L) return@mapNotNull null
                SearchHitDto(
                    topicId = topicId,
                    topicTitle = row.topic_title ?: "",
                    messageId = msgId,
                    sender = row.sender ?: "",
                    snippet = row.snippet ?: "",
                )
            }
        } ?: emptyList()
        return MessageSearchResultDto(
            query = o.query ?: "",
            topicId = o.topic_id ?: "",
            disabled = (o.disabled ?: false),
            hits = hits,
        )
    }

    fun parseMessageContext(value: JValue): MessageContextDto {
        val o = WireMobileMessageContextResponse.decode(value)
        return MessageContextDto(
            targetId = (o.target_id ?: 0L),
            targetFound = (o.target_found ?: false),
            messages = o.messages.orEmpty().map(ApiParsing::messageDto),
            hasMore = o.has_more ?: false,
            hasNewer = (o.has_newer ?: false),
        )
    }

    fun parseWorkspaceArtifacts(value: JValue): WorkspaceArtifactsDto {
        val o = WireMobileWorkspaceArtifactsResponse.decode(value)
        val statsObj = o.stats
        val stats = if (statsObj != null) {
            WorkspaceStatsDto(
                goal = statsObj.goal ?: "",
                mode = statsObj.mode ?: "",
                running = (statsObj.running ?: 0L).toInt(),
                tools = (statsObj.tools ?: 0L).toInt(),
                tokens = (statsObj.tokens ?: 0L),
                millis = (statsObj.millis ?: 0L),
                pendingNotes = (statsObj.pending_notes ?: 0L).toInt(),
            )
        } else WorkspaceStatsDto()
        val artifacts = o.artifacts?.let { raw ->
            raw.mapNotNull { row ->
                val id = (row.id ?: 0L)
                if (id <= 0L) return@mapNotNull null
                ArtifactItemDto(
                    id = id,
                    messageId = (row.message_id ?: 0L),
                    version = (row.version ?: 1L).toInt(),
                    size = (row.size ?: 0L).toInt(),
                    author = row.author ?: "",
                    name = row.name ?: "",
                    kind = row.kind ?: "file",
                    digest = row.digest ?: "",
                    mime = row.mime ?: "",
                    description = row.description ?: "",
                )
            }
        } ?: emptyList()
        return WorkspaceArtifactsDto(
            stats = stats,
            sharedFilesEnabled = (o.shared_files_enabled ?: true),
            topicResolved = (o.topic_resolved ?: false),
            maxUploadBytes = (o.max_upload_bytes ?: WorkspaceConstants.MAX_UPLOAD_BYTES.toLong()).toInt(),
            artifacts = artifacts,
        )
    }

    fun parseSnapshots(value: JValue): List<SnapshotItemDto> {
        val o = WireMobileSnapshotListResponse.decode(value)
        return o.snapshots?.let { raw ->
            raw.mapNotNull { row ->
                val msgId = (row.message_id ?: 0L)
                if (msgId <= 0L) return@mapNotNull null
                SnapshotItemDto(
                    messageId = msgId,
                    memberId = row.member_id ?: "",
                    memberName = row.member_name ?: "",
                    memberHandle = row.member_handle ?: "",
                    remote = row.remote ?: "",
                    workDir = row.work_dir ?: "",
                    hasAfter = (row.has_after ?: false),
                    beforeShort = row.before_short ?: "",
                    afterShort = row.after_short ?: "",
                    createdAt = (row.created_at ?: 0L),
                )
            }
        } ?: emptyList()
    }

    fun parseSnapshotDiff(value: JValue): SnapshotDiffDto {
        val o = WireMobileSnapshotDiffResponse.decode(value)
        val msgId = (o.message_id ?: 0L)
        if (msgId <= 0L) throw ApiException("message_id")
        return SnapshotDiffDto(
            messageId = msgId,
            toCurrent = (o.to_current ?: false),
            patch = o.patch ?: "",
            truncated = (o.truncated ?: false),
            totalBytes = (o.total_bytes ?: 0L).toInt(),
            filesChanged = (o.files_changed ?: 0L).toInt(),
            additions = (o.additions ?: 0L).toInt(),
            deletions = (o.deletions ?: 0L).toInt(),
        )
    }
}

class WorkspaceManageRepository(private val callRaw: suspend (String, Map<String, Any?>) -> JValue) {
    suspend fun getGroupDetail(groupId: String): GroupDetailDto =
        WorkspaceManageApiParsing.parseGroupDetail(callRaw("group_detail", mapOf("group_id" to groupId)))

    suspend fun createGroup(draft: GroupFormDraft): GroupDetailDto =
        WorkspaceManageApiParsing.parseGroupDetail(
            callRaw(
                "group_create",
                linkedMapOf(
                    "name" to draft.name.trim(),
                    "project_key" to draft.projectKey.trim(),
                    "avatar" to draft.avatar,
                    "pinned" to draft.pinned,
                    "max_auto_hops" to draft.maxAutoHops.coerceIn(1, WorkspaceConstants.MAX_AUTO_HOPS),
                    "isolation_mode" to WorkspaceConstants.normalizeIsolationMode(draft.isolationMode),
                    "collab_mode" to WorkspaceConstants.normalizeCollabMode(draft.collabMode),
                    "instructions" to draft.instructions.trim(),
                ),
            ),
        )

    suspend fun updateGroup(draft: GroupFormDraft): GroupDetailDto =
        WorkspaceManageApiParsing.parseGroupDetail(
            callRaw(
                "group_update",
                linkedMapOf(
                    "group_id" to draft.groupId,
                    "name" to draft.name.trim(),
                    "project_key" to draft.projectKey.trim(),
                    "avatar" to draft.avatar,
                    "pinned" to draft.pinned,
                    "lead_member_id" to draft.leadMemberId.trim(),
                    "max_auto_hops" to draft.maxAutoHops.coerceIn(1, WorkspaceConstants.MAX_AUTO_HOPS),
                    "isolation_mode" to WorkspaceConstants.normalizeIsolationMode(draft.isolationMode),
                    "collab_mode" to WorkspaceConstants.normalizeCollabMode(draft.collabMode),
                    "instructions" to draft.instructions.trim(),
                ),
            ),
        )

    suspend fun setGroupPinned(groupId: String, pinned: Boolean): GroupDetailDto =
        WorkspaceManageApiParsing.parseGroupDetail(
            callRaw("group_update", linkedMapOf("group_id" to groupId, "pinned" to pinned)),
        )

    suspend fun deleteGroup(groupId: String) {
        ApiParsing.parseOk(callRaw("group_delete", mapOf("group_id" to groupId)))
    }

    suspend fun createTopicExtended(groupId: String, title: String, kind: String, doneMeans: String): TopicDto =
        ApiParsing.parseTopic(
            callRaw(
                "topic_create_ext",
                linkedMapOf(
                    "group_id" to groupId,
                    "title" to title.trim(),
                    "kind" to WorkspaceConstants.normalizeTopicKind(kind),
                    "done_means" to doneMeans.trim(),
                ),
            ),
        )

    suspend fun getTopicDetail(groupId: String, topicId: String): TopicDetailDto =
        WorkspaceManageApiParsing.parseTopicDetail(
            callRaw("topic_detail", mapOf("group_id" to groupId, "topic_id" to topicId)),
        )

    suspend fun updateTopic(draft: TopicFormDraft): TopicDetailDto =
        WorkspaceManageApiParsing.parseTopicDetail(
            callRaw(
                "topic_update",
                linkedMapOf(
                    "group_id" to draft.groupId,
                    "topic_id" to draft.topicId,
                    "title" to draft.title.trim(),
                    "kind" to WorkspaceConstants.normalizeTopicKind(draft.kind),
                    "done_means" to draft.doneMeans.trim(),
                    "read_only" to draft.readOnly,
                ),
            ),
        )

    suspend fun clearTopic(groupId: String, topicId: String, backup: Boolean = false, title: String = ""): TopicClearResultDto {
        val args = linkedMapOf<String, Any?>("group_id" to groupId, "topic_id" to topicId)
        if (backup) {
            args["backup"] = true
            if (title.isNotBlank()) args["title"] = title.trim()
        }
        return WorkspaceManageApiParsing.parseTopicClearResult(callRaw("topic_clear", args))
    }

    suspend fun deleteTopic(groupId: String, topicId: String) {
        ApiParsing.parseOk(callRaw("topic_delete", mapOf("group_id" to groupId, "topic_id" to topicId)))
    }

    suspend fun verifyTopic(groupId: String, topicId: String, timeoutSec: Int = 15): TopicVerifyDto =
        WorkspaceManageApiParsing.parseTopicVerify(
            callRaw("topic_verify", mapOf("group_id" to groupId, "topic_id" to topicId, "timeout_sec" to timeoutSec)),
        )

    suspend fun search(groupId: String, topicId: String, query: String): MessageSearchResultDto {
        val args = linkedMapOf<String, Any?>("group_id" to groupId, "q" to query.trim())
        if (topicId.isNotEmpty()) args["topic_id"] = topicId
        return WorkspaceManageApiParsing.parseSearchResult(callRaw("workspace_search", args))
    }

    suspend fun messageContext(groupId: String, topicId: String, messageId: Long): MessageContextDto =
        WorkspaceManageApiParsing.parseMessageContext(
            callRaw("message_context", mapOf("group_id" to groupId, "topic_id" to topicId, "message_id" to messageId)),
        )

    suspend fun artifacts(groupId: String, topicId: String): WorkspaceArtifactsDto =
        WorkspaceManageApiParsing.parseWorkspaceArtifacts(
            callRaw("workspace_artifacts", mapOf("group_id" to groupId, "topic_id" to topicId)),
        )

    suspend fun readArtifact(groupId: String, topicId: String, id: Long, version: Int = 0, offset: Int = 0): FilePreviewDto {
        val args = linkedMapOf<String, Any?>("group_id" to groupId, "topic_id" to topicId, "id" to id)
        if (version > 0) args["version"] = version
        if (offset > 0) args["offset"] = offset
        return ApiParsing.parseFilePreview(callRaw("artifact_read", args))
    }

    suspend fun uploadArtifact(groupId: String, topicId: String, name: String, data: ByteArray) {
        require(data.isNotEmpty() && data.size <= WorkspaceConstants.MAX_UPLOAD_BYTES)
        ApiParsing.parseOk(
            callRaw(
                "artifact_upload",
                linkedMapOf(
                    "group_id" to groupId,
                    "topic_id" to topicId,
                    "name" to name.trim(),
                    "data" to data,
                ),
            ),
        )
    }

    suspend fun snapshots(groupId: String, topicId: String): List<SnapshotItemDto> =
        WorkspaceManageApiParsing.parseSnapshots(
            callRaw("workspace_snapshots", mapOf("group_id" to groupId, "topic_id" to topicId)),
        )

    suspend fun snapshotDiff(groupId: String, topicId: String, messageId: Long, toCurrent: Boolean): SnapshotDiffDto =
        WorkspaceManageApiParsing.parseSnapshotDiff(
            callRaw(
                "snapshot_diff",
                mapOf(
                    "group_id" to groupId,
                    "topic_id" to topicId,
                    "message_id" to messageId,
                    "to_current" to toCurrent,
                ),
            ),
        )
}
