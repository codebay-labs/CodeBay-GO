package com.codebay.chat.core

import com.codebay.chat.HttpFailure
import kotlinx.coroutines.CancellationException

data class KnowledgeArtifact(
    val topicId: String, val id: Long, val messageId: Long, val version: Int, val name: String,
    val kind: String, val mime: String, val digest: String, val size: Long, val sourceOnly: Boolean,
    val sourceNode: Long, val localAvailable: Boolean,
)

data class KnowledgeItem(
    val id: String, val groupId: String, val topicId: String, val sourceMessageId: Long,
    val kind: String, val title: String, val content: String, val status: String,
    val pinned: Boolean, val createdBy: String, val automatic: Boolean, val artifact: KnowledgeArtifact?,
    val supersededBy: String = "", val createdAt: String = "", val stageId: String = "", val requestMessageId: Long = 0, val sourceTopicTitle: String = "", val contentTruncated: Boolean = false,
)

data class KnowledgeState(
    val groupId: String = "", val title: String = "", val backScreen: Screen = Screen.Group,
    val query: String = "", val submittedQuery: String = "", val items: List<KnowledgeItem> = emptyList(),
    val loading: Boolean = false, val error: String = "", val includeHistory: Boolean = false,
)

internal object KnowledgeParsing {
    fun parse(value: JValue, groupId: String): List<KnowledgeItem> {
        val rows = ((value as JValue.Obj).get("items") as? JValue.Arr)?.objs().orEmpty()
        require(rows.size <= 100)
        return rows.map { row ->
            fun str(key: String) = row.optString(key).orEmpty()
            val id = row.string("id")
            val group = row.string("channel_id")
            val topic = str("topic_id")
            require(group == groupId && id.isNotBlank())
            val artifact = (row.get("artifact") as? JValue.Obj)?.let { a ->
                val item = KnowledgeArtifact(a.string("topic_id"), a.optLong("id"), a.optLong("message_id"), a.optLong("version").toInt(), a.string("name"), a.optString("kind").orEmpty(), a.optString("mime").orEmpty(), a.string("digest"), a.optLong("size"), a.optBool("source_only"), a.optLong("source_node"), a.optBool("local_available"))
                require(item.topicId == topic && item.id > 0 && item.version > 0 && item.size >= 0 && validDigest(item.digest) && item.sourceNode in 0..255)
                item
            }
            KnowledgeItem(id, group, topic, row.optLong("source_msg_id"), str("kind"), str("title"), str("content"), str("status"), row.optBool("pinned"), str("created_by"), row.optBool("automatic"), artifact, str("superseded_by"), str("created_at"), str("stage_id"), row.optLong("request_message_id"), str("source_topic_title"), row.optBool("content_truncated"))
        }.also { require(it.map(KnowledgeItem::id).distinct().size == it.size) }
    }
}

class KnowledgeController(private val vm: ChatViewModel) {
    private var seq = 0L
    private val state get() = vm.state.knowledge
    private fun update(f: (KnowledgeState) -> KnowledgeState) = vm.updateMemberState { it.copy(knowledge = f(it.knowledge)) }

    fun open(groupId: String, title: String, back: Screen = vm.state.screen) {
        if (vm.guardMemberUnauthorized() || groupId.isBlank() || vm.state.groups.none { it.id == groupId && it.kind != "dm" }) return
        ++seq
        vm.updateMemberState { it.copy(screen = Screen.GroupKnowledge, overlay = Overlay.None, knowledge = KnowledgeState(groupId, title, back)) }
        refresh()
    }
    fun query(value: String) {
        var used = 0
        val bounded = StringBuilder()
        for (cp in value.codePoints().toArray()) {
            val text = String(Character.toChars(cp))
            val size = text.toByteArray().size
            if (used + size > 256) break
            used += size
            bounded.append(text)
        }
        update { it.copy(query = bounded.toString()) }
    }
    fun toggleHistory() {
        update { it.copy(includeHistory = !it.includeHistory, items = emptyList()) }
        refresh()
    }
    fun refresh() {
        val old = state
        if (old.groupId.isBlank() || vm.state.screen != Screen.GroupKnowledge) return
        val search = old.query.trim()
        val token = ++seq
        val epoch = vm.currentMemberGeneration()
        update { it.copy(loading = true, submittedQuery = search, items = if (it.submittedQuery == search) it.items else emptyList(), error = "") }
        vm.launchMember {
            try {
                val result = KnowledgeParsing.parse(vm.callMemberRaw("knowledge", mapOf("group_id" to old.groupId, "q" to search, "limit" to 100, "include_history" to old.includeHistory)), old.groupId)
                if (token != seq || epoch != vm.currentMemberGeneration()) return@launchMember
                update { it.copy(loading = false, items = result) }
            } catch (cancelled: CancellationException) { throw cancelled }
            catch (err: Exception) {
                if (token != seq || epoch != vm.currentMemberGeneration()) return@launchMember
                if (err is HttpFailure && err.status == 401) vm.onMemberUnauthorized()
                else update { it.copy(loading = false, error = Loc.t("知识库暂不可用，请刷新重试", "Knowledge unavailable. Refresh to retry.")) }
            }
        }
    }
    fun preview(item: KnowledgeItem) {
        if (vm.state.screen != Screen.GroupKnowledge || item.groupId != state.groupId || state.items.none { it == item }) return
        item.artifact?.let { vm.deliveryActions.openKnowledgeArtifact(item, it) }
    }
    fun source(item: KnowledgeItem) {
        if (vm.state.screen != Screen.GroupKnowledge || item.groupId != state.groupId || state.items.none { it == item } || item.topicId.isBlank()) return
        val message = item.requestMessageId.takeIf { it > 0 } ?: item.sourceMessageId.takeIf { it > 0 } ?: item.artifact?.messageId ?: 0
        if (message <= 0) return
        if (item.automatic) vm.deliveryActions.openRequest(item.groupId, item.topicId, message, item.title, Screen.GroupKnowledge)
        else vm.workspaceActions.locateMessage(item.groupId, SearchHitDto(item.topicId, messageId = message))
    }
    fun back(): Boolean {
        if (vm.state.screen != Screen.GroupKnowledge) return false
        ++seq
        vm.updateMemberState { it.copy(screen = it.knowledge.backScreen, knowledge = KnowledgeState()) }
        return true
    }
}
