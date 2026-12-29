package com.codebay.chat.core

import java.util.Base64

object WorkspaceConstants {
    const val MAX_UPLOAD_BYTES = 700 * 1024
    const val MAX_AUTO_HOPS = 20
    const val DEFAULT_AUTO_HOPS = 6
    const val MAX_NAME_BYTES = 256
    const val MAX_PROJECT_BYTES = 256
    const val MAX_INSTRUCTIONS_BYTES = 16 * 1024
    const val MAX_DONE_MEANS_BYTES = 4 * 1024
    const val MAX_TITLE_BYTES = 512
    const val MAX_ARCHIVE_TITLE_BYTES = 256
    const val MAX_QUERY_BYTES = 256
    const val MAX_FILENAME_BYTES = 200

    val TOPIC_KINDS = listOf("general", "feature", "bug", "investigate")
    val COLLAB_MODES = listOf("normal", "once", "direct")
    val ISOLATION_MODES = listOf("auto", "worktree", "shared")

    fun normalizeTopicKind(raw: String): String = when (raw.trim().lowercase()) {
        "feature", "bug", "investigate", "general" -> raw.trim().lowercase()
        else -> "general"
    }

    fun normalizeCollabMode(raw: String): String = when (raw.trim().lowercase()) {
        "once", "direct", "normal" -> raw.trim().lowercase()
        else -> "normal"
    }

    fun normalizeIsolationMode(raw: String): String = when (raw.trim().lowercase()) {
        "worktree", "shared", "auto" -> raw.trim().lowercase()
        else -> "auto"
    }

    fun topicKindLabel(kind: String): String = when (normalizeTopicKind(kind)) {
        "feature" -> Loc.t("需求", "Feature")
        "bug" -> Loc.t("BUG", "Bug")
        "investigate" -> Loc.t("调研", "Investigate")
        else -> Loc.t("通用", "General")
    }

    fun collabModeLabel(mode: String): String = when (normalizeCollabMode(mode)) {
        "once" -> Loc.t("单轮响应", "Once")
        "direct" -> Loc.t("仅直接响应", "Direct")
        else -> Loc.t("自动协作", "Auto")
    }

    fun isolationModeLabel(mode: String): String = when (normalizeIsolationMode(mode)) {
        "worktree" -> Loc.t("强制隔离", "Worktree")
        "shared" -> Loc.t("共享目录", "Shared")
        else -> Loc.t("自动隔离", "Auto")
    }

    fun isValidArtifactName(raw: String): Boolean {
        val name = raw.trim()
        if (name.isEmpty() || name.toByteArray(Charsets.UTF_8).size > MAX_FILENAME_BYTES) return false
        if (name.startsWith(".") || name.contains('/') || name.contains('\\')) return false
        if (name.any { it.isISOControl() }) return false
        return true
    }

    fun sanitizeUploadName(raw: String): String {
        val base = raw.substringAfterLast('/').substringAfterLast('\\').trim()
            .replace(Regex("[\\u0000-\\u001F\\u007F]"), "")
            .trimStart('.')
        if (base.isEmpty()) return "upload.bin"
        val bytes = base.toByteArray(Charsets.UTF_8)
        if (bytes.size <= MAX_FILENAME_BYTES) return base
        val extIdx = base.lastIndexOf('.')
        val ext = if (extIdx > 0 && base.length - extIdx <= 16) base.substring(extIdx) else ""
        val keep = (MAX_FILENAME_BYTES - ext.toByteArray(Charsets.UTF_8).size).coerceAtLeast(16)
        var stem = base.substring(0, if (ext.isNotEmpty()) extIdx else base.length)
        while (stem.toByteArray(Charsets.UTF_8).size > keep && stem.isNotEmpty()) {
            stem = stem.dropLast(1)
        }
        return (stem.ifEmpty { "file" }) + ext
    }

    fun encodeBase64(data: ByteArray): String = Base64.getEncoder().encodeToString(data)

    fun formatBytes(size: Long): String = when {
        size >= 1024L * 1024L -> String.format(java.util.Locale.ROOT, "%.1f MB", size / (1024.0 * 1024.0))
        size >= 1024L -> String.format(java.util.Locale.ROOT, "%.1f KB", size / 1024.0)
        else -> "$size B"
    }
}

data class GroupDetailDto(
    val id: String,
    val kind: String = "group",
    val name: String = "",
    val avatar: String = "",
    val projectKey: String = "",
    val pinned: Boolean = false,
    val hiddenInAll: Boolean = false,
    val leadMemberId: String = "",
    val maxAutoHops: Int = WorkspaceConstants.DEFAULT_AUTO_HOPS,
    val isolationMode: String = "auto",
    val collabMode: String = "normal",
    val instructions: String = "",
    val members: List<MemberDto> = emptyList(),
    val projects: List<String> = emptyList(),
)

