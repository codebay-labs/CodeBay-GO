package com.codebay.chat.core

/** Presentation-only projection. Neither streaming narration nor tool visibility
 * changes the original message used for copying results, history or delivery. */
object TurnPresentation {
    fun isRunning(message: MessageDto): Boolean =
        message.status in setOf("running", "streaming", "in_progress")

    fun visibleText(message: MessageDto): String {
        if (!isRunning(message)) return message.text
        if (message.text.isNotBlank()) return message.text
        if (message.progressText.isNotBlank()) return message.progressText
        // Older daemons attach public assistant narration to tools. Never
        // substitute a command, tool output, or a private reasoning field.
        return ToolWindows.normalize(message.tools).asReversed()
            .firstOrNull { it.phase.isNotBlank() && !isInputReceipt(it) }?.phase.orEmpty()
    }

    fun isInputReceipt(tool: ToolDto): Boolean =
        tool.kind == "channel_permission" || tool.kind == "channel_question"

    fun failedTools(message: MessageDto): List<ToolDto> = message.tools.filter {
        !isInputReceipt(it) && it.status.lowercase() in setOf("failed", "error")
    }

    fun failedToolCount(message: MessageDto): Int =
        message.toolIssueCount ?: failedTools(message).size

    // Newer servers project recent receipts independently of the ordinary
    // tool window. Never concatenate the two (the same receipt can be in both).
    fun inputReceipts(message: MessageDto): List<ToolDto> =
        message.inputReceipts ?: message.tools.filter(::isInputReceipt)

    fun inputReceiptCount(message: MessageDto): Int =
        maxOf(message.inputReceiptCount ?: 0, inputReceipts(message).size)
}
