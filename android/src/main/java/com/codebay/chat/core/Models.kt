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
    val enabled: Boolean = true,
)

data class GroupDto(
    val id: String,
    val kind: String = "",
    val pinned: Boolean = false,
    val hiddenInAll: Boolean = false,
    val name: String = "",
    val avatar: String = "",
    val createdAt: Long = 0L,
    val updatedAt: Long = 0L,
    val members: List<MemberDto> = emptyList(),
    val memberKeys: List<String> = emptyList(),
)

data class TopicDto(
    val id: String,
    val title: String = "",
    val kind: String = "general",
    val status: String = "open",
    val isMain: Boolean = false,
    val parentMsgId: Long = 0L,
    val doneMeans: String = "",
    val verifyState: String = "",
    val createdAt: Long = 0L,
    val updatedAt: Long = 0L,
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

data class ToolDto(
    val name: String,
    val kind: String = "",
    val status: String = "",
    val detail: String = "",
    val command: String = "",
    val output: String = "",
    val phaseIdx: Int = 0,
    val phase: String = "",
    val startedMs: Long = 0L,
    val endedMs: Long = 0L,
    val savedTokens: Long = 0L,
    val seq: Int = -1,
)

data class MessageImageDto(
    val mimeType: String,
    val data: String,
)

data class TurnContextDto(
    val used: Long = 0L,
    val size: Long = 0L,
    val managed: Boolean = false,
    val proxyInput: Long = 0L,
    val proxyOutput: Long = 0L,
    val compact: String = "",
    val afterUsed: Long = 0L,
    val afterSize: Long = 0L,
    val builtinHealth: String = "",
    val builtinReason: String = "",
    val proxyUsage: String = "",
    val foldedItems: Long = 0L,
    val savedTokens: Long = 0L,
    val storageBytes: Long = 0L,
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
    val tools: List<ToolDto> = emptyList(),
    val toolCount: Int = 0,
    val toolHistory: Boolean = false,
    val images: List<MessageImageDto> = emptyList(),
    val mentions: List<String> = emptyList(),
    val triggerId: Long = 0L,
    val durationMs: Long = 0L,
    val workAction: String = "",
    val dispatchMode: String = "",
    val hop: Int = 0,
    val context: TurnContextDto? = null,
    val editable: Boolean = false,
    val retryable: Boolean = false,
    val deletable: Boolean = false,
    val progressText: String = "",
    // Cached rows may carry names and a total without actual tool details.
    val toolWindowLoaded: Boolean = tools.isNotEmpty(),
    // Optional independent receipt/error projection; null means old daemon.
    val inputReceipts: List<ToolDto>? = null,
    val inputReceiptCount: Int? = null,
    val toolIssueCount: Int? = null,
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

data class MessageToolPageDto(
    val tools: List<ToolDto> = emptyList(),
    val total: Int = 0,
    val start: Int = 0,
    val hasMore: Boolean = false,
)

data class TopicCreateDto(
    val id: String,
    val title: String = "",
    val kind: String = "general",
    val status: String = "open",
    val createdAt: Long = 0L,
    val updatedAt: Long = 0L,
)

data class DmCreateDto(val id: String)

data class FilePreviewDto(
    val path: String = "",
    val name: String = "",
    val remote: String = "",
    val kind: String = "text",
    val mimeType: String = "",
    val bytes: Long = 0L,
    val modTime: Long = 0L,
    val text: String = "",
    val startLine: Int = 0,
    val endLine: Int = 0,
    val totalLines: Int = 0,
    val targetLine: Int = 0,
    val targetEndLine: Int = 0,
    val truncated: Boolean = false,
    val hasMore: Boolean = false,
    val nextOffset: Int = 0,
    val data: String = "",
    val width: Int = 0,
    val height: Int = 0,
    val immutable: Boolean = false,
    val source: String = "",
    val digest: String = "",
)