data class TopicVerifyDto(
    val state: String = "",
    val exitCode: Int = 0,
    val output: String = "",
    val remote: String = "",
    val command: String = "",
    val at: Long = 0L,
    val durationMs: Long = 0L,
    val truncated: Boolean = false,
    val timedOut: Boolean = false,
    val cwd: String = "",
)

data class TopicDetailDto(
    val id: String,
    val groupId: String,
    val title: String = "",
    val kind: String = "general",
    val status: String = "open",
    val isMain: Boolean = false,
    val doneMeans: String = "",
    val readOnly: Boolean = false,
    val verifyCommand: String = "",
    val verifyRemote: String = "",
    val verifyWorkDir: String = "",
    val canVerify: Boolean = false,
    val verifyDisabledReason: String = "",
    val verify: TopicVerifyDto = TopicVerifyDto(),
    val createdAt: Long = 0L,
    val updatedAt: Long = 0L,
)

data class TopicClearResultDto(
    val ok: Boolean = false,
    val archiveId: String = "",
    val archiveTitle: String = "",
)

data class SearchHitDto(
    val topicId: String,
    val topicTitle: String = "",
    val messageId: Long,
    val sender: String = "",
    val snippet: String = "",
)

data class MessageSearchResultDto(
    val query: String = "",
    val topicId: String = "",
    val disabled: Boolean = false,
    val hits: List<SearchHitDto> = emptyList(),
)

data class MessageContextDto(
    val targetId: Long = 0L,
    val targetFound: Boolean = false,
    val messages: List<MessageDto> = emptyList(),
    val hasMore: Boolean = false,
    val hasNewer: Boolean = false,
)

data class WorkspaceStatsDto(
    val goal: String = "",
    val mode: String = "",
    val running: Int = 0,
    val tools: Int = 0,
    val tokens: Long = 0L,
    val millis: Long = 0L,
    val pendingNotes: Int = 0,
)

data class ArtifactItemDto(
    val id: Long,
    val messageId: Long = 0L,
    val version: Int = 1,
    val size: Int = 0,
    val author: String = "",
    val name: String = "",
    val kind: String = "file",
    val digest: String = "",
    val mime: String = "",
    val description: String = "",
)

data class WorkspaceArtifactsDto(
    val stats: WorkspaceStatsDto = WorkspaceStatsDto(),
    val sharedFilesEnabled: Boolean = true,
    val topicResolved: Boolean = false,
    val maxUploadBytes: Int = WorkspaceConstants.MAX_UPLOAD_BYTES,
    val artifacts: List<ArtifactItemDto> = emptyList(),
)

data class SnapshotItemDto(
    val messageId: Long,
    val memberId: String = "",
    val memberName: String = "",
    val memberHandle: String = "",
    val remote: String = "",
    val workDir: String = "",
    val hasAfter: Boolean = false,
    val beforeShort: String = "",
    val afterShort: String = "",
    val createdAt: Long = 0L,
)

data class SnapshotDiffDto(
    val messageId: Long,
    val toCurrent: Boolean = false,
    val patch: String = "",
    val truncated: Boolean = false,
    val totalBytes: Int = 0,
    val filesChanged: Int = 0,
    val additions: Int = 0,
    val deletions: Int = 0,
)

enum class DiffLineKind { FileHeader, Hunk, Add, Remove, Context }

data class DiffLine(
    val kind: DiffLineKind,
    val text: String,
    val oldLine: Int? = null,
    val newLine: Int? = null,
)

object UnifiedDiffParser {
    private val hunkRegex = Regex("^@@ -(\\d+)(?:,\\d+)? \\+(\\d+)(?:,\\d+)? @@.*$")

    fun parse(patch: String): List<DiffLine> {
        if (patch.isEmpty()) return emptyList()
        val lines = patch.replace("\r\n", "\n").split('\n')
        val out = ArrayList<DiffLine>(lines.size)
        var oldNum = 0
        var newNum = 0
        var inHunk = false
        for (raw in lines) {
            when {
                raw.startsWith("diff --git ") ||
                    raw.startsWith("index ") ||
                    raw.startsWith("new file mode ") ||
                    raw.startsWith("deleted file mode ") ||
                    raw.startsWith("--- ") ||
                    raw.startsWith("+++ ") -> {
                    inHunk = false
                    out.add(DiffLine(DiffLineKind.FileHeader, raw))
                }
                raw.startsWith("@@ ") -> {
                    val m = hunkRegex.matchEntire(raw)
                    if (m != null) {
                        oldNum = m.groupValues[1].toIntOrNull() ?: 1
                        newNum = m.groupValues[2].toIntOrNull() ?: 1
                        inHunk = true
                    }
                    out.add(DiffLine(DiffLineKind.Hunk, raw))
                }
                raw.startsWith("+") && inHunk -> {
                    out.add(DiffLine(DiffLineKind.Add, raw, oldLine = null, newLine = newNum))
                    newNum++
                }
                raw.startsWith("-") && inHunk -> {
                    out.add(DiffLine(DiffLineKind.Remove, raw, oldLine = oldNum, newLine = null))
                    oldNum++
                }
                raw.startsWith(" ") && inHunk -> {
                    out.add(DiffLine(DiffLineKind.Context, raw, oldLine = oldNum, newLine = newNum))
                    oldNum++
                    newNum++
                }
                raw.isNotEmpty() -> {
                    out.add(DiffLine(DiffLineKind.Context, raw))
                }
            }
        }
        return out
    }
}

