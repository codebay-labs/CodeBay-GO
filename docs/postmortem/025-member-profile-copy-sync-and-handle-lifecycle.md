# 025 - 成员与档案复制误改原对象、@Handle 可变、重启自动重绑及 daemonBacked 绕过 Hub

- **日期**：2026-12-29
- **级别**：P1
- **领域标签**：`channels-hub`、`mygo-ui`、`acp-lifecycle`
- **涉及文件**：`internal/channels/types.go`、`internal/channels/preferences.go`、`internal/channels/profiles.go`、`internal/channels/store.go`、`internal/channels/protocol.go`、`internal/channels/mcp.go`、`internal/channelmcp/stdio.go`、`internal/protocol/methods.go`、`internal/acpservice/service.go`、`internal/channelsapi/driver.go`、`internal/channelsapi/service.go`、`internal/app/channels_member_gateway.go`、`internal/app/channels_driver.go`、`internal/app/channels_member_modal.go`、`internal/app/channels_modals.go`、`internal/app/channels_sync_confirm.go`、`internal/app/channels_skills.go`、`internal/app/bot_directory_ui.go`、`internal/app/channels_im.go`

## 现象与影响

1. **复制后编辑误改原对象**：档案弹窗点击「复制为新档案」后未将弹窗切换至新副本，继续保存直接覆盖原档案；跨群复制 `copyMemberToChannel` 未清零 `ProfileID`/`ProfileOverrides`，导致名义独立的副本暗中与原全局档案相互污染；档案「复制到 #群」与群成员独立复制文案混同。
2. **`@Handle` 标识混乱**：UI、Store、MCP 三层均允许自由修改 `Handle`，`pushMemberDraftFromModal` 甚至会用群成员标识覆写全局档案标识，造成引用、提示词与历史消息定位不稳定。
3. **独立与关联边界丢失及级联失效**：
   - `ensureChannelsLoaded` 每次启动无条件执行 `EnsureAllMembersHaveProfiles()`，导致已断开关联或删除档案冻结后的独立成员在重启后被重新绑定；
   - `DeleteMemberProfile`、`unlinkAllProfileMembers` 与 DM 成员解绑未清空 `channels.dm_profile_id`；
   - `channelSetMemberAutoApprove` 与 `adoptSkill` 等快捷开关未计算 `ProfileOverrides`，关联成员修改后被 `applyProfile` 洗回档案值；`ComputeProfileOverrides` 对空 `WorkDir` 与空 `SkillMode` 存在幽灵覆写；
   - `UpdateMemberProfile` 仅递增 `roster_version`，未检查包含 `BillionContext` 在内的端点变更、未清理 `channel_topic_member_state` 与 quota cooldown、未递增成员 `config_version`。
4. **`daemonBacked` 模式绕过 Daemon Hub**：窗口侧绝大多数成员/档案写入直接写本地 SQLite，绕过真正持有活跃 ACP 会话、SSH 桥接及事件广播的 Daemon；且 `channels.member.add/update` RPC 因 `Member.Avatar` 带 `json:"-"` 而丢失头像字段。

## 根因分析

- 缺乏单一真相源：覆写计算依赖各 UI 调用点手工维护，`@Handle` 没有在 Store 与 MCP 层设为不可变字段，重启迁移未记录一次性完成标记。
- 复制语义混用：`copyMemberToChannel` 直接结构体浅拷贝未清零关联标识，档案复制仅更新外层目录选中状态而未同步弹窗草稿。
- 控制面不完整：早期仅删除链路迁到 `channels.*` RPC，成员/档案的增改、同步、解绑、提升、复制、开关与实时配置推送未收口到 `channelsapi`。

## 错误模式 vs 正确修复

```go
// 错误模式（禁止再写）：
// 1. 启动时无条件重绑独立成员：
_ = a.channels.store.EnsureAllMembersHaveProfiles()
// 2. 浅拷贝成员保留原 ProfileID：
clone := src
_, _ = c.store.AddMember(clone)
// 3. 快捷开关直接 UpdateMember 且漏算 ProfileOverrides，或绕过 Daemon RPC：
m.AutoApprove = enabled
_, _, _ = st.store.UpdateMember(m)

// 正确做法：
// 1. EnsureAllMembersHaveProfiles 通过 channel_schema_meta('profiles_backfill_v1') 仅在旧无档案库运行一次。
// 2. 复制成员显式清零 ProfileID/ProfileOverrides/Handle/SessionID；复制档案后弹窗立即切换至新副本。
// 3. Handle 由 channels.GenerateHandle() 自动生成，Store 与 MCP 对修改已有 Handle 返回 ErrHandleImmutable。
// 4. Store.UpdateMember 统一重算 ProfileOverrides（ProfileID 为空时清 nil），并清理 DM 解绑后的 dm_profile_id。
// 5. UpdateMemberProfileWithEffects / SyncProfileToLinked 事务内级联清理端点变更成员的会话游标与 quota，并经 Daemon RPC 广播与推送实时设置。
// 6. 窗口侧成员/档案写操作统一经 channels_member_gateway.go 走 Daemon RPC；RPC 线格式显式包装 Avatar 字段，保持 Member.Avatar json:"-" 不泄露至 Prompt。
```

## 防回归措施

- **核心与 Store 定向单测**：`TestMemberProfilesSyncOverrideAndDeleteFreeze`、`TestMemberProfileHandleAndEnsureAllMembersHaveProfiles`、`TestHandleAutoGenerationAndImmutability`、`TestComputeProfileOverridesNoGhostsAndAutoRecompute`、`TestProfileCascadeResetSyncUnlinkAndDeleteDMProfile`、`TestMentionAndPromptWithGeneratedHandle`
- **MCP 单测**：`TestChannelMCPMemberManage`、`TestMemberManageValidation`
- **Daemon RPC 单测**：`TestMemberDisablePreservesLocalAvatar`、`TestMemberAvatarAndProfileLifecycleRPCs`
- **桌面端 UI 单测**：`TestBotDirectoryCreateEditJoinGroupAndDelete`、`TestCopyProfileSwitchesModalAndCrossGroupCopyDecouples`、`TestQuickTogglesRecordOverridesAndStayUnlinkedAfterRestart`、`TestDaemonBackedMemberAndProfileWritesUseRPC`
