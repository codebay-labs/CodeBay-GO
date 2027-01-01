package com.codebay.chat.core

import com.codebay.chat.HttpFailure
import java.io.ByteArrayOutputStream
import java.security.MessageDigest
import java.util.Base64
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

internal const val DELIVERABLE_MAX_BYTES = 16 * 1024 * 1024
internal fun sha256(bytes: ByteArray): String = MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { "%02x".format(it) }
internal fun validDigest(value: String) = value.matches(Regex("[0-9a-f]{64}"))

data class DeliveryChange(val path: String, val operation: String, val added: Long, val removed: Long, val before: String, val after: String, val patch: String, val attribution: String, val beforeSourceOnly: Boolean = false, val afterSourceOnly: Boolean = false, val patchSourceOnly: Boolean = false, val beforeSize: Long = 0, val afterSize: Long = 0, val patchSize: Long = 0)
data class DeliveryArtifact(val id: Long, val version: Int, val name: String, val mime: String, val size: Long, val digest: String, val kind: String = "", val sourceOnly: Boolean = false, val sourceNode: Long = 0)
data class DeliveryPendingNote(val kind: String, val text: String, val source: Long)
data class DeliveryRuntimeMember(val memberId: String, val name: String, val state: String, val messageId: Long, val queueId: String, val host: String, val agentKind: String)
data class DeliveryTest(val name: String, val status: String, val output: String)
data class DeliveryItem(
    val id: String, val groupId: String, val topicId: String, val messageId: Long, val memberId: String,
    val author: String, val node: String, val workdir: String, val kind: String, val title: String, val summary: String,
    val status: String, val createdAt: Long, val version: Long, val changes: List<DeliveryChange>,
    val artifacts: List<DeliveryArtifact>, val tests: List<DeliveryTest>, val syncState: String, val coverage: String, val resultIds: List<String> = emptyList(), val sourceNode: Long = 0, val replicaCount: Long = 0, val host: String = "", val agentKind: String = "",
    val requestMessageId: Long = 0, val stageId: String = "", val turnCount: Long = 0, val contributors: List<String> = emptyList(), val hosts: List<String> = emptyList(), val fileCount: Long = 0, val artifactCount: Long = 0, val testCount: Long = 0,
    val requestExcerpt: String = "", val requestText: String = "", val requestTextTruncated: Boolean = false, val initiator: String = "", val assignees: List<String> = emptyList(), val verifiers: List<String> = emptyList(), val verdict: String = "", val taskStatus: String = "", val latestMessageId: Long = 0, val taskResult: String = "", val replyCount: Long = 0, val auditCount: Long = 0, val runtimeMembers: List<DeliveryRuntimeMember> = emptyList(), val pendingNotes: List<DeliveryPendingNote> = emptyList(),
)
data class DeliveryPage(val items: List<DeliveryItem>, val nextBefore: Long, val nextId: String = "")
data class DeliveryPreview(val item: DeliveryItem, val name: String, val mime: String, val hash: String, val artifact: DeliveryArtifact? = null, val kind: String = "text", val loading: Boolean = true, val error: String = "", val bytes: ByteArray? = null, val sourceOnly: Boolean = false, val sourceNode: Long = 0)
data class DeliveryState(val groupId: String = "", val topicId: String = "", val title: String = "", val returnScreen: Screen = Screen.Home,
    val items: List<DeliveryItem> = emptyList(), val nextBefore: Long = 0, val nextId: String = "", val loading: Boolean = false, val error: String = "", val selected: DeliveryItem? = null,
    val authorFilter: String = "", val nodeFilter: String = "", val statusFilter: String = "", val preview: DeliveryPreview? = null, val creatingMilestone: Boolean = false,
    val parentStage: DeliveryItem? = null, val stageItems: List<DeliveryItem> = emptyList(), val stageNextBefore: Long = 0, val stageNextId: String = "",
    val stageLoading: Boolean = false, val stageError: String = "", val uploading: Boolean = false, val messageId: Long = 0, val previewReturn: Screen = Screen.DeliverableDetail, val preferStage: Boolean = false) {
    fun visibleItems() = items.filter { (authorFilter.isEmpty() || it.author == authorFilter || authorFilter in it.contributors) && (nodeFilter.isEmpty() || it.node == nodeFilter || nodeFilter in it.hosts) && (statusFilter.isEmpty() || it.status == statusFilter) }
}

