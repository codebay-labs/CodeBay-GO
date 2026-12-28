package com.codebay.chat.core

import com.codebay.chat.HttpFailure
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope

data class DmLookup(val group: GroupDto, val topic: TopicDto)

class ChatRepository(private val call: suspend (String, Map<String, Any?>) -> JValue) {
    suspend fun loadChannels(): InboxDto {
        try {
            return ApiParsing.parseInbox(call("inbox", emptyMap()))
        } catch (failure: HttpFailure) {
            if (failure.status != 404) throw failure
        }
        val groups = ApiParsing.parseGroups(call("groups", emptyMap()))
        val topics = mutableMapOf<String, List<TopicDto>>()
        for (chunk in groups.chunked(3)) {
            val rows = coroutineScope {
                chunk.map { group ->
                    async {
                        val response = call("topics", mapOf("group_id" to group.id))
                        group.id to ApiParsing.parseTopics(response)
                    }
                }.awaitAll()
            }
            rows.forEach { (groupId, list) -> topics[groupId] = list }
        }
        return InboxDto(
            selfAvatar = "",
            groups = groups,
            topics = topics,
            previews = emptyMap(),
        )
    }

    suspend fun fetchPage(
        route: Route,
        before: Long,
        isCurrent: () -> Boolean,
    ): MessagePageDto? {
        val rows = mutableListOf<MessageDto>()
        var cursor = before
        var more = false
        while (true) {
            val args = linkedMapOf<String, Any?>(
                "group_id" to route.groupId,
                "topic_id" to route.topicId,
            )
            if (cursor > 0) args["before"] = cursor
            val batch = ApiParsing.parseMessagePage(call("messages", args))
            val items = batch.messages.toMutableList()
            if (!isCurrent()) return null
            if (items.isEmpty()) {
                if (batch.split || batch.nextPart.isNotEmpty()) throw ApiException("empty batch")
                more = false
                break
            }
            if (cursor > 0 && items.any { it.id >= cursor }) throw ApiException("invalid cursor")
            if (batch.nextPart.isNotEmpty()) {
                if (items.size != 1) throw ApiException("invalid fragment")
                val row = items[0]
                val text = StringBuilder(row.text)
                var next = batch.nextPart
                val visited = HashSet<String>()
                while (next.isNotEmpty()) {
                    if (!visited.add(next)) throw ApiException("repeated continuation")
                    val partResponse = call(
                        "messages",
                        linkedMapOf(
                            "group_id" to route.groupId,
                            "topic_id" to route.topicId,
                            "part" to next,
                        ),
                    )
                    if (!isCurrent()) return null
                    val part = ApiParsing.parseMessagePart(partResponse)
                    if (part.id != row.id || part.text.isEmpty()) throw ApiException("message changed")
                    text.append(part.text)
                    next = part.nextPart
                }
                items[0] = row.copy(text = text.toString())
            }
            rows.addAll(0, items)
            cursor = items[0].id
            more = batch.hasMore
            if (!batch.split || !more) break
            if (rows.size >= 50) break
        }
        if (rows.size > 50) {
            rows.subList(0, rows.size - 50).clear()
            more = true
        }
        return MessagePageDto(messages = rows.toList(), hasMore = more)
    }

    // fetchTools loads one page of older tools before the absolute sequence cursor.
    suspend fun fetchTools(
        route: Route,
        messageId: Long,
        before: Int,
        isCurrent: () -> Boolean,
    ): MessageToolPageDto? {
        if (messageId <= 0L || before < 0) throw ApiException("invalid tool cursor")
        val args = linkedMapOf<String, Any?>(
            "group_id" to route.groupId,
            "topic_id" to route.topicId,
            "message_id" to messageId,
        )
        if (before > 0) args["before"] = before
        val page = ApiParsing.parseMessageTools(call("tools", args))
        if (!isCurrent()) return null
        if (page.start > page.total || page.start + page.tools.size > page.total) {
            throw ApiException("invalid tool page")
        }
        if (before > 0 && page.start >= before) throw ApiException("invalid tool cursor")
        return page
    }

    suspend fun send(route: Route, text: String, images: List<DraftImage> = emptyList(), replyTo: Long = 0L) {
        val args = linkedMapOf<String, Any?>(
            "group_id" to route.groupId,
            "topic_id" to route.topicId,
            "text" to text,
        )
        if (images.isNotEmpty()) {
            args["images"] = images.map {
                linkedMapOf("mime_type" to it.mimeType, "data" to it.data)
            }
        }
        if (replyTo > 0L) args["reply_to"] = replyTo
        ApiParsing.parseOk(
            call("send", args),
        )
    }

    suspend fun createTopic(groupId: String, title: String): TopicDto {
        val created = ApiParsing.parseTopicCreate(
            call("create", linkedMapOf("group_id" to groupId, "title" to title)),
        )
        return TopicDto(id = created.id, title = created.title.ifEmpty { title })
    }

    suspend fun openDm(groupId: String, memberId: String): DmLookup {
        val dm = ApiParsing.parseDmCreate(
            call("dm", linkedMapOf("group_id" to groupId, "member_id" to memberId)),
        )
        val groups = ApiParsing.parseGroups(call("groups", emptyMap()))
        val group = groups.firstOrNull { it.id == dm.id && it.kind == "dm" }
            ?: throw ApiException("dm missing")
        val topics = ApiParsing.parseTopics(call("topics", mapOf("group_id" to dm.id)))
        val topic = topics.firstOrNull { it.isMain } ?: topics.firstOrNull()
            ?: throw ApiException("dm topic missing")
        if (group.members.isEmpty()) throw ApiException("dm member missing")
        return DmLookup(group, topic)
    }

    suspend fun unpair() {
        ApiParsing.parseOk(call("unpair", emptyMap()))
    }
}
