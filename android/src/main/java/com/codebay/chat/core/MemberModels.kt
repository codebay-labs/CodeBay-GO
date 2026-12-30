package com.codebay.chat.core

data class MemberDetailDto(
    val id: String,
    val groupId: String,
    val groupName: String = "",
    val groupKind: String = "group",
    val profileId: String = "",
    val profileOverrides: Set<String> = emptySet(),
    val avatar: String = "",
    val handle: String = "",
    val name: String = "",
    val agentKind: String = "",
    val model: String = "",
    val thoughtLevel: String = "",
    val permissionMode: String = "",
    val kind: String = "exec",
    val roleKind: String = "",
    val remote: String = "",
    val workDir: String = "",
    val role: String = "",
    val persona: String = "",
    val skillMode: String = "auto",
    val skills: List<String> = emptyList(),
    val autoApprove: Boolean = false,
    val compactPercent: Int = 0,
    val billionContext: Boolean = false,
    val enabled: Boolean = true,
    val configVersion: Int = 0,
    val createdAt: Long = 0L,
    val updatedAt: Long = 0L,
) {
    fun label(): String = MemberConstants.memberDisplayName(name, handle, id)
    fun isDm(): Boolean = groupKind.equals("dm", ignoreCase = true)
}

data class ProfileDto(
    val id: String,
    val handle: String = "",
    val name: String = "",
    val avatar: String = "",
    val agentKind: String = "",
    val model: String = "",
    val thoughtLevel: String = "",
    val permissionMode: String = "",
    val kind: String = "exec",
    val roleKind: String = "",
    val remote: String = "",
    val workDir: String = "",
    val role: String = "",
    val persona: String = "",
    val skillMode: String = "auto",
    val skills: List<String> = emptyList(),
    val autoApprove: Boolean = false,
    val compactPercent: Int = 0,
    val billionContext: Boolean = false,
    val createdAt: Long = 0L,
    val updatedAt: Long = 0L,
)

data class MemberWriteResultDto(
    val member: MemberDetailDto,
    val endpointChanged: Boolean = false,
)

data class ProfileSyncResultDto(
    val profile: ProfileDto,
    val count: Int = 0,
)

data class ProfilePromoteResultDto(
    val profile: ProfileDto,
    val member: MemberDetailDto,
)

data class WorkspaceOptionDto(
    val id: String,
    val name: String,
    val path: String,
    val remote: String = "",
)

data class HostOptionDto(
    val host: String,
    val connected: Boolean = false,
    val reconnecting: Boolean = false,
    val error: String = "",
)

data class EngineOptionDto(
    val kind: String,
    val name: String,
    val installed: Boolean = false,
)

data class BiliOptionStatusDto(
    val contextEngine: String = "",
    val nodeInstalled: Boolean = false,
    val biliInstalled: Boolean = false,
    val ready: Boolean = false,
    val running: Boolean = false,
    val effectiveReady: Boolean = false,
    val unknown: Boolean = false,
)

data class ChoiceOptionDto(
    val value: String,
    val name: String,
    val description: String = "",
    val group: String = "",
)

data class SkillOptionDto(
    val name: String,
    val description: String = "",
    val scope: String = "",
)

data class MemberOptionsDto(
    val remote: String = "",
    val agentKind: String = "",
    val workDir: String = "",
    val workspaces: List<WorkspaceOptionDto> = emptyList(),
    val hosts: List<HostOptionDto> = emptyList(),
    val engines: List<EngineOptionDto> = emptyList(),
    val enginesCached: Boolean = false,
    val bili: BiliOptionStatusDto = BiliOptionStatusDto(),
    val models: List<ChoiceOptionDto> = emptyList(),
    val thoughts: List<ChoiceOptionDto> = emptyList(),
    val modelThoughts: Map<String, List<ChoiceOptionDto>> = emptyMap(),
    val modes: List<ChoiceOptionDto> = emptyList(),
    val currentMode: String = "",
    val skills: List<SkillOptionDto> = emptyList(),
    val catalogAt: Long = 0L,
    val cached: Boolean = false,
    val refreshed: Boolean = false,
    val refreshError: String = "",
)

enum class MemberEditorMode {
    AddMember,
    EditMember,
    CreateProfile,
    EditProfile;

    val isProfileOnly: Boolean get() = this == CreateProfile || this == EditProfile
    val isEditing: Boolean get() = this == EditMember || this == EditProfile
}

enum class MemberEditorTab {
    Environment,
    Identity,
    Duties,
}

enum class SyncConfirmAction {
    OverwriteLinked,
    PushProfile,
    FollowProfile,
}

data class SyncConfirmOverrideRow(
    val member: String,
    val fields: List<String>,
)

data class SyncConfirmPreview(
    val action: SyncConfirmAction,
    val profileName: String = "",
    val linkedCount: Int = 0,
    val otherCount: Int = 0,
    val changedFields: List<String> = emptyList(),
    val ownOverrides: List<String> = emptyList(),
    val overrides: List<SyncConfirmOverrideRow> = emptyList(),
    val otherOverrides: List<SyncConfirmOverrideRow> = emptyList(),
)

