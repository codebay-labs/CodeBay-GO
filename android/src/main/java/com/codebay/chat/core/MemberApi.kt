package com.codebay.chat.core

/** Maps member and bot-profile bridge actions to chatbridge HTTP paths. */
object MemberBridgeActions {
    val WRITE_ACTIONS: Set<String> = setOf(
        "member_add",
        "member_update",
        "member_delete",
        "member_enabled",
        "member_reset",
        "member_copy",
        "profile_save",
        "profile_delete",
        "profile_duplicate",
        "profile_promote",
        "profile_sync",
        "profile_unlink",
        "dm_profile",
    )

    private fun requireId(args: Map<String, Any?>, key: String): String {
        val value = args[key] as? String ?: throw IllegalArgumentException("id")
        val bytes = value.toByteArray(Charsets.UTF_8)
        require(bytes.size in 1..200 && value.none { it.isISOControl() })
        return value
    }

    internal fun dispatch(
        action: String,
        args: Map<String, Any?>,
        request: (String, Map<String, Any?>?) -> JValue,
        encodeQuery: (String) -> String,
    ): JValue = when (action) {
        "members" -> {
            val groupId = (args["group_id"] as? String)?.trim().orEmpty()
            val path = if (groupId.isNotEmpty()) {
                require(groupId.toByteArray(Charsets.UTF_8).size in 1..200 && groupId.none { it.isISOControl() })
                "members?group_id=${encodeQuery(groupId)}"
            } else "members"
            request(path, null)
        }
        "member_add" -> {
            requireId(args, "group_id")
            request("members/add", args)
        }
        "member_update" -> {
            requireId(args, "group_id")
            requireId(args, "member_id")
            request("members/update", args)
        }
        "member_delete" -> {
            val groupId = requireId(args, "group_id")
            val memberId = requireId(args, "member_id")
            request("members/delete", linkedMapOf("group_id" to groupId, "member_id" to memberId))
        }
        "member_enabled" -> {
            val groupId = requireId(args, "group_id")
            val memberId = requireId(args, "member_id")
            val enabled = args["enabled"] as? Boolean ?: throw IllegalArgumentException("enabled")
            request(
                "members/enabled",
                linkedMapOf("group_id" to groupId, "member_id" to memberId, "enabled" to enabled),
            )
        }
        "member_reset" -> {
            val profileId = (args["profile_id"] as? String).orEmpty()
            if (profileId.isNotEmpty()) {
                requireId(args, "profile_id")
                request("members/reset", linkedMapOf("profile_id" to profileId))
            } else {
                val groupId = requireId(args, "group_id")
                val memberId = requireId(args, "member_id")
                val payload = linkedMapOf<String, Any?>("group_id" to groupId, "member_id" to memberId)
                val topicId = (args["topic_id"] as? String).orEmpty()
                if (topicId.isNotEmpty()) {
                    requireId(args, "topic_id")
                    payload["topic_id"] = topicId
                }
                request("members/reset", payload)
            }
        }
        "member_copy" -> {
            val srcGroup = requireId(args, "source_group_id")
            val srcMember = requireId(args, "source_member_id")
            val targetGroup = requireId(args, "target_group_id")
            request(
                "members/copy",
                linkedMapOf(
                    "source_group_id" to srcGroup,
                    "source_member_id" to srcMember,
                    "target_group_id" to targetGroup,
                ),
            )
        }
        "profiles" -> request("profiles", null)
        "profile_save" -> request("profiles/save", args)
        "profile_delete" -> {
            val id = requireId(args, "id")
            request("profiles/delete", linkedMapOf("id" to id))
        }
        "profile_duplicate" -> {
            val id = requireId(args, "id")
            val payload = linkedMapOf<String, Any?>("id" to id)
            val suffix = args["suffix"] as? String
            if (!suffix.isNullOrEmpty()) payload["suffix"] = suffix
            request("profiles/duplicate", payload)
        }
        "profile_promote" -> {
            val memberId = requireId(args, "member_id")
            val payload = linkedMapOf<String, Any?>("member_id" to memberId)
            val groupId = (args["group_id"] as? String).orEmpty()
            if (groupId.isNotEmpty()) {
                requireId(args, "group_id")
                payload["group_id"] = groupId
            }
            val name = (args["name"] as? String).orEmpty()
            if (name.isNotEmpty()) payload["name"] = name
            request("profiles/promote", payload)
        }
        "profile_sync" -> {
            requireId(args, "id")
            request("profiles/sync", args)
        }
        "profile_unlink" -> {
            val id = requireId(args, "id")
            request("profiles/unlink", linkedMapOf("id" to id))
        }
        "dm_profile" -> {
            val profileId = requireId(args, "profile_id")
            request("dm", linkedMapOf("profile_id" to profileId))
        }
        "member_options" -> {
            val params = ArrayList<String>(5)
            for (key in listOf("remote", "agent_kind", "work_dir", "model")) {
                val value = (args[key] as? String).orEmpty()
                if (value.isNotEmpty()) params.add("$key=${encodeQuery(value)}")
            }
            if (args["refresh"] == true) params.add("refresh=1")
            val path = if (params.isEmpty()) "member-options" else "member-options?${params.joinToString("&")}"
            request(path, null)
        }
        else -> throw IllegalArgumentException("operation")
    }
}

