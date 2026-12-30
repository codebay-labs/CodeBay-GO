package com.codebay.chat.core

object AvatarLogic {
    val palette: List<Long> = listOf(
        0x3370FFL, 0xE88B23L, 0x00B386L, 0x52C41AL, 0x7B61FFL, 0xE05252L, 0xE04F8AL,
    )

    val groupColors: List<Long> = listOf(
        0x3370FFL, 0xE88B23L, 0x00B386L, 0x7B61FFL, 0xE05252L, 0x52C41AL, 0xE04F8AL,
        0x1D5FD6L, 0x3370FFL, 0xE88B23L, 0x00B386L, 0x7B61FFL, 0xE05252L, 0x52C41AL,
        0xE04F8AL, 0x4E5969L,
    )

    val groupIcons: List<String> = listOf(
        "feishu-group", "feishu-group", "feishu-group", "feishu-group",
        "alert", "code", "sparkles", "shield-check", "feishu-group", "cpu", "workflow",
        "git-branch", "wrench", "list-checks", "bell", "terminal",
    )

    fun hash(seed: String): UInt {
        var hash = 2166136261u
        for (byte in seed.trim().toByteArray(Charsets.UTF_8)) {
            hash = (hash xor byte.toUByte().toUInt()) * 16777619u
        }
        return hash
    }

    fun paletteIndex(seed: String): Int = (hash(seed) % palette.size.toUInt()).toInt()

    fun paletteColor(index: Int): Long = palette[index.coerceIn(palette.indices)]

    fun portraitOrdinal(key: String): Int? {
        val match = Regex("^portrait:([1-9]|1[0-6])$").matchEntire(key) ?: return null
        return match.groupValues[1].toInt() - 1
    }

    fun photoBase64(key: String): String? {
        if (!Regex("^photo:[A-Za-z0-9+/]+=*$").matches(key)) return null
        return key.removePrefix("photo:")
    }

    fun groupPresetIndex(key: String): Int? {
        val match = Regex("^group:([1-9]|1[0-6])$").matchEntire(key) ?: return null
        return match.groupValues[1].toInt() - 1
    }

    data class GroupTextSpec(val solid: Boolean, val colorKey: Int)

    fun groupTextSpec(key: String): GroupTextSpec? {
        val match = Regex("^text:(ring|solid):([0-6])$").matchEntire(key) ?: return null
        return GroupTextSpec(match.groupValues[1] == "solid", match.groupValues[2].toInt())
    }

    fun groupLabel(name: String): Pair<String, String> {
        val cleaned = name.trim().replace(Regex("^#?【?\\[?"), "").replace(" ", "")
        val chars = cleaned.codePoints().toArray().map { String(Character.toChars(it)) }
        val first = chars.take(2).joinToString("")
        val second = chars.drop(2).take(4).joinToString("")
        // The second line only exists when there are more than two characters.
        return if (chars.size > 2) first to second else first to ""
    }

    fun agentIconName(agentKind: String): String {
        val icon = agentKind.removePrefix("custom:").lowercase()
            .filter { it.isLetterOrDigit() }
        return when (icon) {
            "claude", "claudecode", "claudecodecli" -> "claudecode"
            "agy", "antigravity" -> "antigravity"
            "opencode", "opencodecli" -> "opencode"
            "deepseek" -> "deepseek"
            "codex", "codexcli" -> "codex"
            "omp" -> "omp"
            else -> icon
        }
    }
}