data class MemberDraft(
    val mode: MemberEditorMode = MemberEditorMode.AddMember,
    val returnScreen: Screen = Screen.Contacts,
    val groupId: String = "",
    val memberId: String = "",
    val profileId: String = "",
    val originalHandle: String = "",
    val originalRemote: String = "",
    val originalBillionContext: Boolean = false,
    val isDmMember: Boolean = false,
    val name: String = "",
    val avatar: String = "",
    val agentKind: String = "claudeCode",
    val model: String = "",
    val thoughtLevel: String = "",
    val permissionMode: String = "",
    val kind: String = "exec",
    val roleKind: String = "",
    val customRoleInput: String = "",
    val remote: String = "",
    val workDir: String = "",
    val role: String = "",
    val persona: String = "",
    val skillMode: String = "auto",
    val skills: List<String> = emptyList(),
    val autoApprove: Boolean = false,
    val compactPercent: Int = 0,
    val billionContext: Boolean = false,
    val enabled: Boolean = true,
    val overrides: Set<String> = emptySet(),
    val tab: MemberEditorTab = MemberEditorTab.Environment,
    val reuseNotice: String = "",
    val error: String = "",
    val advancedOpen: Boolean = false,
    val saving: Boolean = false,
    val loadingAvatar: Boolean = false,
    val dirty: Boolean = false,
) {
    companion object {
        fun fromProfile(profile: ProfileDto, mode: MemberEditorMode, returnScreen: Screen): MemberDraft =
            MemberDraft(
                mode = mode,
                returnScreen = returnScreen,
                profileId = profile.id,
                originalHandle = profile.handle,
                originalRemote = profile.remote,
                originalBillionContext = profile.billionContext,
                name = profile.name,
                avatar = profile.avatar,
                agentKind = profile.agentKind.ifEmpty { "claudeCode" },
                model = profile.model,
                thoughtLevel = profile.thoughtLevel,
                permissionMode = profile.permissionMode,
                kind = MemberConstants.normalizeMemberKind(profile.kind),
                roleKind = profile.roleKind,
                remote = profile.remote,
                workDir = profile.workDir,
                role = profile.role,
                persona = profile.persona,
                skillMode = MemberConstants.normalizeSkillMode(profile.skillMode, profile.skills),
                skills = MemberConstants.cleanSkills(profile.skills),
                autoApprove = profile.autoApprove,
                compactPercent = MemberConstants.normalizeCompactPercent(profile.compactPercent),
                billionContext = profile.billionContext,
                enabled = true,
                advancedOpen = profile.persona.isNotBlank(),
            )

        fun fromMember(member: MemberDetailDto, returnScreen: Screen): MemberDraft =
            MemberDraft(
                mode = MemberEditorMode.EditMember,
                returnScreen = returnScreen,
                groupId = member.groupId,
                memberId = member.id,
                profileId = member.profileId,
                originalHandle = member.handle,
                originalRemote = member.remote,
                originalBillionContext = member.billionContext,
                isDmMember = member.isDm(),
                name = member.name,
                avatar = member.avatar,
                agentKind = member.agentKind.ifEmpty { "claudeCode" },
                model = member.model,
                thoughtLevel = member.thoughtLevel,
                permissionMode = member.permissionMode,
                kind = MemberConstants.normalizeMemberKind(member.kind),
                roleKind = member.roleKind,
                remote = member.remote,
                workDir = member.workDir,
                role = member.role,
                persona = member.persona,
                skillMode = MemberConstants.normalizeSkillMode(member.skillMode, member.skills),
                skills = MemberConstants.cleanSkills(member.skills),
                autoApprove = member.autoApprove,
                compactPercent = MemberConstants.normalizeCompactPercent(member.compactPercent),
                billionContext = member.billionContext,
                enabled = member.enabled,
                overrides = member.profileOverrides,
                advancedOpen = member.persona.isNotBlank(),
            )

        fun addFromProfile(groupId: String, profile: ProfileDto, fallbackWorkDir: String, returnScreen: Screen): MemberDraft =
            MemberDraft(
                mode = MemberEditorMode.AddMember,
                returnScreen = returnScreen,
                groupId = groupId,
                profileId = profile.id,
                originalRemote = profile.remote,
                originalBillionContext = profile.billionContext,
                name = profile.name,
                avatar = profile.avatar,
                agentKind = profile.agentKind.ifEmpty { "claudeCode" },
                model = profile.model,
                thoughtLevel = profile.thoughtLevel,
                permissionMode = profile.permissionMode,
                kind = MemberConstants.normalizeMemberKind(profile.kind),
                roleKind = profile.roleKind,
                remote = profile.remote,
                workDir = profile.workDir.ifEmpty { fallbackWorkDir },
                role = profile.role,
                persona = profile.persona,
                skillMode = MemberConstants.normalizeSkillMode(profile.skillMode, profile.skills),
                skills = MemberConstants.cleanSkills(profile.skills),
                autoApprove = profile.autoApprove,
                compactPercent = MemberConstants.normalizeCompactPercent(profile.compactPercent),
                billionContext = profile.billionContext,
                enabled = true,
                reuseNotice = Loc.t(
                    "同步自全局档案「${profile.name}」；修改的字段将作为本群聊覆写保留。",
                    "Synced from global profile \"${profile.name}\"; edited fields become group overrides.",
                ),
            )

        fun reuseFromMember(targetGroupId: String, source: MemberDetailDto, returnScreen: Screen): MemberDraft {
            val chLabel = source.groupName.trim().let { if (it.isEmpty()) Loc.t("其他群聊", "another group") else "#$it" }
            return MemberDraft(
                mode = MemberEditorMode.AddMember,
                returnScreen = returnScreen,
                groupId = targetGroupId,
                profileId = "",
                overrides = emptySet(),
                originalHandle = "",
                originalRemote = source.remote,
                originalBillionContext = source.billionContext,
                name = source.name,
                avatar = source.avatar,
                agentKind = source.agentKind.ifEmpty { "claudeCode" },
                model = source.model,
                thoughtLevel = source.thoughtLevel,
                permissionMode = source.permissionMode,
                kind = MemberConstants.normalizeMemberKind(source.kind),
                roleKind = source.roleKind,
                remote = source.remote,
                workDir = source.workDir,
                role = source.role,
                persona = source.persona,
                skillMode = MemberConstants.normalizeSkillMode(source.skillMode, source.skills),
                skills = MemberConstants.cleanSkills(source.skills),
                autoApprove = source.autoApprove,
                compactPercent = MemberConstants.normalizeCompactPercent(source.compactPercent),
                billionContext = source.billionContext,
                enabled = source.enabled,
                tab = MemberEditorTab.Identity,
                reuseNotice = Loc.t(
                    "已复用 $chLabel · @${source.handle} 的配置；保存后成为当前群聊的独立成员，会话独立。",
                    "Reused $chLabel · @${source.handle}; saving adds an independent member with fresh sessions.",
                ),
            )
        }
    }
}

