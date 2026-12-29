package com.codebay.chat.core

import java.util.Base64

/** Maps runtime-control and message-operation actions to chatbridge HTTP paths. */
object RuntimeBridgeActions {
    val WRITE_ACTIONS: Set<String> = setOf(
        "runtime_approve",
        "runtime_elicit",
        "runtime_cancel",
        "runtime_pause",
        "runtime_reset",
        "runtime_queue",
        "message_resend",
        "message_edit",
        "message_delete",
    )

    private val allowedImageTypes = setOf("image/png", "image/jpeg", "image/webp", "image/gif")

    private fun requireId(args: Map<String, Any?>, key: String): String {
        val value = args[key] as? String ?: throw IllegalArgumentException("id")
        val bytes = value.toByteArray(Charsets.UTF_8)
        require(bytes.size in 1..200 && value.none { it.isISOControl() })
        return value
    }

    private fun requireMessageId(args: Map<String, Any?>): Long {
        val id = (args["message_id"] as? Number)?.toLong() ?: throw IllegalArgumentException("message")
        require(id > 0L)
        return id
    }

    private fun requireText(raw: Any?, key: String, allowEmpty: Boolean = false): String {
        val text = raw as? String ?: throw IllegalArgumentException(key)
        require('\u0000' !in text)
        require(text.codePointCount(0, text.length) <= 16000)
        require(text.toByteArray(Charsets.UTF_8).size <= 16384)
        require(allowEmpty || text.trim().isNotEmpty())
        return text
    }

    private fun editImages(raw: Any?): List<Map<String, String>> {
        if (raw == null) return emptyList()
        val list = raw as? List<*> ?: throw IllegalArgumentException("images")
        require(list.size <= 4)
        var total = 0
        val out = ArrayList<Map<String, String>>(list.size)
        for (item in list) {
            val row = item as? Map<*, *> ?: throw IllegalArgumentException("images")
            val mime = (row["mime_type"] as? String)?.trim()?.lowercase()
                ?: throw IllegalArgumentException("images")
            require(mime in allowedImageTypes)
            val data = row["data"] as? String ?: throw IllegalArgumentException("images")
            val decoded = try {
                Base64.getDecoder().decode(data)
            } catch (_: Exception) {
                throw IllegalArgumentException("images")
            }
            require(decoded.isNotEmpty() && Base64.getEncoder().encodeToString(decoded) == data)
            total += decoded.size
            require(total <= 2 * 1024 * 1024)
            out.add(linkedMapOf("mime_type" to mime, "data" to data))
        }
        return out
    }

    private fun elicitContent(raw: Any?): Map<String, Any?> {
        if (raw == null) return emptyMap()
        val map = raw as? Map<*, *> ?: throw IllegalArgumentException("content")
        require(map.size <= 10)
        val out = LinkedHashMap<String, Any?>()
        for ((key, value) in map) {
            val name = key as? String ?: throw IllegalArgumentException("content")
            require(name.isNotEmpty() && name.toByteArray(Charsets.UTF_8).size <= 200)
            when (value) {
                is String -> {
                    require(value.codePointCount(0, value.length) <= 8000)
                    require(value.toByteArray(Charsets.UTF_8).size <= 16384)
                    out[name] = value
                }
                is Boolean -> out[name] = value
                is List<*> -> {
                    require(value.size <= 32)
                    out[name] = value.map { entry ->
                        val text = entry as? String ?: throw IllegalArgumentException("content")
                        require(text.codePointCount(0, text.length) <= 4000)
                        text
                    }
                }
                else -> throw IllegalArgumentException("content")
            }
        }
        return out
    }

