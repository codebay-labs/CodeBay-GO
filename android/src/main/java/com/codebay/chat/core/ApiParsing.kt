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
            model = item.optString("model") ?: "",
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
            name = item.optString("name") ?: "",
            avatar = item.optString("avatar") ?: "",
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
            isMain = item.optBool("is_main", false),
            parentMsgId = item.optLong("parent_msg_id", 0L),
            doneMeans = item.optString("done_means") ?: "",
            verifyState = item.optString("verify_state") ?: "",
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

    private fun parseMessage(value: JValue): MessageDto {
        val item = obj(value)
        val id = item.optLong("id", 0L)
        if (id <= 0L) throw ApiException("message id")
        val tools = item.get("tool_names")?.let { arr(it).strings() } ?: emptyList()
        return MessageDto(
            id = id,
            senderId = item.optString("sender_id") ?: "",
            sender = item.optString("sender") ?: "",
            senderRemote = item.optString("sender_remote") ?: "",
            kind = item.optString("kind") ?: "",
            text = item.optString("text") ?: "",
            status = item.optString("status") ?: "",
            createdAt = item.optLong("created_at", 0L),
            toolNames = tools,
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

    fun parseMessagePart(value: JValue): MessagePartDto {
        val root = obj(value)
        return MessagePartDto(
            id = root.optLong("id", 0L),
            text = root.optString("text") ?: "",
            nextPart = root.optString("next_part") ?: "",
        )
    }

    fun parseTopicCreate(value: JValue): TopicCreateDto {
        val root = obj(value)
        val id = root.optString("id") ?: throw ApiException("topic id")
        if (id.isEmpty()) throw ApiException("topic id")
        return TopicCreateDto(id = id, title = root.optString("title") ?: "")
    }

    fun parseDmCreate(value: JValue): DmCreateDto {
        val root = obj(value)
        val id = root.optString("id") ?: throw ApiException("dm id")
        if (id.isEmpty()) throw ApiException("dm id")
        return DmCreateDto(id)
    }

    fun parseOk(value: JValue) {
        val root = obj(value)
        if (!root.bool("ok")) throw ApiException("not ok")
    }
}