sealed class MemberSheetState {
    data object None : MemberSheetState()
    data class AddMemberMode(val groupId: String) : MemberSheetState()
    data class PickProfileToAdd(val groupId: String) : MemberSheetState()
    data class PickMemberToReuse(val groupId: String) : MemberSheetState()
    data class MemberQuickActions(val memberId: String, val groupId: String) : MemberSheetState()
    data class CopyMemberToGroup(val sourceMemberId: String, val sourceGroupId: String) : MemberSheetState()
    data class JoinGroupPicker(val profileId: String) : MemberSheetState()
    data class SyncConfirm(val preview: SyncConfirmPreview) : MemberSheetState()
    data class DeleteProfileConfirm(val profileId: String, val profileName: String) : MemberSheetState()
    data class DeleteMemberConfirm(val memberId: String, val groupId: String, val memberName: String) : MemberSheetState()
    data class ResetMemberConfirm(val groupId: String, val memberId: String, val profileId: String, val label: String) : MemberSheetState()
    data class ManageProfileLinks(val profileId: String) : MemberSheetState()
    data class ManageMemberLinks(
        val groupId: String,
        val memberId: String,
        val profileId: String,
        val label: String,
    ) : MemberSheetState()
    data class UnlinkAllConfirm(val profileId: String, val profileName: String, val count: Int) : MemberSheetState()
}

data class MemberManagementState(
    val loaded: Boolean = false,
    val loading: Boolean = false,
    val error: String = "",
    val profiles: List<ProfileDto> = emptyList(),
    val members: List<MemberDetailDto> = emptyList(),
    val standaloneExpanded: Boolean = false,
    val selectedProfileId: String = "",
    val profileSkillsExpanded: Boolean = false,
    val editor: MemberDraft? = null,
    val options: MemberOptionsDto? = null,
    val optionsLoading: Boolean = false,
    val optionsRefreshing: Boolean = false,
    val optionsError: String = "",
    val optionsKey: String = "",
    val sheet: MemberSheetState = MemberSheetState.None,
    val busy: Boolean = false,
) {
    fun profileById(id: String): ProfileDto? = profiles.firstOrNull { it.id == id }
    fun memberById(id: String, groupId: String = ""): MemberDetailDto? =
        members.firstOrNull { it.id == id && (groupId.isEmpty() || it.groupId == groupId) }
    fun membersOfGroup(groupId: String): List<MemberDetailDto> =
        members.filter { it.groupId == groupId }
    fun standaloneMembers(): List<MemberDetailDto> =
        members.filter { !it.isDm() && it.profileId.isEmpty() }
    fun linkedMembersOfProfile(profileId: String): List<MemberDetailDto> =
        members.filter { it.profileId == profileId }
    fun dmMemberOfProfile(profileId: String): MemberDetailDto? =
        members.firstOrNull { it.isDm() && it.profileId == profileId }
}

data class BuiltinEngineInfo(
    val kind: String,
    val name: String,
    val zhDesc: String,
    val enDesc: String,
)

data class BuiltinRoleInfo(
    val key: String,
    val zhLabel: String,
    val enLabel: String,
    val suggestedKind: String,
    val zhHint: String,
    val enHint: String,
)

object MemberConstants {
    val builtinEngines: List<BuiltinEngineInfo> = listOf(
        BuiltinEngineInfo("claudeCode", "Claude Code", "深度代码库编辑", "Deep codebase editing"),
        BuiltinEngineInfo("codex", "Codex", "沙盒自动化任务", "Sandboxed automation"),
        BuiltinEngineInfo("openCode", "OpenCode", "开源多模型 CLI", "Open-source multi-model CLI"),
        BuiltinEngineInfo("deepSeek", "DeepSeek", "高性价比推理", "High-value reasoning"),
        BuiltinEngineInfo("antigravity", "Antigravity", "本地跨端协同", "Local cross-end coding"),
        BuiltinEngineInfo("omp", "OMP", "本地进程编排", "Local process orchestration"),
    )

    val builtinRoles: List<BuiltinRoleInfo> = listOf(
        BuiltinRoleInfo("dev", "开发", "Dev", "exec", "强代码模型 + 高思考档", "Strong coding model + high effort"),
        BuiltinRoleInfo("review", "评审", "Review", "judge", "强推理模型，读得细", "Strong reasoning model for careful review"),
        BuiltinRoleInfo("design", "设计", "Design", "design", "长于表达与权衡的模型", "Model strong at clarity and trade-offs"),
        BuiltinRoleInfo("build", "编译", "Build", "exec", "快而稳的模型，读得懂编译报错", "Fast, reliable model for build logs"),
        BuiltinRoleInfo("debug", "BUG 排查", "Debug", "exec", "强推理模型，能顺着日志追", "Strong reasoning model for tracing logs"),
        BuiltinRoleInfo("ops", "查数 / 杂役", "Ops", "exec", "快而省的模型", "Fast, cost-efficient model"),
    )