    internal fun dispatch(
        action: String,
        args: Map<String, Any?>,
        request: (String, Map<String, Any?>?) -> JValue,
        encodeQuery: (String) -> String,
    ): JValue = when (action) {
        "runtime" -> {
            val hasGroup = args.containsKey("group_id") && args["group_id"] != null
            val topicId = (args["topic_id"] as? String).orEmpty()
            if (!hasGroup) {
                require(topicId.isEmpty() && (!args.containsKey("topic_id") || args["topic_id"] == null))
                request("runtime", null)
            } else {
                val groupId = requireId(args, "group_id")
                val path = buildString {
                    append("runtime?group_id=").append(encodeQuery(groupId))
                    if (topicId.isNotEmpty()) {
                        requireId(args, "topic_id")
                        append("&topic_id=").append(encodeQuery(topicId))
                    }
                }
                request(path, null)
            }
        }
        "runtime_approve" -> {
            val groupId = requireId(args, "group_id")
            val topicId = requireId(args, "topic_id")
            val memberId = requireId(args, "member_id")
            val requestId = (args["request_id"] as? Number)?.toLong() ?: throw IllegalArgumentException("request")
            require(requestId > 0L)
            val optionId = requireId(args, "option_id")
            request(
                "runtime/approve",
                linkedMapOf(
                    "group_id" to groupId,
                    "topic_id" to topicId,
                    "member_id" to memberId,
                    "request_id" to requestId,
                    "option_id" to optionId,
                ),
            )
        }
        "runtime_elicit" -> {
            val groupId = requireId(args, "group_id")
            val topicId = requireId(args, "topic_id")
            val memberId = requireId(args, "member_id")
            val requestId = (args["request_id"] as? Number)?.toLong() ?: throw IllegalArgumentException("request")
            require(requestId > 0L)
            val answer = args["action"] as? String ?: throw IllegalArgumentException("action")
            require(answer == "accept" || answer == "decline" || answer == "cancel")
            val payload = linkedMapOf<String, Any?>(
                "group_id" to groupId,
                "topic_id" to topicId,
                "member_id" to memberId,
                "request_id" to requestId,
                "action" to answer,
            )
            val content = elicitContent(args["content"])
            if (content.isNotEmpty()) payload["content"] = content
            request("runtime/elicit", payload)
        }
        "runtime_cancel" -> {
            val groupId = requireId(args, "group_id")
            val topicId = requireId(args, "topic_id")
            val payload = linkedMapOf<String, Any?>("group_id" to groupId, "topic_id" to topicId)
            val memberId = (args["member_id"] as? String).orEmpty()
            if (memberId.isNotEmpty()) {
                requireId(args, "member_id")
                payload["member_id"] = memberId
            }
            request("runtime/cancel", payload)
        }
        "runtime_pause" -> {
            val groupId = requireId(args, "group_id")
            val topicId = requireId(args, "topic_id")
            val paused = args["paused"] as? Boolean ?: throw IllegalArgumentException("paused")
            request(
                "runtime/pause",
                linkedMapOf("group_id" to groupId, "topic_id" to topicId, "paused" to paused),
            )
        }
        "runtime_reset" -> {
            val groupId = requireId(args, "group_id")
            val topicId = requireId(args, "topic_id")
            val memberId = requireId(args, "member_id")
            request(
                "runtime/reset",
                linkedMapOf("group_id" to groupId, "topic_id" to topicId, "member_id" to memberId),
            )
        }
        "runtime_queue" -> {
            val groupId = requireId(args, "group_id")
            val topicId = requireId(args, "topic_id")
            val memberId = requireId(args, "member_id")
            val op = args["op"] as? String ?: throw IllegalArgumentException("op")
            require(op == "promote" || op == "remove" || op == "clear")
            val payload = linkedMapOf<String, Any?>(
                "group_id" to groupId,
                "topic_id" to topicId,
                "member_id" to memberId,
                "op" to op,
                "item_id" to "",
            )
            if (op != "clear") {
                payload["item_id"] = requireId(args, "item_id")
            } else {
                payload.remove("item_id")
            }
            request("runtime/queue", payload)
        }
        "message_resend" -> {
            val payload = linkedMapOf<String, Any?>(
                "group_id" to requireId(args, "group_id"),
                "topic_id" to requireId(args, "topic_id"),
                "message_id" to requireMessageId(args),
            )
            request("messages/resend", payload)
        }
        "message_edit" -> {
            val groupId = requireId(args, "group_id")
            val topicId = requireId(args, "topic_id")
            val messageId = requireMessageId(args)
            val original = requireText(args["original"], "original", allowEmpty = true)
            val text = requireText(args["text"], "text", allowEmpty = true)
            val payload = linkedMapOf<String, Any?>(
                "group_id" to groupId,
                "topic_id" to topicId,
                "message_id" to messageId,
                "original" to original,
                "text" to text,
            )
            val images = editImages(args["images"])
            if (images.isNotEmpty()) payload["images"] = images
            val confirmed = (args["confirmed_through"] as? Number)?.toLong() ?: 0L
            if (confirmed > 0L) payload["confirmed_through"] = confirmed
            if (args["revert_workspace"] == true) payload["revert_workspace"] = true
            request("messages/edit", payload)
        }
        "message_delete" -> {
            val payload = linkedMapOf<String, Any?>(
                "group_id" to requireId(args, "group_id"),
                "topic_id" to requireId(args, "topic_id"),
                "message_id" to requireMessageId(args),
            )
            request("messages/delete", payload)
        }
        else -> throw IllegalArgumentException("operation")
    }
}