class MemberRepository(private val callRaw: suspend (String, Map<String, Any?>) -> JValue) {
    suspend fun listMembers(groupId: String = ""): List<MemberDetailDto> {
        val args = if (groupId.isNotEmpty()) mapOf("group_id" to groupId) else emptyMap()
        return MemberApiParsing.parseMembers(callRaw("members", args))
    }

    suspend fun addMember(draft: MemberDraft): MemberDetailDto {
        val payload = linkedMapOf<String, Any?>(
            "group_id" to draft.groupId,
            "name" to draft.name.trim(),
            "avatar" to draft.avatar,
            "agent_kind" to draft.agentKind.trim(),
            "model" to draft.model.trim(),
            "thought_level" to draft.thoughtLevel.trim(),
            "permission_mode" to draft.permissionMode,
            "kind" to MemberConstants.normalizeMemberKind(draft.kind),
            "role_kind" to draft.roleKind.trim(),
            "remote" to draft.remote.trim(),
            "work_dir" to draft.workDir.trim(),
            "role" to draft.role.trim(),
            "persona" to draft.persona,
            "skill_mode" to MemberConstants.normalizeSkillMode(draft.skillMode, draft.skills),
            "skills" to MemberConstants.cleanSkills(draft.skills),
            "auto_approve" to draft.autoApprove,
            "compact_percent" to MemberConstants.normalizeCompactPercent(draft.compactPercent),
            "billion_context" to draft.billionContext,
            "enabled" to draft.enabled,
        )
        if (draft.profileId.isNotEmpty()) payload["profile_id"] = draft.profileId
        return MemberApiParsing.parseMemberDetail(callRaw("member_add", payload))
    }

    suspend fun updateMember(draft: MemberDraft): MemberWriteResultDto {
        val payload = linkedMapOf<String, Any?>(
            "group_id" to draft.groupId,
            "member_id" to draft.memberId,
            "profile_id" to draft.profileId,
            "name" to draft.name.trim(),
            "avatar" to draft.avatar,
            "agent_kind" to draft.agentKind.trim(),
            "model" to draft.model.trim(),
            "thought_level" to draft.thoughtLevel.trim(),
            "permission_mode" to draft.permissionMode,
            "kind" to MemberConstants.normalizeMemberKind(draft.kind),
            "role_kind" to draft.roleKind.trim(),
            "remote" to draft.remote.trim(),
            "work_dir" to draft.workDir.trim(),
            "role" to draft.role.trim(),
            "persona" to draft.persona,
            "skill_mode" to MemberConstants.normalizeSkillMode(draft.skillMode, draft.skills),
            "skills" to MemberConstants.cleanSkills(draft.skills),
            "auto_approve" to draft.autoApprove,
            "compact_percent" to MemberConstants.normalizeCompactPercent(draft.compactPercent),
            "billion_context" to draft.billionContext,
            "enabled" to draft.enabled,
        )
        return MemberApiParsing.parseMemberWriteResult(callRaw("member_update", payload))
    }

    suspend fun deleteMember(groupId: String, memberId: String) {
        ApiParsing.parseOk(callRaw("member_delete", mapOf("group_id" to groupId, "member_id" to memberId)))
    }

    suspend fun setMemberEnabled(groupId: String, memberId: String, enabled: Boolean) {
        ApiParsing.parseOk(
            callRaw("member_enabled", mapOf("group_id" to groupId, "member_id" to memberId, "enabled" to enabled)),
        )
    }

    suspend fun resetMember(groupId: String, memberId: String, topicId: String = "") {
        val args = linkedMapOf<String, Any?>("group_id" to groupId, "member_id" to memberId)
        if (topicId.isNotEmpty()) args["topic_id"] = topicId
        ApiParsing.parseOk(callRaw("member_reset", args))
    }

    suspend fun resetProfileDm(profileId: String) {
        ApiParsing.parseOk(callRaw("member_reset", mapOf("profile_id" to profileId)))
    }

    suspend fun copyMember(sourceGroupId: String, sourceMemberId: String, targetGroupId: String): MemberDetailDto =
        MemberApiParsing.parseMemberDetail(
            callRaw(
                "member_copy",
                mapOf(
                    "source_group_id" to sourceGroupId,
                    "source_member_id" to sourceMemberId,
                    "target_group_id" to targetGroupId,
                ),
            ),
        )