    val compactPercentOptions: List<Int> = listOf(0, 50, 60, 70, 75, 80, 85, 90, 95)

    val profileSyncFieldOrder: List<String> = listOf(
        "display_name", "avatar", "agent_kind", "model", "thought_level",
        "permission_mode", "kind", "role_kind", "remote", "work_dir",
        "role", "persona", "skill_mode", "skills", "auto_approve",
        "compact_percent", "billion_context",
    )

    fun engineName(kind: String): String =
        builtinEngines.firstOrNull { it.kind == kind }?.name ?: kind.ifEmpty { "Agent" }

    fun engineDesc(kind: String): String {
        val info = builtinEngines.firstOrNull { it.kind == kind } ?: return ""
        return Loc.t(info.zhDesc, info.enDesc)
    }

    fun normalizeMemberKind(raw: String): String = when (raw.trim()) {
        "design" -> "design"
        "judge" -> "judge"
        else -> "exec"
    }

    fun memberKindLabel(kind: String): String = when (normalizeMemberKind(kind)) {
        "design" -> Loc.t("设计型", "Design")
        "judge" -> Loc.t("判断型", "Judge")
        else -> Loc.t("产能型", "Exec")
    }

    fun memberKindDesc(kind: String): String = when (normalizeMemberKind(kind)) {
        "design" -> Loc.t("写文档、架构/前端/API 设计", "Docs, architecture, frontend & API design")
        "judge" -> Loc.t("只读分析、方案评审，不改仓库", "Read-only analysis and review")
        else -> Loc.t("可改代码、跑命令、执行构建", "Edits files, runs commands, builds")
    }

    fun memberKindHint(kind: String): String = when (normalizeMemberKind(kind)) {
        "design" -> Loc.t(
            "设计型负责文档、架构/前端/API 设计等方案产出，可写文档与设计稿；不执行编译测试或改业务代码，落地请 @ 产能型成员。",
            "Designs: writes docs and proposals; no builds or business-code edits, hand implementation to an executing member.",
        )
        "judge" -> Loc.t(
            "判断型默认采用只读分析策略，不改文件、不执行命令；「运行权限模式」建议保持跟随默认。",
            "Judges: read-only analysis, no edits or commands; keep Permission mode at default.",
        )
        else -> Loc.t(
            "产能型可改代码、执行命令与构建，受「运行权限模式」约束。",
            "Executes: edits files, runs commands and builds, governed by Permission mode.",
        )
    }

    fun roleLabel(roleKind: String): String {
        val trimmed = roleKind.trim()
        if (trimmed.isEmpty()) return Loc.t("未指定", "Unset")
        return builtinRoles.firstOrNull { it.key == trimmed }?.let { Loc.t(it.zhLabel, it.enLabel) } ?: trimmed
    }

    fun roleHint(roleKind: String): String {
        val trimmed = roleKind.trim()
        if (trimmed.isEmpty()) return Loc.t("通用默认配置：平衡速度与代码理解能力", "General default: balanced speed and code understanding")
        return builtinRoles.firstOrNull { it.key == trimmed }?.let { Loc.t(it.zhHint, it.enHint) }
            ?: Loc.t("自定义工种：结合职责和可用技能参与分工", "Custom trade: assigned by responsibilities and available skills")
    }

    fun normalizeSkillMode(mode: String, skills: List<String>): String = when (mode.trim()) {
        "auto", "manual", "off" -> mode.trim()
        else -> if (skills.isNotEmpty()) "manual" else "auto"
    }

    fun skillModeLabel(mode: String, skillsCount: Int = 0): String = when (mode.trim()) {
        "off" -> Loc.t("不推荐技能", "Skills off")
        "manual" -> if (skillsCount > 0) Loc.t("指定技能 ($skillsCount)", "Manual ($skillsCount)") else Loc.t("指定技能", "Selected skills")
        else -> Loc.t("自动发现", "Auto-discover")
    }

    fun normalizeCompactPercent(percent: Int): Int = if (percent in 1..99) percent else 0

    fun compactPercentLabel(percent: Int): String {
        val p = normalizeCompactPercent(percent)
        return if (p == 0) Loc.t("关闭", "Off") else Loc.t("超过 $p%", "Above $p%")
    }

    fun cleanSkills(skills: List<String>): List<String> {
        val out = ArrayList<String>(skills.size)
        val seen = HashSet<String>()
        for (raw in skills) {
            val s = raw.trim()
            if (s.isEmpty()) continue
            if (seen.add(s.lowercase())) out.add(s)
        }
        return out
    }

    fun syncFieldLabel(key: String): String = when (key) {
        "display_name" -> Loc.t("名称", "name")
        "avatar" -> Loc.t("头像", "avatar")
        "agent_kind" -> Loc.t("执行引擎", "engine")
        "model" -> Loc.t("默认模型", "model")
        "thought_level" -> Loc.t("思考等级", "thinking level")
        "permission_mode" -> Loc.t("运行权限", "permission")
        "kind" -> Loc.t("成员类型", "type")
        "role_kind" -> Loc.t("工种", "trade")
        "remote" -> Loc.t("SSH 主机", "host")
        "work_dir" -> Loc.t("项目目录", "directory")
        "role" -> Loc.t("职责", "role")
        "persona" -> Loc.t("补充指令", "instructions")
        "skill_mode" -> Loc.t("技能来源", "skill source")
        "skills" -> Loc.t("技能", "skills")
        "auto_approve" -> Loc.t("自动放行审批", "auto-approve")
        "compact_percent" -> Loc.t("自动压缩", "auto-compact")
        "billion_context" -> Loc.t("超长上下文", "billion-context")
        else -> key
    }