class RuntimeApi(private val callRaw: suspend (String, Map<String, Any?>) -> JValue) {
    suspend fun snapshot(groupId: String = "", topicId: String = ""): RuntimeSnapshotDto {
        val args = linkedMapOf<String, Any?>()
        if (groupId.isNotEmpty()) args["group_id"] = groupId
        if (topicId.isNotEmpty()) args["topic_id"] = topicId
        return RuntimeApiParsing.parseSnapshot(callRaw("runtime", args))
    }

    suspend fun approve(
        groupId: String,
        topicId: String,
        memberId: String,
        requestId: Long,
        optionId: String,
    ) {
        RuntimeApiParsing.requireOk(
            callRaw(
                "runtime_approve",
                mapOf(
                    "group_id" to groupId,
                    "topic_id" to topicId,
                    "member_id" to memberId,
                    "request_id" to requestId,
                    "option_id" to optionId,
                ),
            ),
        )
    }

    suspend fun elicit(
        groupId: String,
        topicId: String,
        memberId: String,
        requestId: Long,
        action: String,
        content: Map<String, Any?> = emptyMap(),
    ) {
        val args = linkedMapOf<String, Any?>(
            "group_id" to groupId,
            "topic_id" to topicId,
            "member_id" to memberId,
            "request_id" to requestId,
            "action" to action,
        )
        if (content.isNotEmpty()) args["content"] = content
        RuntimeApiParsing.requireOk(callRaw("runtime_elicit", args))
    }

    suspend fun cancelTopic(groupId: String, topicId: String) {
        RuntimeApiParsing.requireOk(
            callRaw("runtime_cancel", mapOf("group_id" to groupId, "topic_id" to topicId)),
        )
    }

    suspend fun cancelMember(groupId: String, topicId: String, memberId: String) {
        RuntimeApiParsing.requireOk(
            callRaw(
                "runtime_cancel",
                mapOf("group_id" to groupId, "topic_id" to topicId, "member_id" to memberId),
            ),
        )
    }

    suspend fun pause(groupId: String, topicId: String, paused: Boolean) {
        RuntimeApiParsing.requireOk(
            callRaw(
                "runtime_pause",
                mapOf("group_id" to groupId, "topic_id" to topicId, "paused" to paused),
            ),
        )
    }

    suspend fun resetMember(groupId: String, topicId: String, memberId: String) {
        RuntimeApiParsing.requireOk(
            callRaw(
                "runtime_reset",
                mapOf("group_id" to groupId, "topic_id" to topicId, "member_id" to memberId),
            ),
        )
    }

    suspend fun queue(
        groupId: String,
        topicId: String,
        memberId: String,
        op: String,
        itemId: String = "",
    ) {
        val args = linkedMapOf<String, Any?>(
            "group_id" to groupId,
            "topic_id" to topicId,
            "member_id" to memberId,
            "op" to op,
        )
        if (itemId.isNotEmpty()) args["item_id"] = itemId
        RuntimeApiParsing.requireOk(callRaw("runtime_queue", args))
    }

    suspend fun resend(groupId: String, topicId: String, messageId: Long) {
        RuntimeApiParsing.requireOk(
            callRaw(
                "message_resend",
                mapOf("group_id" to groupId, "topic_id" to topicId, "message_id" to messageId),
            ),
        )
    }

    suspend fun edit(
        groupId: String,
        topicId: String,
        messageId: Long,
        original: String,
        text: String,
        images: List<MessageImageDto> = emptyList(),
        confirmedThrough: Long = 0L,
    ): Long {
        val args = linkedMapOf<String, Any?>(
            "group_id" to groupId,
            "topic_id" to topicId,
            "message_id" to messageId,
            "original" to original,
            "text" to text,
        )
        if (images.isNotEmpty()) {
            args["images"] = images.map { linkedMapOf("mime_type" to it.mimeType, "data" to it.data) }
        }
        if (confirmedThrough > 0L) {
            args["confirmed_through"] = confirmedThrough
        }
        return RuntimeApiParsing.parseMessageId(callRaw("message_edit", args))
    }

    suspend fun delete(groupId: String, topicId: String, messageId: Long) {
        RuntimeApiParsing.requireOk(
            callRaw(
                "message_delete",
                mapOf("group_id" to groupId, "topic_id" to topicId, "message_id" to messageId),
            ),
        )
    }
}
