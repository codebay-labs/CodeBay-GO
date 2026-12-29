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
            val data = args["data"] as? String ?: throw IllegalArgumentException("data")
            require(data.isNotEmpty())
            val decoded = try {
                java.util.Base64.getDecoder().decode(data)
            } catch (_: Exception) {
                throw IllegalArgumentException("data")
            }
            require(decoded.isNotEmpty() && decoded.size <= WorkspaceConstants.MAX_UPLOAD_BYTES)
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
    private fun obj(value: JValue): JValue.Obj =
        value as? JValue.Obj ?: throw ApiException("expected object")

    private fun arr(value: JValue): JValue.Arr =
        value as? JValue.Arr ?: throw ApiException("expected array")

    fun parseGroupDetail(value: JValue): GroupDetailDto {
        val o = obj(value)
        val id = o.optString("id")?.takeIf { it.isNotEmpty() } ?: throw ApiException("group id")
        val members = o.get("members")?.let { raw ->
            arr(raw).items.map { entry ->
                val m = obj(entry)
                MemberDto(
                    profileId = m.optString("profile_id") ?: "",
                    avatar = m.optString("avatar") ?: "",
                    id = m.optString("id") ?: "",
                    handle = m.optString("handle") ?: "",
                    name = m.optString("name") ?: "",
                    remote = m.optString("remote") ?: "",
                    agentKind = m.optString("agent_kind") ?: "",
                    model = ChatFormat.modelDisplay(m.optString("model") ?: ""),
                    enabled = m.optBool("enabled", true),
                )
            }
        } ?: emptyList()
        val projects = o.get("projects")?.let { raw ->
            runCatching { arr(raw).strings() }.getOrDefault(emptyList())
        } ?: emptyList()
        return GroupDetailDto(
            id = id,
            kind = o.optString("kind") ?: "group",
            name = o.optString("name") ?: "",
            avatar = o.optString("avatar") ?: "",
            projectKey = o.optString("project_key") ?: "",
            pinned = o.optBool("pinned", false),
            hiddenInAll = o.optBool("hidden_in_all", false),
            leadMemberId = o.optString("lead_member_id") ?: "",
            maxAutoHops = o.optLong("max_auto_hops", WorkspaceConstants.DEFAULT_AUTO_HOPS.toLong()).toInt(),
            isolationMode = WorkspaceConstants.normalizeIsolationMode(o.optString("isolation_mode") ?: "auto"),
            collabMode = WorkspaceConstants.normalizeCollabMode(o.optString("collab_mode") ?: "normal"),
            instructions = o.optString("instructions") ?: "",
            members = members,
            projects = projects,
        )
    }

    fun parseTopicVerify(value: JValue): TopicVerifyDto {
        val o = obj(value)
        return TopicVerifyDto(
            state = o.optString("state") ?: "",
            exitCode = o.optLong("exit_code", 0L).toInt(),
            output = o.optString("output") ?: "",
            remote = o.optString("remote") ?: "",
            command = o.optString("command") ?: "",
            at = o.optLong("at", 0L),
            durationMs = o.optLong("duration_ms", 0L),
            truncated = o.optBool("truncated", false),
            timedOut = o.optBool("timed_out", false),
            cwd = o.optString("cwd") ?: "",
        )
    }

    fun parseTopicDetail(value: JValue): TopicDetailDto {
        val o = obj(value)
        val id = o.optString("id")?.takeIf { it.isNotEmpty() } ?: throw ApiException("topic id")
        val verify = (o.get("verify") as? JValue.Obj)?.let(::parseTopicVerify) ?: TopicVerifyDto()
        return TopicDetailDto(
            id = id,
            groupId = o.optString("group_id") ?: "",
            title = o.optString("title") ?: "",
            kind = WorkspaceConstants.normalizeTopicKind(o.optString("kind") ?: "general"),
            status = o.optString("status") ?: "open",
            isMain = o.optBool("is_main", false),
            doneMeans = o.optString("done_means") ?: "",
            readOnly = o.optBool("read_only", false),
            verifyCommand = o.optString("verify_command") ?: "",
            verifyRemote = o.optString("verify_remote") ?: "",
            verifyWorkDir = o.optString("verify_workdir") ?: "",
            canVerify = o.optBool("can_verify", false),
            verifyDisabledReason = o.optString("verify_disabled_reason") ?: "",
            verify = verify,
            createdAt = o.optLong("created_at", 0L),
            updatedAt = o.optLong("updated_at", 0L),
        )
    }

    fun parseTopicClearResult(value: JValue): TopicClearResultDto {
        val o = obj(value)
        return TopicClearResultDto(
            ok = o.optBool("ok", false),
            archiveId = o.optString("archive_id") ?: "",
            archiveTitle = o.optString("archive_title") ?: "",
        )
    }

    fun parseSearchResult(value: JValue): MessageSearchResultDto {
        val o = obj(value)
        val hits = o.get("hits")?.let { raw ->
            arr(raw).items.mapNotNull { entry ->
                val row = entry as? JValue.Obj ?: return@mapNotNull null
                val topicId = row.optString("topic_id").orEmpty()
                val msgId = row.optLong("message_id", 0L)
                if (topicId.isEmpty() || msgId <= 0L) return@mapNotNull null
                SearchHitDto(
                    topicId = topicId,
                    topicTitle = row.optString("topic_title") ?: "",
                    messageId = msgId,
                    sender = row.optString("sender") ?: "",
                    snippet = row.optString("snippet") ?: "",
                )
            }
        } ?: emptyList()
        return MessageSearchResultDto(
            query = o.optString("query") ?: "",
            topicId = o.optString("topic_id") ?: "",
            disabled = o.optBool("disabled", false),
            hits = hits,
        )
    }

    fun parseMessageContext(value: JValue): MessageContextDto {
        val o = obj(value)
        val page = ApiParsing.parseMessagePage(o)
        return MessageContextDto(
            targetId = o.optLong("target_id", 0L),
            targetFound = o.optBool("target_found", false),
            messages = page.messages,
            hasMore = page.hasMore,
            hasNewer = o.optBool("has_newer", false),
        )
    }

    fun parseWorkspaceArtifacts(value: JValue): WorkspaceArtifactsDto {
        val o = obj(value)
        val statsObj = o.get("stats") as? JValue.Obj
        val stats = if (statsObj != null) {
            WorkspaceStatsDto(
                goal = statsObj.optString("goal") ?: "",
                mode = statsObj.optString("mode") ?: "",
                running = statsObj.optLong("running", 0L).toInt(),
                tools = statsObj.optLong("tools", 0L).toInt(),
                tokens = statsObj.optLong("tokens", 0L),
                millis = statsObj.optLong("millis", 0L),
                pendingNotes = statsObj.optLong("pending_notes", 0L).toInt(),
            )
        } else WorkspaceStatsDto()
        val artifacts = o.get("artifacts")?.let { raw ->
            arr(raw).items.mapNotNull { entry ->
                val row = entry as? JValue.Obj ?: return@mapNotNull null
                val id = row.optLong("id", 0L)
                if (id <= 0L) return@mapNotNull null
                ArtifactItemDto(
                    id = id,
                    messageId = row.optLong("message_id", 0L),
                    version = row.optLong("version", 1L).toInt(),
                    size = row.optLong("size", 0L).toInt(),
                    author = row.optString("author") ?: "",
                    name = row.optString("name") ?: "",
                    kind = row.optString("kind") ?: "file",
                    digest = row.optString("digest") ?: "",
                    mime = row.optString("mime") ?: "",
                    description = row.optString("description") ?: "",
                )
            }
        } ?: emptyList()
        return WorkspaceArtifactsDto(
            stats = stats,
            sharedFilesEnabled = o.optBool("shared_files_enabled", true),
            topicResolved = o.optBool("topic_resolved", false),
            maxUploadBytes = o.optLong("max_upload_bytes", WorkspaceConstants.MAX_UPLOAD_BYTES.toLong()).toInt(),
            artifacts = artifacts,
        )
    }

    fun parseSnapshots(value: JValue): List<SnapshotItemDto> {
        val o = obj(value)
        return o.get("snapshots")?.let { raw ->
            arr(raw).items.mapNotNull { entry ->
                val row = entry as? JValue.Obj ?: return@mapNotNull null
                val msgId = row.optLong("message_id", 0L)
                if (msgId <= 0L) return@mapNotNull null
                SnapshotItemDto(
                    messageId = msgId,
                    memberId = row.optString("member_id") ?: "",
                    memberName = row.optString("member_name") ?: "",
                    memberHandle = row.optString("member_handle") ?: "",
                    remote = row.optString("remote") ?: "",
                    workDir = row.optString("work_dir") ?: "",
                    hasAfter = row.optBool("has_after", false),
                    beforeShort = row.optString("before_short") ?: "",
                    afterShort = row.optString("after_short") ?: "",
                    createdAt = row.optLong("created_at", 0L),
                )
            }
        } ?: emptyList()
    }

    fun parseSnapshotDiff(value: JValue): SnapshotDiffDto {
        val o = obj(value)
        val msgId = o.optLong("message_id", 0L)
        if (msgId <= 0L) throw ApiException("message_id")
        return SnapshotDiffDto(
            messageId = msgId,
            toCurrent = o.optBool("to_current", false),
            patch = o.optString("patch") ?: "",
            truncated = o.optBool("truncated", false),
            totalBytes = o.optLong("total_bytes", 0L).toInt(),
            filesChanged = o.optLong("files_changed", 0L).toInt(),
            additions = o.optLong("additions", 0L).toInt(),
            deletions = o.optLong("deletions", 0L).toInt(),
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
                    "data" to WorkspaceConstants.encodeBase64(data),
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