    fun syncFieldLabels(keys: Set<String>): List<String> =
        if (keys.isEmpty()) emptyList()
        else profileSyncFieldOrder.filter { it in keys }.map(::syncFieldLabel)

    fun overrideSummary(overrides: Set<String>): String {
        if (overrides.isEmpty()) return ""
        val labels = syncFieldLabels(overrides)
        return if (labels.size > 2) {
            Loc.t("已覆写 ${labels.take(2).joinToString("、")} 等 ${labels.size} 项", "Overridden: ${labels.take(2).joinToString(", ")} +${labels.size - 2}")
        } else {
            Loc.t("已覆写 ${labels.joinToString("、")}", "Overridden: ${labels.joinToString(", ")}")
        }
    }

    private fun permissionLabelKey(raw: String): String =
        raw.trim().lowercase().replace(" ", "").replace("-", "").replace("_", "").replace("/", "")

    fun permissionModeLabel(id: String, name: String = ""): String {
        val label = name.trim().ifEmpty { ChatFormat.modelDisplay(id) }
        val key = permissionLabelKey(name.ifEmpty { id })
        return when (key) {
            "manual", "manualapproval", "manualconfirm" -> Loc.t("手动确认", label)
            "default" -> Loc.t("默认", label)
            "ask", "askeachtime" -> Loc.t("逐次确认", label)
            "acceptedits", "acceptedit", "accept" -> Loc.t("接受编辑", label)
            "plan", "planmode" -> Loc.t("计划模式", label)
            "auto", "automode", "autoapprove", "automatic" -> Loc.t("自动模式", label)
            "bypasspermissions", "bypass", "bypassall", "bypasspermission" -> Loc.t("绕过权限", label)
            "dontask", "neverask" -> Loc.t("不再询问", label)
            "readonly", "readonlymode" -> Loc.t("只读模式", label)
            "fullaccess", "fullaccessmode" -> Loc.t("完全访问", label)
            "workspacewrite" -> Loc.t("工作区可写", label)
            "dangerfullaccess" -> Loc.t("完全访问（无沙箱）", label)
            else -> label.ifEmpty { id }
        }
    }

    fun envLabel(remote: String): String = remote.trim().ifEmpty { Loc.t("本机", "Local") }

    /** Resolves a usable member label even when name/handle contain only whitespace. */
    fun memberDisplayName(name: String, handle: String = "", id: String = ""): String =
        name.trim()
            .ifEmpty { handle.trim().trimStart('@') }
            .ifEmpty { id.trim() }

    /** Keeps the trailing path segments so long directories remain recognizable in previews. */
    fun pathPreview(raw: String, maxSegments: Int = 2, maxChars: Int = 32): String {
        val trimmed = raw.trim().trimEnd('/', '\\')
        if (trimmed.isEmpty()) return ""
        val parts = trimmed.split('/', '\\').filter { it.isNotEmpty() }
        val tail = if (parts.size > maxSegments) {
            "…/" + parts.takeLast(maxSegments).joinToString("/")
        } else {
            trimmed
        }
        return tailPreview(tail, maxChars)
    }

    /** Keeps the tail of any compact preview value without showing a local path verbatim. */
    fun tailPreview(raw: String, maxChars: Int = 28): String {
        val value = raw.trim()
        if (value.isEmpty()) return ""
        val cps = value.codePoints().toArray()
        if (cps.size <= maxChars) return value
        val keep = (maxChars - 1).coerceAtLeast(4)
        return "…" + String(cps, cps.size - keep, keep)
    }

    private fun matchChoice(options: List<ChoiceOptionDto>, keywords: List<String>): String {
        for (kw in keywords) {
            for (opt in options) {
                val hay = "${opt.value} ${opt.name}".lowercase()
                if (kw in hay) return opt.value
            }
        }
        return ""
    }

    fun matchDefaultForRole(
        roleKind: String,
        models: List<ChoiceOptionDto>,
        thoughts: List<ChoiceOptionDto>,
    ): Pair<String, String> = when (roleKind.trim()) {
        "dev" -> matchChoice(models, listOf("opus", "codex", "sonnet", "gpt-5", "pro", "claude-3-7")) to
            matchChoice(thoughts, listOf("high", "xhigh", "medium"))
        "review", "debug" -> matchChoice(models, listOf("opus", "o3", "o1", "reasoning", "pro", "sonnet", "codex")) to
            matchChoice(thoughts, listOf("high", "xhigh", "medium"))
        "design" -> matchChoice(models, listOf("opus", "sonnet", "gemini", "pro", "claude")) to
            matchChoice(thoughts, listOf("medium", "high"))
        "build", "ops" -> matchChoice(models, listOf("haiku", "flash", "mini", "fast", "sonnet")) to
            matchChoice(thoughts, listOf("low", "medium"))
        else -> "" to ""
    }
}

object SyncPreviewBuilder {
    private fun boolStr(v: Boolean): String = if (v) "1" else "0"
    private fun skillsStr(skills: List<String>): String = MemberConstants.cleanSkills(skills).joinToString("\u0000")

