# 003 - 响应式 Key 含临时加载标志导致整页重挂载、掉焦与滚动丢失

- **日期**：2026-12-18
- **级别**：P1
- **领域标签**：`mygo-ui`, `channels-hub`
- **涉及文件**：`internal/app/`

## 现象与影响

1. 后台面板扫描完成或技能扫描完成时，Git 日志滚动条跳回顶部、输入框逐字掉焦、刚打开的「话题操作」弹出菜单被意外关闭。
2. 在 `GOGC=1` 且串联执行相邻用例时稳定触发 `TestChannelsMentionMenuKeyboard` / `TestChannelToolbarFitsNarrowPane` / 滚动断言失败。

## 根因分析

1. `workspacePageKey` 等外层容器的响应式 key 包含了 `panel.loaded` / `loading` 等后台扫描结束必翻转的临时字段，导致整页 remount。
2. 频道输入框 `TextArea` 曾被包在随 `notifyChannelsUI()` 刷新的外层 `channelRegion` 内，后台状态一更新就重建输入框，丢失焦点。
3. `mygo beta.14` 视图只构建一次，普通字段修改不会局部刷新，粗暴重建整块区域则会破坏子组件状态与滚动位置。

## 错误模式 vs 正确修复

- **禁止**：把 `loaded`/`loading`/后台扫描状态放进外层页面或输入框容器的 key 中。
- **正确做法**：
  - 响应式 key 只包含决定结构身份的可见内容。
  - 输入框与滚动容器保持挂载稳定，动态结果区域做局部响应式刷新（v2.6.13 / v2.6.33）。
  - 可滚动工具列表绑定持久化滚动状态（v2.6.8）。

## 防回归措施

- `TestChannelsMentionMenuKeyboard`、`TestChannelToolbarFitsNarrowPane`、滚动保持测试覆盖关键交互路径。
- 2027-01-02：机器新增/编辑表单移出项目管理页的后台状态响应式子树，只由弹窗开关挂载；`TestMachineDialogSoft9LayoutAndBack` 通过真实输入、项目列表变化及窄窗布局检查，避免连接进度或目录刷新使机器名称/SSH 目标失焦。