data class GroupFormDraft(
    val editing: Boolean = false,
    val groupId: String = "",
    val returnScreen: Screen = Screen.Home,
    val name: String = "",
    val projectKey: String = "",
    val avatar: String = "",
    val pinned: Boolean = false,
    val leadMemberId: String = "",
    val maxAutoHops: Int = WorkspaceConstants.DEFAULT_AUTO_HOPS,
    val isolationMode: String = "auto",
    val collabMode: String = "normal",
    val instructions: String = "",
    val members: List<MemberDto> = emptyList(),
    val projects: List<String> = emptyList(),
    val loading: Boolean = false,
    val saving: Boolean = false,
    val error: String = "",
)

data class TopicFormDraft(
    val groupId: String = "",
    val topicId: String = "",
    val returnScreen: Screen = Screen.TopicChat,
    val title: String = "",
    val kind: String = "general",
    val status: String = "open",
    val isMain: Boolean = false,
    val doneMeans: String = "",
    val readOnly: Boolean = false,
    val verifyCommand: String = "",
    val verifyRemote: String = "",
    val verifyWorkDir: String = "",
    val canVerify: Boolean = false,
    val verifyDisabledReason: String = "",
    val verify: TopicVerifyDto = TopicVerifyDto(),
    val loading: Boolean = false,
    val saving: Boolean = false,
    val verifying: Boolean = false,
    val error: String = "",
)

data class MessageSearchState(
    val groupId: String = "",
    val topicId: String = "",
    val scopeAllTopics: Boolean = false,
    val returnScreen: Screen = Screen.Group,
    val query: String = "",
    val submittedQuery: String = "",
    val searching: Boolean = false,
    val disabled: Boolean = false,
    val error: String = "",
    val hits: List<SearchHitDto> = emptyList(),
)

enum class WorkspaceOutputsTab { Artifacts, Snapshots }

data class WorkspaceOutputsState(
    val groupId: String = "",
    val topicId: String = "",
    val topicKey: String = "",
    val topicTitle: String = "",
    val returnScreen: Screen = Screen.TopicChat,
    val tab: WorkspaceOutputsTab = WorkspaceOutputsTab.Artifacts,
    val loadingArtifacts: Boolean = false,
    val loadingSnapshots: Boolean = false,
    val uploading: Boolean = false,
    val error: String = "",
    val artifactsData: WorkspaceArtifactsDto = WorkspaceArtifactsDto(),
    val snapshots: List<SnapshotItemDto> = emptyList(),
)

data class SnapshotDiffState(
    val groupId: String = "",
    val topicId: String = "",
    val messageId: Long = 0L,
    val memberName: String = "",
    val toCurrent: Boolean = false,
    val loading: Boolean = false,
    val error: String = "",
    val wrap: Boolean = false,
    val diff: SnapshotDiffDto? = null,
)

sealed class WorkspaceSheetState {
    data object None : WorkspaceSheetState()
    data class ConfirmDeleteGroup(val groupId: String, val name: String, val isDm: Boolean = false) : WorkspaceSheetState()
    data class ConfirmDeleteTopic(val groupId: String, val topicId: String, val title: String) : WorkspaceSheetState()
    data class ConfirmClearTopic(
        val groupId: String,
        val topicId: String,
        val title: String,
        val isDm: Boolean = false,
        val backup: Boolean = false,
        val archiveTitle: String = "",
    ) : WorkspaceSheetState()
    data class ConfirmResetDm(val groupId: String, val memberId: String, val topicId: String, val name: String) : WorkspaceSheetState()
    data object GroupAvatarPicker : WorkspaceSheetState()
}

data class WorkspaceManageState(
    val busy: Boolean = false,
    val newTopicKind: String = "feature",
    val newTopicDoneMeans: String = "",
    val groupForm: GroupFormDraft? = null,
    val topicForm: TopicFormDraft? = null,
    val search: MessageSearchState = MessageSearchState(),
    val outputs: WorkspaceOutputsState = WorkspaceOutputsState(),
    val diff: SnapshotDiffState = SnapshotDiffState(),
    val anchoredChatKey: String = "",
    val verifyOverrides: Map<String, TopicVerifyDto> = emptyMap(),
    val sheet: WorkspaceSheetState = WorkspaceSheetState.None,
)