    private fun memberValues(m: MemberDetailDto): Map<String, String> = mapOf(
        "display_name" to m.name.trim(),
        "avatar" to m.avatar,
        "agent_kind" to m.agentKind.trim(),
        "model" to m.model.trim(),
        "thought_level" to m.thoughtLevel.trim(),
        "permission_mode" to m.permissionMode,
        "kind" to MemberConstants.normalizeMemberKind(m.kind),
        "role_kind" to m.roleKind.trim(),
        "remote" to m.remote.trim(),
        "work_dir" to m.workDir.trim(),
        "role" to m.role.trim(),
        "persona" to m.persona,
        "skill_mode" to MemberConstants.normalizeSkillMode(m.skillMode, m.skills),
        "skills" to skillsStr(m.skills),
        "auto_approve" to boolStr(m.autoApprove),
        "compact_percent" to MemberConstants.normalizeCompactPercent(m.compactPercent).toString(),
        "billion_context" to boolStr(m.billionContext),
    )

    private fun profileValues(p: ProfileDto): Map<String, String> = mapOf(
        "display_name" to p.name.trim(),
        "avatar" to p.avatar,
        "agent_kind" to p.agentKind.trim().ifEmpty { "claudeCode" },
        "model" to p.model.trim(),
        "thought_level" to p.thoughtLevel.trim(),
        "permission_mode" to p.permissionMode,
        "kind" to MemberConstants.normalizeMemberKind(p.kind),
        "role_kind" to p.roleKind.trim(),
        "remote" to p.remote.trim(),
        "work_dir" to p.workDir.trim(),
        "role" to p.role.trim(),
        "persona" to p.persona,
        "skill_mode" to MemberConstants.normalizeSkillMode(p.skillMode, p.skills),
        "skills" to skillsStr(p.skills),
        "auto_approve" to boolStr(p.autoApprove),
        "compact_percent" to MemberConstants.normalizeCompactPercent(p.compactPercent).toString(),
        "billion_context" to boolStr(p.billionContext),
    )

    private fun draftValues(d: MemberDraft): Map<String, String> = mapOf(
        "display_name" to d.name.trim(),
        "avatar" to d.avatar,
        "agent_kind" to d.agentKind.trim().ifEmpty { "claudeCode" },
        "model" to d.model.trim(),
        "thought_level" to d.thoughtLevel.trim(),
        "permission_mode" to d.permissionMode,
        "kind" to MemberConstants.normalizeMemberKind(d.kind),
        "role_kind" to d.roleKind.trim(),
        "remote" to d.remote.trim(),
        "work_dir" to d.workDir.trim(),
        "role" to d.role.trim(),
        "persona" to d.persona,
        "skill_mode" to MemberConstants.normalizeSkillMode(d.skillMode, d.skills),
        "skills" to skillsStr(d.skills),
        "auto_approve" to boolStr(d.autoApprove),
        "compact_percent" to MemberConstants.normalizeCompactPercent(d.compactPercent).toString(),
        "billion_context" to boolStr(d.billionContext),
    )

    private fun diffKeys(from: Map<String, String>, to: Map<String, String>, skipEmptyWorkDir: Boolean): Set<String> {
        val out = LinkedHashSet<String>()
        for (key in MemberConstants.profileSyncFieldOrder) {
            if (key == "work_dir" && skipEmptyWorkDir && to["work_dir"].isNullOrEmpty()) continue
            if (from[key] != to[key]) out.add(key)
        }
        return out
    }

    fun computeOverrides(draft: MemberDraft, profile: ProfileDto): Set<String> {
        val from = profileValues(profile)
        val to = draftValues(draft)
        return diffKeys(from, to, skipEmptyWorkDir = true)
    }

    fun profileOverrideKeys(profileId: String, allMembers: List<MemberDetailDto>): Set<String> {
        if (profileId.isEmpty()) return emptySet()
        val out = LinkedHashSet<String>()
        for (m in allMembers) {
            if (m.profileId == profileId) out.addAll(m.profileOverrides)
        }
        return out
    }

    private fun memberLabel(m: MemberDetailDto): String {
        val base = m.label().let { name ->
            if (m.handle.isNotBlank() && !m.handle.equals(name, ignoreCase = true)) "$name (@${m.handle})"
            else name.ifEmpty { m.id }
        }
        val target = if (m.isDm()) Loc.t("私聊", "DM")
        else m.groupName.trim().let { if (it.isNotEmpty()) "#$it" else "" }
        return if (target.isEmpty()) base else "$base · $target"
    }

