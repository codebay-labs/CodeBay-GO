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
                toolHistory = existing.toolHistory,
                toolWindowLoaded = existing.toolWindowLoaded && existingTools.lastOrNull()?.seq == total - 1,
            )
        }
        if (!incoming.toolWindowLoaded && existing.toolHistory) {
            // Names-only refreshes (cached/legacy metadata) cannot overwrite
            // actual history the reader explicitly fetched.
            return incoming.copy(
                tools = existingTools,
                toolNames = existingTools.map { it.name },
                toolCount = total,
                toolHistory = true,
                toolWindowLoaded = existing.toolWindowLoaded && existingTools.lastOrNull()?.seq == total - 1,
            )
        }
        // Fresh windows replace the default view so streaming refreshes stay
        // bounded to the newest page. Only history the user explicitly loaded
        // is carried forward; disconnected history stays available for paging.
        val merged = if (existing.toolHistory) {
            val bySeq = LinkedHashMap<Int, ToolDto>()
            existingTools.filter { it.seq < incomingTools.minOf { tool -> tool.seq } }.forEach { bySeq[it.seq] = it }
            incomingTools.forEach { bySeq[it.seq] = it }
            bySeq.values.sortedBy { it.seq }
        } else {
            incomingTools
        }
        return incoming.copy(
            tools = merged,
            toolNames = merged.map { it.name },
            toolCount = maxOf(total, merged.size),
            toolHistory = existing.toolHistory,
            toolWindowLoaded = incoming.toolWindowLoaded,
        )
    }

    // Null: no further data; zero: ask for the newest full page; positive:
    // fetch older calls before that absolute sequence (including any gaps).
    fun nextLoadCursor(message: MessageDto): Int? {
        val tools = normalize(message.tools)
        val total = maxOf(message.toolCount, tools.size)
        if (total <= 0) return null
        if (!message.toolWindowLoaded || tools.lastOrNull()?.seq != total - 1) return 0
        if (total <= tools.size) return null
        return loadCursor(tools).takeIf { it > 0 }
    }

    fun applyPage(message: MessageDto, page: MessageToolPageDto, latest: Boolean): MessageDto {
        // Do not let cache placeholders override the just-loaded full tools.
        val existing = if (message.toolWindowLoaded || message.toolHistory) normalize(message.tools) else emptyList()
        // mergeOlder prefers its first argument on duplicate sequence.
        val tools = if (latest && !message.toolWindowLoaded) mergeOlder(page.tools, existing)
            else mergeOlder(existing, page.tools)
        val total = maxOf(message.toolCount, page.total, tools.size)
        return message.copy(
            tools = tools,
            toolNames = tools.map { it.name },
            toolCount = total,
            toolHistory = true,
            toolWindowLoaded = tools.lastOrNull()?.seq == total - 1,
        )
    }

    fun mergeOlder(current: List<ToolDto>, older: List<ToolDto>): List<ToolDto> {
        val bySeq = LinkedHashMap<Int, ToolDto>()
        normalize(older).forEach { bySeq[it.seq] = it }
        normalize(current).forEach { bySeq[it.seq] = it }
        return bySeq.values.sortedBy { it.seq }
    }

    // loadCursor returns the lowest sequence number of the contiguous newest
    // run, so older pages can bridge any gap left by a window jump.
    fun loadCursor(tools: List<ToolDto>): Int {
        val seqs = normalize(tools).map { it.seq }.sorted()
        if (seqs.isEmpty()) return 0
        var start = seqs.last()
        for (i in seqs.size - 2 downTo 0) {
            if (seqs[i] != start - 1) break
            start = seqs[i]
        }
        return start
    }
}
