package com.codebay.chat.core

import java.io.IOException

// Raised only before a send reaches any transport.
internal class OwnerUnavailable : IOException("execution node unavailable")

data class DeferredSend(
    val id: Long,
    val key: String,
    val route: Route,
    val text: String,
    val reply: Long,
    val created: Long,
    val claimed: Boolean = false,
) {
    fun encode() = mapOf(
        "id" to id, "key" to key, "group" to route.groupId, "topic" to route.topicId,
        "text" to text, "reply" to reply, "created" to created, "claimed" to claimed,
    )

    fun message() = MessageDto(
        id, kind = "user", text = text, status = if (claimed) "unconfirmed" else "deferred",
        triggerId = reply, createdAt = created,
    )

    companion object {
        fun decode(obj: JValue.Obj) = DeferredSend(
            obj.long("id"), obj.string("key"), Route(obj.string("group"), obj.string("topic")),
            obj.string("text"), obj.long("reply"), obj.long("created"), obj.bool("claimed"),
        )
    }
}

// The encrypted pairing and deferred sends share a single atomic commit.
// Claim before dispatch. A process crash after dispatch must not replay a send.
internal class MeshOutbox(private val sessions: SessionStore, private val session: SavedSession) {
    @Volatile var entries = session.outbox
        private set

    private fun replace(next: List<DeferredSend>): Boolean = synchronized(sessions) {
        val current = sessions.load() ?: return false
        if (current.workspace != session.workspace || current.token != session.token || current.outbox != entries) return false
        if (!sessions.saveSession(current.copy(outbox = next))) return false
        entries = next
        true
    }

    fun enqueue(item: DeferredSend): Boolean =
        entries.size < 32 && entries.none { it.id == item.id } && replace(entries + item)

    fun claim(item: DeferredSend): Boolean =
        !item.claimed && item in entries && replace(entries.map { if (it == item) item.copy(claimed = true) else it })

    fun release(item: DeferredSend): Boolean =
        !item.claimed && item.copy(claimed = true) in entries &&
            replace(entries.map { if (it.id == item.id) item else it })

    fun remove(item: DeferredSend): Boolean =
        item.copy(claimed = true) in entries && replace(entries.filterNot { it.id == item.id })
}