internal object DeliveryParsing {
    private fun JValue.Obj.s(key: String) = optString(key).orEmpty()
    private fun JValue.Obj.scalar(key: String) = optString(key) ?: (get(key) as? JValue.Num)?.raw.orEmpty()
    private fun JValue.Obj.rows(key: String) = (get(key) as? JValue.Arr)?.objs().orEmpty()
    fun page(value: JValue, group: String, topic: String): DeliveryPage {
        val root = value as JValue.Obj
        val items = root.rows("items").map { row ->
            val id = row.string("id"); val gid = row.string("channel_id"); val tid = row.string("topic_id")
            require(id.isNotBlank() && gid == group && (topic.isEmpty() || topic == tid))
            DeliveryItem(id, gid, tid, row.optLong("message_id"), row.s("member_id"), row.s("author"), row.scalar("node"), row.s("workdir"), row.s("kind"), row.s("title"), row.s("summary"), row.s("status"), row.optLong("created_at"), row.optLong("version", 1),
                row.rows("changes").map { c -> DeliveryChange(c.string("path"), c.s("operation"), c.optLong("added"), c.optLong("removed"), c.s("before_blob"), c.s("after_blob"), c.s("patch_blob"), c.s("attribution"), c.optBool("before_source_only"), c.optBool("after_source_only"), c.optBool("patch_source_only"), c.optLong("before_size"), c.optLong("after_size"), c.optLong("patch_size")) },
                row.rows("artifacts").map { a -> DeliveryArtifact(a.scalar("id").toLong(), a.optLong("version", 1).toInt(), a.string("name"), a.s("mime"), a.optLong("size"), a.s("digest"), a.s("kind"), a.optBool("source_only"), a.optLong("source_node")) },
                row.rows("tests").map { t -> DeliveryTest(t.s("name"), t.s("status"), t.s("output")) }, row.s("sync_state"), row.s("coverage"), (row.get("result_ids") as? JValue.Arr)?.strings().orEmpty(), row.optLong("source_node"), row.optLong("replica_count"), row.s("host"), row.s("agent_kind"), row.optLong("request_message_id"), row.s("stage_id"), row.optLong("turn_count"), (row.get("contributors") as? JValue.Arr)?.items?.mapNotNull { (it as? JValue.Str)?.value }.orEmpty(), (row.get("hosts") as? JValue.Arr)?.items?.mapNotNull { (it as? JValue.Str)?.value }.orEmpty(), row.optLong("file_count"), row.optLong("artifact_count"), row.optLong("test_count"), row.s("request_excerpt"), row.s("request_text"), row.optBool("request_text_truncated"), row.s("initiator"), (row.get("assignees") as? JValue.Arr)?.strings().orEmpty(), (row.get("verifiers") as? JValue.Arr)?.strings().orEmpty(), row.s("verdict"), row.s("task_status"), row.optLong("latest_message_id"), row.s("task_result"), row.optLong("reply_count"), row.optLong("audit_count"), row.rows("runtime_members").map { m -> DeliveryRuntimeMember(m.s("member_id"), m.s("name"), m.s("state"), m.optLong("message_id"), m.s("queue_id"), m.s("host"), m.s("agent_kind")) }, row.rows("pending_notes").map { n -> DeliveryPendingNote(n.s("kind"), n.s("text"), n.optLong("source")) })
        }
        require(items.size <= 100 && items.map { it.id to it.version }.distinct().size == items.size)
        return DeliveryPage(items, root.optLong("next_before").also { require(it >= 0) }, root.s("next_id"))
    }
}

internal class DeliveryRepository(private val call: suspend (String, Map<String, Any?>) -> JValue) {
    suspend fun list(group: String, topic: String, before: Long = 0, beforeId: String = "", stageId: String = "", messageId: Long = 0, view: String = ""): DeliveryPage = DeliveryParsing.page(call("deliverables", buildMap {
        put("group_id", group); if (topic.isNotEmpty()) put("topic_id", topic); if (stageId.isNotBlank()) put("stage_id", stageId); if (messageId > 0) put("message_id", messageId); if (view.isNotBlank()) put("view", view); if (before > 0) { put("before", before); if (beforeId.isNotEmpty()) put("before_id", beforeId) }; put("limit", 30)
    }), group, topic)