    fun buildPreview(
        action: SyncConfirmAction,
        draft: MemberDraft,
        profile: ProfileDto,
        allMembers: List<MemberDetailDto>,
    ): SyncConfirmPreview {
        val linked = allMembers.filter { it.profileId == profile.id }
        return when (action) {
            SyncConfirmAction.OverwriteLinked -> {
                val to = draftValues(draft)
                val changedKeys = LinkedHashSet<String>()
                val overrideRows = ArrayList<SyncConfirmOverrideRow>()
                for (m in linked) {
                    changedKeys.addAll(diffKeys(memberValues(m), to, skipEmptyWorkDir = true))
                    if (m.profileOverrides.isNotEmpty()) {
                        overrideRows.add(
                            SyncConfirmOverrideRow(
                                member = memberLabel(m),
                                fields = MemberConstants.syncFieldLabels(m.profileOverrides),
                            ),
                        )
                    }
                }
                SyncConfirmPreview(
                    action = action,
                    profileName = draft.name.trim().ifEmpty { profile.name },
                    linkedCount = linked.size,
                    changedFields = MemberConstants.syncFieldLabels(changedKeys),
                    overrides = overrideRows,
                )
            }
            SyncConfirmAction.PushProfile -> {
                val from = profileValues(profile)
                val merged = draftValues(draft).toMutableMap()
                if (merged["display_name"].isNullOrEmpty()) merged["display_name"] = profile.name
                val changedKeys = diffKeys(from, merged, skipEmptyWorkDir = false)
                val others = linked.filter { it.id != draft.memberId }
                val otherOverrides = others.mapNotNull { m ->
                    if (m.profileOverrides.isEmpty()) null
                    else SyncConfirmOverrideRow(memberLabel(m), MemberConstants.syncFieldLabels(m.profileOverrides))
                }
                SyncConfirmPreview(
                    action = action,
                    profileName = profile.name,
                    otherCount = others.size,
                    changedFields = MemberConstants.syncFieldLabels(changedKeys),
                    ownOverrides = MemberConstants.syncFieldLabels(draft.overrides),
                    otherOverrides = otherOverrides,
                )
            }
            SyncConfirmAction.FollowProfile -> {
                val own = MemberConstants.syncFieldLabels(draft.overrides)
                SyncConfirmPreview(
                    action = action,
                    profileName = profile.name,
                    changedFields = own,
                    ownOverrides = own,
                )
            }
        }
    }
}

object MemberApiParsing {
    private fun obj(v: JValue): JValue.Obj = v as? JValue.Obj ?: throw ApiException("expected object")
    private fun arr(v: JValue): JValue.Arr = v as? JValue.Arr ?: throw ApiException("expected array")

    private fun parseStringList(v: JValue?): List<String> {
        if (v == null || v is JValue.Null) return emptyList()
        return runCatching { arr(v).strings() }.getOrElse { emptyList() }
    }

    private fun parseOverrides(v: JValue?): Set<String> {
        val o = v as? JValue.Obj ?: return emptySet()
        return o.fields.mapNotNull { (k, raw) ->
            if ((raw as? JValue.Bool)?.value == true && k.isNotBlank()) k else null
        }.toCollection(LinkedHashSet())
    }

    fun parseMemberDetail(v: JValue): MemberDetailDto {
        val o = obj(v)
        val id = o.optString("id").orEmpty()
        val groupId = o.optString("group_id").orEmpty()
        if (id.isEmpty() || groupId.isEmpty()) throw ApiException("member id")
        val skills = parseStringList(o.get("skills"))
        return MemberDetailDto(
            id = id,
            groupId = groupId,
            groupName = o.optString("group_name") ?: "",
            groupKind = o.optString("group_kind") ?: "group",
            profileId = o.optString("profile_id") ?: "",
            profileOverrides = parseOverrides(o.get("profile_overrides")),
            avatar = o.optString("avatar") ?: "",
            handle = o.optString("handle") ?: "",
            name = o.optString("name") ?: "",
            agentKind = o.optString("agent_kind") ?: "",
            model = o.optString("model") ?: "",
            thoughtLevel = o.optString("thought_level") ?: "",
            permissionMode = o.optString("permission_mode") ?: "",
            kind = MemberConstants.normalizeMemberKind(o.optString("kind") ?: ""),
            roleKind = o.optString("role_kind") ?: "",
            remote = o.optString("remote") ?: "",
            workDir = o.optString("work_dir") ?: "",
            role = o.optString("role") ?: "",
            persona = o.optString("persona") ?: "",
            skillMode = MemberConstants.normalizeSkillMode(o.optString("skill_mode") ?: "", skills),
            skills = skills,
            autoApprove = o.optBool("auto_approve", false),
            compactPercent = MemberConstants.normalizeCompactPercent(o.optLong("compact_percent", 0L).toInt()),
            billionContext = o.optBool("billion_context", false),
            enabled = o.optBool("enabled", true),
            configVersion = o.optLong("config_version", 0L).toInt(),
            createdAt = o.optLong("created_at", 0L),
            updatedAt = o.optLong("updated_at", 0L),
        )
    }

    fun parseMembers(v: JValue): List<MemberDetailDto> =
        obj(v).get("members")?.let { arr(it).items.map(::parseMemberDetail) } ?: emptyList()

    fun parseMemberWriteResult(v: JValue): MemberWriteResultDto {
        val o = obj(v)
        val member = o.get("member")?.let(::parseMemberDetail) ?: throw ApiException("missing member")
        return MemberWriteResultDto(member, o.optBool("endpoint_changed", false))
    }

    fun parseProfile(v: JValue): ProfileDto {
        val o = obj(v)
        val id = o.optString("id").orEmpty()
        if (id.isEmpty()) throw ApiException("profile id")
        val skills = parseStringList(o.get("skills"))
        return ProfileDto(
            id = id,
            handle = o.optString("handle") ?: "",
            name = o.optString("name") ?: "",
            avatar = o.optString("avatar") ?: "",
            agentKind = o.optString("agent_kind") ?: "",
            model = o.optString("model") ?: "",
            thoughtLevel = o.optString("thought_level") ?: "",
            permissionMode = o.optString("permission_mode") ?: "",
            kind = MemberConstants.normalizeMemberKind(o.optString("kind") ?: ""),
            roleKind = o.optString("role_kind") ?: "",
            remote = o.optString("remote") ?: "",
            workDir = o.optString("work_dir") ?: "",
            role = o.optString("role") ?: "",
            persona = o.optString("persona") ?: "",
            skillMode = MemberConstants.normalizeSkillMode(o.optString("skill_mode") ?: "", skills),
            skills = skills,
            autoApprove = o.optBool("auto_approve", false),
            compactPercent = MemberConstants.normalizeCompactPercent(o.optLong("compact_percent", 0L).toInt()),
            billionContext = o.optBool("billion_context", false),
            createdAt = o.optLong("created_at", 0L),
            updatedAt = o.optLong("updated_at", 0L),
        )
    }

