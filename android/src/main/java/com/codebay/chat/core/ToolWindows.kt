package com.codebay.chat.core

// Tool windows only carry the newest tools plus an absolute sequence number in
// the full valid list. Helpers here keep identities stable across streaming
// refreshes, sliding windows, and older-page loads.
object ToolWindows {
    fun normalize(tools: List<ToolDto>): List<ToolDto> {
        if (tools.isEmpty()) return tools
        if (tools.all { it.seq >= 0 }) return tools
        return tools.mapIndexed { index, tool ->
            if (tool.seq >= 0) tool else tool.copy(seq = index)
        }
    }

    fun reconcile(existing: MessageDto, incoming: MessageDto): MessageDto {
        val incomingTools = normalize(incoming.tools)
        val existingTools = normalize(existing.tools)
        val total = maxOf(incoming.toolCount, existing.toolCount, incomingTools.size, existingTools.size)
        if (incomingTools.isEmpty()) {
            // A status-only or legacy refresh must not wipe locally loaded history.
            return incoming.copy(
                tools = existingTools,
                toolNames = if (existingTools.isNotEmpty()) existingTools.map { it.name } else incoming.toolNames,
                toolCount = total,
            )
        }
        val floor = incomingTools.minOf { it.seq }
        val bySeq = LinkedHashMap<Int, ToolDto>()
        existingTools.filter { it.seq < floor }.forEach { bySeq[it.seq] = it }
        incomingTools.forEach { bySeq[it.seq] = it }
        val merged = bySeq.values.sortedBy { it.seq }
        return incoming.copy(
            tools = merged,
            toolNames = merged.map { it.name },
            toolCount = maxOf(total, merged.size),
        )
    }

    fun mergeOlder(current: List<ToolDto>, older: List<ToolDto>): List<ToolDto> {
        val bySeq = LinkedHashMap<Int, ToolDto>()
        normalize(older).forEach { bySeq[it.seq] = it }
        normalize(current).forEach { bySeq[it.seq] = it }
        return bySeq.values.sortedBy { it.seq }
    }
}