    suspend fun milestone(group: String, topic: String, title: String, summary: String, ids: List<String>): DeliveryItem {
        require(group.isNotBlank() && topic.isNotBlank() && title.isNotBlank() && ids.isNotEmpty() && ids.size <= 100)
        val result = call("deliverable_milestone", mapOf("group_id" to group, "topic_id" to topic, "title" to title, "summary" to summary, "result_ids" to ids))
        return DeliveryParsing.page(JValue.Obj(listOf("items" to JValue.Arr(listOf(result)))), group, topic).items.single()
    }

    private suspend fun readChunks(action: String, args: Map<String, Any?>, hash: String): ByteArray {
        require(validDigest(hash))
        val sink = ByteArrayOutputStream(); var total = -1L
        while (true) {
            val offset = sink.size()
            val row = call(action, args + mapOf("hash" to hash, "offset" to offset, "limit" to 128 * 1024)) as JValue.Obj
            require(row.string("hash") == hash && row.long("offset") == offset.toLong())
            val size = row.long("size"); require(size in 0L..DELIVERABLE_MAX_BYTES.toLong() && (total < 0 || total == size)); total = size
            val data = Base64.getDecoder().decode(row.optString("data") ?: ""); require(data.size <= 128 * 1024 && offset + data.size <= size)
            sink.write(data); require(row.long("next_offset") == sink.size().toLong())
            if (row.bool("done")) { require(sink.size().toLong() == size); break }
            require(data.isNotEmpty() && sink.size() < size)
        }
        return sink.toByteArray().also { require(sha256(it) == hash) }
    }
    suspend fun blob(item: DeliveryItem, hash: String, sourceOnly: Boolean = false, sourceNode: Long = item.sourceNode): ByteArray = readChunks("deliverable_blob", buildMap {
        put("group_id", item.groupId); put("topic_id", item.topicId); put("deliverable_id", item.id)
        if (sourceOnly && sourceNode > 0) put("_origin_node", sourceNode)
    }, hash)

    suspend fun artifact(item: DeliveryItem, artifact: DeliveryArtifact): ByteArray {
        require(artifact.id > 0 && artifact.version > 0 && validDigest(artifact.digest) && artifact.size in 0L..DELIVERABLE_MAX_BYTES.toLong())
        val result = readChunks("deliverable_artifact_blob", buildMap {
            put("group_id", item.groupId); put("topic_id", item.topicId); put("id", artifact.id); put("version", artifact.version)
            val origin = artifact.sourceNode.takeIf { it > 0 } ?: item.sourceNode
            if (artifact.sourceOnly && origin > 0) put("_origin_node", origin)
        }, artifact.digest)
        return result.also { require(it.size.toLong() == artifact.size) }
    }

}

