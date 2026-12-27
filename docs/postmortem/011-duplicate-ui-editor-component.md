# 011 - 机器人档案另写简化编辑弹窗，未复用已有成员配置组件

- **日期**：2026-12-26
- **级别**：P2
- **领域标签**：`mygo-ui`、`channels-hub`
- **涉及文件**：`internal/app/bot_directory_ui.go`、`internal/app/channels_member_modal.go`、`internal/app/channels_modals.go`、`internal/app/channels_driver.go`

## 现象与影响

将「机器人档案」从居中弹窗升级为右侧工作区时，新建/编辑机器人没有复用已有的成员配置弹窗 `channelMemberModal`，而是在 `bot_directory_ui.go` 中另起炉灶写了一套简化版编辑弹窗。

结果：
- 用户从「机器人档案」点击新建或编辑机器人时，看到的表单界面与群聊/私聊里的「编辑机器人设置」完全不是同一套。
- 简化版弹窗缺失了头像选择、已装 Engine 发现、动态模型/思考等级列表、`billion-context` 自动压缩检测、技能列表发现、审批策略等完整能力。
- 同一个机器人配置对象出现两套编辑 UI 和两套校验/提交路径，后续每增加或修改一个配置项都需要双处同步维护，极易产生行为不一致。

## 根因分析

开发新入口或重构视图前，没有先排查项目中已有的同类组件（`channelMemberModal` 已完整实现机器人档案字段与动态探测逻辑），而是直接按新页面的上下文顺手重写了一份简化表单，导致重复造组件、功能分叉。

## 错误模式 vs 正确修复

```go
// 错误模式（禁止再写）：在 bot_directory_ui.go 中新增独立表单状态与简化编辑弹窗
// var botFormOpen bool
// func (a *App) botDirectoryEditorModal() { ...手写简化输入框... }

// 正确做法：复用既有 channelMemberModal，仅通过模式标志 memModalProfileOnly 区分场景
// 纯档案模式下隐藏群聊专属字段（工作目录、角色预设、目标目录）；
// 保存时统一写入档案库并同步对应私聊/群聊成员，同时删除重复弹窗代码与状态字段。
```

## 防回归措施

- **定向单测**：`TestBotDirectoryCreateEditJoinGroupAndDelete`（覆盖通过统一 `channelMemberModal` 新建/编辑机器人档案、入群与删除）。
- **项目规则**：在 `AGENTS.md` 与 `docs/postmortem/INDEX.md` 增加硬约束——新增 UI 入口、弹窗、表单或业务服务前，必须先检索仓库是否已有同类实现，优先通过参数/模式扩展复用唯一实现，禁止重复造组件或功能。
