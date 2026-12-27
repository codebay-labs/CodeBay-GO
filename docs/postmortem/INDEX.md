# 故障复盘索引（Postmortem Index）

| 编号 | 标题 | 领域标签 | 涉及模块 | 一句话教训 |
|---|---|---|---|---|
| [013](013-workspace-card-inconsistent-pane-backgrounds.md) | 主内容卡片内子页面与右侧栏各自硬编码背景色导致 header / body / dock 色差割裂 | `mygo-ui` | `internal/app` | 非编码页面按群聊双区对齐：①左列表=`p.Drawer`、②主内容=`workspaceContentGround(p)`，由 `workspaceCardGround()`/`SettingsGround`/`SettingsSide` 在根部响应式绘制，子区域透明继承；编码工作区保留原终端/山水/编辑器样式 |