class DeliveryController(private val vm: ChatViewModel) {
    private val repo = DeliveryRepository { action, args -> vm.callMemberRaw(action, args) }
    private val uploadRepo = WorkspaceManageRepository { action, args -> vm.callMemberRaw(action, args) }
    private var sequence = 0L
    private val current get() = vm.state.delivery
    private fun update(transform: (DeliveryState) -> DeliveryState) = vm.updateMemberState { it.copy(delivery = transform(it.delivery)) }
    fun open(groupId: String, topicId: String, title: String, back: Screen = vm.state.screen) {
        if (vm.guardMemberUnauthorized() || groupId.isBlank()) return
        ++sequence
        vm.updateMemberState { it.copy(screen = Screen.Deliverables, overlay = Overlay.None, delivery = DeliveryState(groupId, topicId, title, back)) }
        refresh()
    }
    fun openRequest(groupId: String, topicId: String, messageId: Long, title: String, back: Screen = vm.state.screen) {
        if (vm.guardMemberUnauthorized() || groupId.isBlank() || topicId.isBlank() || messageId <= 0L) return
        vm.runtimeActions.closeSheet()
        ++sequence
        vm.updateMemberState { it.copy(screen = Screen.Deliverables, overlay = Overlay.None, delivery = DeliveryState(groupId, topicId, title, back, messageId = messageId, preferStage = true)) }
        refresh()
    }
    fun openQueuedRequest(groupId: String, topicId: String, memberId: String, queueId: String, title: String, back: Screen = vm.state.screen) {
        if (vm.guardMemberUnauthorized() || listOf(groupId, topicId, memberId, queueId).any(String::isBlank)) return
        vm.runtimeActions.closeSheet()
        val seq = ++sequence
        val epoch = vm.currentMemberGeneration()
        vm.updateMemberState { it.copy(screen = Screen.Deliverables, overlay = Overlay.None, delivery = DeliveryState(groupId, topicId, title, back, loading = true, preferStage = true)) }
        vm.launchMember {
            try {
                var before = 0L
                var beforeId = ""
                // Queue IDs are opaque. Match an authoritative stage member, never a title/time heuristic.
                repeat(12) {
                    val page = repo.list(groupId, topicId, before, beforeId)
                    if (seq != sequence || epoch != vm.currentMemberGeneration()) return@launchMember
                    val stage = page.items.firstOrNull { row -> row.kind == "stage" && row.runtimeMembers.any { it.memberId == memberId && it.queueId == queueId && it.state == "queued" } }
                    if (stage != null) {
                        update { it.copy(items = listOf(stage), messageId = stage.requestMessageId, loading = false) }
                        detail(stage)
                        return@launchMember
                    }
                    if (page.nextBefore <= 0 || (page.nextBefore == before && page.nextId == beforeId)) {
                        update { it.copy(loading = false, error = Loc.t("该排队任务暂无对应成果阶段", "No linked result stage for this queued task")) }
                        return@launchMember
                    }
                    before = page.nextBefore
                    beforeId = page.nextId
                }
                update { it.copy(loading = false, error = Loc.t("尚未找到对应需求阶段，请从成果列表打开", "Linked stage not found; open Deliverables")) }
            } catch (err: CancellationException) { throw err }
            catch (err: Exception) {
                if (seq != sequence || epoch != vm.currentMemberGeneration()) return@launchMember
                if (err is HttpFailure && err.status == 401) vm.onMemberUnauthorized()
                else update { it.copy(loading = false, error = Loc.t("定位任务成果失败，请重试", "Could not locate task results")) }
            }
        }
    }
    fun locateOriginal(item: DeliveryItem, messageId: Long = item.requestMessageId.takeIf { it > 0 } ?: item.messageId) {
        if (messageId <= 0L) return
        vm.workspaceActions.locateMessage(item.groupId, SearchHitDto(item.topicId, messageId = messageId))
    }
    fun openMessage(groupId: String, topicId: String, messageId: Long, title: String, back: Screen = vm.state.screen) {
        if (vm.guardMemberUnauthorized() || groupId.isBlank() || topicId.isBlank() || messageId <= 0) return
        ++sequence
        vm.updateMemberState { it.copy(screen = Screen.Deliverables, overlay = Overlay.None, delivery = DeliveryState(groupId, topicId, title, back, messageId = messageId)) }
        refresh()
    }
    fun refresh(more: Boolean = false, keepExisting: Boolean = false) {
        val old = current
        if (old.groupId.isEmpty() || old.creatingMilestone || old.uploading || old.loading || (more && old.nextBefore == 0L)) return
        val epoch = vm.currentMemberGeneration(); val seq = ++sequence
        update { it.copy(loading = true, error = "") }
        vm.launchMember {
            try {
                val data = repo.list(old.groupId, old.topicId, if (more) old.nextBefore else 0, if (more) old.nextId else "", messageId = old.messageId)
                if (seq != sequence || epoch != vm.currentMemberGeneration()) return@launchMember
                val combined = (when { more -> old.items + data.items; keepExisting && old.items.size > data.items.size -> data.items + old.items; else -> data.items }).groupBy { it.id }.values.map { group -> group.maxBy { it.version } }
                update { it.copy(items = combined, nextBefore = if (more && old.nextBefore == data.nextBefore && old.nextId == data.nextId) 0 else if (keepExisting && old.items.size > data.items.size) old.nextBefore else data.nextBefore, nextId = if (keepExisting && old.items.size > data.items.size) old.nextId else data.nextId, loading = false) }
                if (!more && old.messageId > 0 && combined.isNotEmpty()) {
                    val stageMatch = combined.firstOrNull { it.kind == "stage" && it.requestMessageId == old.messageId }
                    if (stageMatch != null) { detail(stageMatch); return@launchMember }
                    if (old.preferStage) {
                        val roots = combined.map { it.requestMessageId }.filter { it > 0L }.distinct()
                        if (roots.size == 1) {
                            val stage = repo.list(old.groupId, old.topicId, messageId = roots.single()).items.firstOrNull { it.kind == "stage" && it.requestMessageId == roots.single() }
                            if (seq != sequence || epoch != vm.currentMemberGeneration()) return@launchMember
                            if (stage != null) { detail(stage); return@launchMember }
                        }
                    }
                    if (combined.size != 1) return@launchMember
                    val exact = combined.single()
                    if (exact.kind == "stage") detail(exact)
                    else if (exact.artifacts.size == 1 && exact.changes.isEmpty()) {
                        vm.updateMemberState { it.copy(delivery = it.delivery.copy(selected = exact)) }
                        openArtifact(exact, exact.artifacts.single(), old.returnScreen)
                    } else detail(exact)
                }
            } catch (err: CancellationException) { throw err }
            catch (err: Exception) {
                if (seq != sequence || epoch != vm.currentMemberGeneration()) return@launchMember
                if (err is HttpFailure && err.status == 401) vm.onMemberUnauthorized()
                else update { it.copy(loading = false, error = Loc.t("暂时无法获取成果，保留已加载内容", "Deliverables unavailable. Previously loaded items retained.")) }
            }
        }
    }
    fun createMilestone(title: String, summary: String, ids: List<String>) {
        val old = current
        if (old.creatingMilestone || old.topicId.isBlank() || title.isBlank() || ids.isEmpty() || ids.any { id -> old.items.none { it.id == id && it.topicId == old.topicId } }) return
        val epoch = vm.currentMemberGeneration(); val seq = ++sequence
        update { it.copy(creatingMilestone = true, error = "") }
        vm.launchMember {
            try {
                val created = repo.milestone(old.groupId, old.topicId, title.trim(), summary.trim(), ids)
                if (epoch != vm.currentMemberGeneration() || seq != sequence) return@launchMember
                update { it.copy(items = (listOf(created) + it.items).distinctBy { item -> item.id to item.version }, creatingMilestone = false) }
            } catch (err: CancellationException) { throw err }
            catch (err: Exception) {
                if (epoch != vm.currentMemberGeneration() || seq != sequence) return@launchMember
                if (err is HttpFailure && err.status == 401) vm.onMemberUnauthorized()
                else update { it.copy(creatingMilestone = false, error = Loc.t("创建结果未确认，请先刷新成果列表", "Creation unconfirmed. Refresh the list before retrying.")) }
            }
        }
    }
    fun filter(author: String = current.authorFilter, node: String = current.nodeFilter, status: String = current.statusFilter) = update { it.copy(authorFilter = author, nodeFilter = node, statusFilter = status) }
    fun detail(item: DeliveryItem) {
        if (current.creatingMilestone || current.uploading) return
        ++sequence
        if (item.kind == "stage") {
            vm.updateMemberState { it.copy(screen = Screen.DeliverableDetail, delivery = it.delivery.copy(selected = item, parentStage = item, stageItems = emptyList(), stageNextBefore = 0, stageNextId = "", stageLoading = false, stageError = "", loading = false)) }
            refreshStage()
            vm.runtimeActions.refresh(item.groupId, item.topicId, silent = true)
        } else vm.updateMemberState { it.copy(screen = Screen.DeliverableDetail, delivery = it.delivery.copy(selected = item, loading = false)) }
    }
    fun refreshStage(more: Boolean = false, keepExisting: Boolean = false) {
        val old = current; val stage = old.parentStage ?: return
        if (old.stageLoading || (more && old.stageNextBefore == 0L) || stage.stageId.isBlank()) return
        val seq = ++sequence; val epoch = vm.currentMemberGeneration()
        update { it.copy(stageLoading = true, stageError = "") }
        vm.launchMember {
            try {
                // Read the aggregate first. If completion arrives between requests, the next poll
                // still sees streaming rather than displaying a completed header over older turns.
                val header = if (!more && stage.requestMessageId > 0) repo.list(stage.groupId, stage.topicId, messageId = stage.requestMessageId).items.firstOrNull { it.kind == "stage" && it.stageId == stage.stageId } ?: stage else stage
                if (seq != sequence || epoch != vm.currentMemberGeneration()) return@launchMember
                val page = repo.list(stage.groupId, stage.topicId, if (more) old.stageNextBefore else 0, if (more) old.stageNextId else "", stageId = stage.stageId)
                require(page.items.none { it.kind == "stage" || (it.stageId.isNotEmpty() && it.stageId != stage.stageId) })
                if (seq != sequence || epoch != vm.currentMemberGeneration()) return@launchMember
                update { d ->
                    val rows = when { more -> old.stageItems + page.items; keepExisting -> page.items + old.stageItems; else -> page.items }
                    d.copy(selected = if (d.selected?.id == stage.id) header else d.selected, parentStage = header,
                        items = d.items.map { if (it.id == stage.id) header else it }, stageItems = rows.groupBy { row -> row.id }.values.map { group -> group.maxBy { row -> row.version } }.sortedWith(compareBy<DeliveryItem> { it.createdAt }.thenBy { it.id }),
                        stageNextBefore = if (more && page.nextBefore == old.stageNextBefore && page.nextId == old.stageNextId) 0 else if (keepExisting && old.stageItems.size > page.items.size) old.stageNextBefore else page.nextBefore,
                        stageNextId = if (keepExisting && old.stageItems.size > page.items.size) old.stageNextId else page.nextId, stageLoading = false)
                }
            } catch (cancelled: CancellationException) { throw cancelled }
            catch (err: Exception) {
                if (seq != sequence || epoch != vm.currentMemberGeneration()) return@launchMember
                if (err is HttpFailure && err.status == 401) vm.onMemberUnauthorized()
                else update { it.copy(stageLoading = false, stageError = Loc.t("阶段明细暂不可用，请刷新", "Stage details unavailable. Refresh to retry.")) }
            }
        }
    }
    fun poll() {
        val d = current
        when (vm.state.screen) {
            Screen.Deliverables -> if (!d.loading && !d.uploading && !d.preferStage && d.messageId == 0L) refresh(keepExisting = true)
            Screen.DeliverableDetail -> if (d.selected?.kind == "stage" && d.parentStage?.status in setOf("streaming", "running", "pending", "in_progress", "queued")) refreshStage(keepExisting = true)
            else -> Unit
        }
    }
    fun uploadTopicId(): String = current.topicId.ifBlank { vm.state.routes["group:${current.groupId}"]?.topicId.orEmpty() }
    fun uploadArtifact(name: String, bytes: ByteArray) {
        val old = current; val topic = uploadTopicId()
        if (old.uploading || old.groupId.isBlank() || topic.isBlank() || old.messageId > 0) return
        if (!WorkspaceConstants.isValidArtifactName(name) || bytes.isEmpty() || bytes.size > WorkspaceConstants.MAX_UPLOAD_BYTES) { vm.notify(Loc.t("文件名称无效或超过大小限制", "Invalid filename or size")); return }
        val epoch = vm.currentMemberGeneration(); val seq = ++sequence
        update { it.copy(uploading = true, error = "") }
        vm.launchMember {
            try {
                uploadRepo.uploadArtifact(old.groupId, topic, name, bytes)
                if (seq != sequence || epoch != vm.currentMemberGeneration()) return@launchMember
                update { it.copy(uploading = false) }; vm.notify(Loc.t("共享文件已添加到成果中心", "Shared file added to deliverables")); refresh()
            } catch (cancelled: CancellationException) { throw cancelled }
            catch (err: Exception) {
                if (seq != sequence || epoch != vm.currentMemberGeneration()) return@launchMember
                if (err is HttpFailure && err.status == 401) vm.onMemberUnauthorized()
                else update { it.copy(uploading = false, error = if (err is HttpFailure && err.status == 403) Loc.t("当前会话禁止共享文件或无权限", "Sharing disabled or permission denied") else Loc.t("共享结果未确认，请先刷新成果列表", "Share unconfirmed. Refresh before retrying.")) }
            }
        }
    }
    fun openChange(item: DeliveryItem, change: DeliveryChange, kind: String = "patch") {
        val hash = when (kind) { "before" -> change.before; "after" -> change.after; else -> change.patch }
        if (!validDigest(hash)) { vm.notify(Loc.t("该版本内容尚未同步", "This version has not synced")); return }
        val sourceOnly = when (kind) { "before" -> change.beforeSourceOnly; "after" -> change.afterSourceOnly; else -> change.patchSourceOnly }
        load(DeliveryPreview(item, change.path, "text/plain", hash, kind = kind, sourceOnly = sourceOnly, sourceNode = item.sourceNode))
    }
    internal fun openKnowledgeArtifact(item: KnowledgeItem, artifact: KnowledgeArtifact) {
        val scope = vm.state.knowledge.groupId
        if (vm.state.screen != Screen.GroupKnowledge || scope.isBlank() || item.groupId != scope || item.artifact != artifact || artifact.topicId != item.topicId || artifact.id <= 0 || artifact.version <= 0 || !validDigest(artifact.digest)) return
        val deliveryArtifact = DeliveryArtifact(artifact.id, artifact.version, artifact.name, artifact.mime, artifact.size, artifact.digest, artifact.kind, artifact.sourceOnly, artifact.sourceNode)
        val source = DeliveryItem("knowledge:${item.id}", scope, artifact.topicId, artifact.messageId, "", item.createdBy, "", "", "artifact", item.title, item.content, "published", 0, artifact.version.toLong(), emptyList(), listOf(deliveryArtifact), emptyList(), if (artifact.sourceOnly) "source_only" else "available", "knowledge", sourceNode = artifact.sourceNode)
        vm.updateMemberState { it.copy(delivery = DeliveryState(scope, artifact.topicId, item.title, Screen.GroupKnowledge, selected = source)) }
        openArtifact(source, deliveryArtifact, Screen.GroupKnowledge)
    }
    fun openArtifact(item: DeliveryItem, artifact: DeliveryArtifact, back: Screen = Screen.DeliverableDetail) = load(DeliveryPreview(item, artifact.name, artifact.mime, artifact.digest, artifact, "artifact", sourceOnly = artifact.sourceOnly, sourceNode = artifact.sourceNode.takeIf { it > 0 } ?: item.sourceNode), back)
    fun retryPreview() { current.preview?.let { load(it.copy(loading = true, error = "", bytes = null), current.previewReturn) } }
    private fun load(request: DeliveryPreview, back: Screen = Screen.DeliverableDetail) {
        val epoch = vm.currentMemberGeneration(); val seq = ++sequence
        vm.updateMemberState { it.copy(screen = Screen.DeliverablePreview, delivery = it.delivery.copy(preview = request, previewReturn = back)) }
        vm.launchMember {
            try {
                val bytes = withContext(Dispatchers.IO) { if (request.artifact != null) repo.artifact(request.item, request.artifact) else repo.blob(request.item, request.hash, request.sourceOnly, request.sourceNode) }
                if (seq != sequence || epoch != vm.currentMemberGeneration()) return@launchMember
                update { it.copy(preview = request.copy(loading = false, bytes = bytes)) }
            } catch (err: CancellationException) { throw err }
            catch (err: Exception) {
                if (seq != sequence || epoch != vm.currentMemberGeneration()) return@launchMember
                if (err is HttpFailure && err.status == 401) vm.onMemberUnauthorized()
                else update { it.copy(preview = request.copy(loading = false, error = if (err is OriginUnavailableException) Loc.t("来源节点离线或不可达，内容未自动复制", "Origin node unavailable. Content has not been copied.") else Loc.t("内容不可用、未同步或校验失败", "Content unavailable, not synced, or verification failed"))) }
            }
        }
    }
    fun back(): Boolean = when (vm.state.screen) {
        Screen.DeliverablePreview -> { ++sequence; vm.updateMemberState { val back = it.delivery.previewReturn; it.copy(screen = back, delivery = if (back == Screen.DeliverableDetail) it.delivery.copy(preview = null) else DeliveryState()) }; true }
        Screen.DeliverableDetail -> { ++sequence; vm.updateMemberState { val d = it.delivery; val parent = d.parentStage; if (parent != null && d.selected?.id != parent.id) it.copy(delivery = d.copy(selected = parent, stageLoading = false)) else if (d.messageId > 0) it.copy(screen = d.returnScreen, delivery = DeliveryState()) else it.copy(screen = Screen.Deliverables, delivery = d.copy(selected = null, parentStage = null, stageItems = emptyList(), stageLoading = false)) }; true }
        Screen.Deliverables -> { ++sequence; vm.updateMemberState { it.copy(screen = it.delivery.returnScreen, delivery = DeliveryState()) }; true }
        else -> false
    }
}
