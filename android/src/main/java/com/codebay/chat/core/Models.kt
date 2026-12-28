package com.codebay.chat.core

data class MemberDto(
    val profileId: String = "",
    val avatar: String = "",
    val id: String = "",
    val handle: String = "",
    val name: String = "",
    val remote: String = "",
    val agentKind: String = "",
    val model: String = "",
)

data class GroupDto(
    val id: String,
    val kind: String = "",
    val pinned: Boolean = false,
    val name: String = "",
    val avatar: String = "",
    val members: List<MemberDto> = emptyList(),
    val memberKeys: List<String> = emptyList(),
)

data class TopicDto(
    val id: String,
    val title: String = "",
    val isMain: Boolean = false,
    val parentMsgId: Long = 0L,
    val doneMeans: String = "",
    val verifyState: String = "",
)

data class PreviewDto(
    val id: Long,
    val text: String = "",
    val createdAt: Long = 0L,
)

data class InboxDto(
    val selfAvatar: String = "",
    val groups: List<GroupDto>,
    val topics: Map<String, List<TopicDto>>,
    val previews: Map<String, PreviewDto>,
)

data class MessageDto(
    val id: Long,
    val senderId: String = "",
    val sender: String = "",
    val senderRemote: String = "",
    val kind: String = "",
    val text: String = "",
    val status: String = "",
    val createdAt: Long = 0L,
    val toolNames: List<String> = emptyList(),
)

data class MessagePageDto(
    val split: Boolean = false,
    val nextPart: String = "",
    val messages: List<MessageDto> = emptyList(),
    val hasMore: Boolean = false,
)

data class MessagePartDto(
    val id: Long,
    val text: String,
    val nextPart: String = "",
)

data class TopicCreateDto(val id: String, val title: String = "")

data class DmCreateDto(val id: String)