    suspend fun listProfiles(): List<ProfileDto> =
        MemberApiParsing.parseProfiles(callRaw("profiles", emptyMap()))

    suspend fun saveProfile(draft: MemberDraft): ProfileDto {
        val payload = linkedMapOf<String, Any?>(
            "name" to draft.name.trim(),
            "avatar" to draft.avatar,
            "agent_kind" to draft.agentKind.trim(),
            "model" to draft.model.trim(),
            "thought_level" to draft.thoughtLevel.trim(),
            "permission_mode" to draft.permissionMode,
            "kind" to MemberConstants.normalizeMemberKind(draft.kind),
            "role_kind" to draft.roleKind.trim(),
            "remote" to draft.remote.trim(),
            "work_dir" to draft.workDir.trim(),
            "role" to draft.role.trim(),
            "persona" to draft.persona,
            "skill_mode" to MemberConstants.normalizeSkillMode(draft.skillMode, draft.skills),
            "skills" to MemberConstants.cleanSkills(draft.skills),
            "auto_approve" to draft.autoApprove,
            "compact_percent" to MemberConstants.normalizeCompactPercent(draft.compactPercent),
            "billion_context" to draft.billionContext,
        )
        if (draft.profileId.isNotEmpty()) payload["id"] = draft.profileId
        return MemberApiParsing.parseProfile(callRaw("profile_save", payload))
    }

    suspend fun deleteProfile(id: String) {
        ApiParsing.parseOk(callRaw("profile_delete", mapOf("id" to id)))
    }

    suspend fun duplicateProfile(id: String, suffix: String = ""): ProfileDto {
        val args = linkedMapOf<String, Any?>("id" to id)
        if (suffix.isNotEmpty()) args["suffix"] = suffix
        return MemberApiParsing.parseProfile(callRaw("profile_duplicate", args))
    }

    suspend fun promoteMember(groupId: String, memberId: String, name: String = ""): ProfilePromoteResultDto {
        val args = linkedMapOf<String, Any?>("group_id" to groupId, "member_id" to memberId)
        if (name.isNotBlank()) args["name"] = name.trim()
        return MemberApiParsing.parseProfilePromoteResult(callRaw("profile_promote", args))
    }

    suspend fun syncProfile(draft: MemberDraft): ProfileSyncResultDto {
        val payload = linkedMapOf<String, Any?>(
            "id" to draft.profileId,
            "name" to draft.name.trim(),
            "avatar" to draft.avatar,
            "agent_kind" to draft.agentKind.trim(),
            "model" to draft.model.trim(),
            "thought_level" to draft.thoughtLevel.trim(),
            "permission_mode" to draft.permissionMode,
            "kind" to MemberConstants.normalizeMemberKind(draft.kind),
            "role_kind" to draft.roleKind.trim(),
            "remote" to draft.remote.trim(),
            "work_dir" to draft.workDir.trim(),
            "role" to draft.role.trim(),
            "persona" to draft.persona,
            "skill_mode" to MemberConstants.normalizeSkillMode(draft.skillMode, draft.skills),
            "skills" to MemberConstants.cleanSkills(draft.skills),
            "auto_approve" to draft.autoApprove,
            "compact_percent" to MemberConstants.normalizeCompactPercent(draft.compactPercent),
            "billion_context" to draft.billionContext,
        )
        return MemberApiParsing.parseProfileSyncResult(callRaw("profile_sync", payload))
    }

    suspend fun unlinkProfile(id: String): Int =
        MemberApiParsing.parseCount(callRaw("profile_unlink", mapOf("id" to id)))

    suspend fun openDmByProfile(profileId: String): DmLookup {
        val dm = ApiParsing.parseDmCreate(callRaw("dm_profile", mapOf("profile_id" to profileId)))
        val groups = ApiParsing.parseGroups(callRaw("groups", emptyMap()))
        val group = groups.firstOrNull { it.id == dm.id && it.kind == "dm" }
            ?: throw ApiException("dm missing")
        val topics = ApiParsing.parseTopics(callRaw("topics", mapOf("group_id" to dm.id)))
        val topic = topics.firstOrNull { it.isMain } ?: topics.firstOrNull()
            ?: throw ApiException("dm topic missing")
        if (group.members.isEmpty()) throw ApiException("dm member missing")
        return DmLookup(group, topic)
    }

    suspend fun loadOptions(
        remote: String = "",
        agentKind: String = "",
        workDir: String = "",
        model: String = "",
        refresh: Boolean = false,
    ): MemberOptionsDto {
        val args = linkedMapOf<String, Any?>(
            "remote" to remote.trim(),
            "agent_kind" to agentKind.trim(),
            "work_dir" to workDir.trim(),
            "model" to model.trim(),
            "refresh" to refresh,
        )
        return MemberApiParsing.parseMemberOptions(callRaw("member_options", args))
    }
}