    fun parseProfiles(v: JValue): List<ProfileDto> =
        obj(v).get("profiles")?.let { arr(it).items.map(::parseProfile) } ?: emptyList()

    fun parseProfileSyncResult(v: JValue): ProfileSyncResultDto {
        val o = obj(v)
        val profile = o.get("profile")?.let(::parseProfile) ?: throw ApiException("missing profile")
        return ProfileSyncResultDto(profile, o.optLong("count", 0L).toInt())
    }

    fun parseProfilePromoteResult(v: JValue): ProfilePromoteResultDto {
        val o = obj(v)
        val profile = o.get("profile")?.let(::parseProfile) ?: throw ApiException("missing profile")
        val member = o.get("member")?.let(::parseMemberDetail) ?: throw ApiException("missing member")
        return ProfilePromoteResultDto(profile, member)
    }

    fun parseCount(v: JValue): Int = obj(v).optLong("count", 0L).toInt()

    private fun parseChoice(v: JValue): ChoiceOptionDto {
        val o = obj(v)
        val value = o.optString("value") ?: ""
        return ChoiceOptionDto(
            value = value,
            name = (o.optString("name") ?: "").ifEmpty { ChatFormat.modelDisplay(value) },
            description = o.optString("description") ?: "",
            group = o.optString("group") ?: "",
        )
    }

    fun parseMemberOptions(v: JValue): MemberOptionsDto {
        val o = obj(v)
        val workspaces = o.get("workspaces")?.let { raw ->
            arr(raw).items.mapNotNull { item ->
                val row = item as? JValue.Obj ?: return@mapNotNull null
                val id = row.optString("id") ?: return@mapNotNull null
                WorkspaceOptionDto(
                    id = id,
                    name = row.optString("name") ?: "",
                    path = row.optString("path") ?: "",
                    remote = row.optString("remote") ?: "",
                )
            }
        } ?: emptyList()
        val hosts = o.get("hosts")?.let { raw ->
            arr(raw).items.mapNotNull { item ->
                val row = item as? JValue.Obj ?: return@mapNotNull null
                val host = row.optString("host") ?: return@mapNotNull null
                HostOptionDto(
                    host = host,
                    connected = row.optBool("connected", false),
                    reconnecting = row.optBool("reconnecting", false),
                    error = row.optString("error") ?: "",
                )
            }
        } ?: emptyList()
        val engines = o.get("engines")?.let { raw ->
            arr(raw).items.mapNotNull { item ->
                val row = item as? JValue.Obj ?: return@mapNotNull null
                val kind = row.optString("kind") ?: return@mapNotNull null
                EngineOptionDto(
                    kind = kind,
                    name = (row.optString("name") ?: "").ifEmpty { MemberConstants.engineName(kind) },
                    installed = row.optBool("installed", false),
                )
            }
        } ?: emptyList()
        val bili = (o.get("bili") as? JValue.Obj)?.let { row ->
            BiliOptionStatusDto(
                contextEngine = row.optString("context_engine") ?: "",
                nodeInstalled = row.optBool("node_installed", false),
                biliInstalled = row.optBool("bili_installed", false),
                ready = row.optBool("ready", false),
                running = row.optBool("running", false),
                effectiveReady = row.optBool("effective_ready", false),
                unknown = row.optBool("unknown", false),
            )
        } ?: BiliOptionStatusDto()
        val modelThoughts = LinkedHashMap<String, List<ChoiceOptionDto>>()
        (o.get("model_thoughts") as? JValue.Obj)?.fields?.forEach { (k, raw) ->
            runCatching { arr(raw).items.map(::parseChoice) }.getOrNull()?.let { list ->
                modelThoughts[k] = list
            }
        }
        val skills = o.get("skills")?.let { raw ->
            arr(raw).items.mapNotNull { item ->
                val row = item as? JValue.Obj ?: return@mapNotNull null
                val name = row.optString("name") ?: return@mapNotNull null
                SkillOptionDto(
                    name = name,
                    description = row.optString("description") ?: "",
                    scope = row.optString("scope") ?: "",
                )
            }
        } ?: emptyList()
        return MemberOptionsDto(
            remote = o.optString("remote") ?: "",
            agentKind = o.optString("agent_kind") ?: "",
            workDir = o.optString("work_dir") ?: "",
            workspaces = workspaces,
            hosts = hosts,
            engines = engines,
            enginesCached = o.optBool("engines_cached", false),
            bili = bili,
            models = o.get("models")?.let { arr(it).items.map(::parseChoice) } ?: emptyList(),
            thoughts = o.get("thoughts")?.let { arr(it).items.map(::parseChoice) } ?: emptyList(),
            modelThoughts = modelThoughts,
            modes = o.get("modes")?.let { arr(it).items.map(::parseChoice) } ?: emptyList(),
            currentMode = o.optString("current_mode") ?: "",
            skills = skills,
            catalogAt = o.optLong("catalog_at", 0L),
            cached = o.optBool("cached", false),
            refreshed = o.optBool("refreshed", false),
            refreshError = o.optString("refresh_error") ?: "",
        )
    }
}
