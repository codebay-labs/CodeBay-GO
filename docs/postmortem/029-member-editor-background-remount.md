# 029 - 成员编辑器后台刷新关闭头像及权限菜单

- **日期**：2026-12-31
- **级别**：P1
- **领域标签**：`mygo-ui`、`channels-hub`、`ci-flaky`
- **涉及文件**：`internal/app/channels_modals.go`、`internal/app/channels_member_modal.go`、`internal/app/channels_ui.go`、`internal/app/channels_test_helper_test.go`

## 现象与影响

发布前 macOS Intel CI（52893502981）出现 `TestMemberAvatarPicker` 与 `TestPhase5MergedInstructionsUnifiedPermissionAndKnowledge` 失败。头像「使用默认」或权限「自动放行单次工具调用」菜单刚打开便消失。与此同时，频道测试夹具未注册 `agents.list`，在后台探测路径出现 `method_not_found`，依赖真实环境与通知顺序导致表现不稳定。

## 根因分析

通用 `channelRegion` 将频道通知序号作为 `DynamicOn` 的重建 key；即使成员编辑器的结构身份与可见字段未变化，延迟到达的快照或 Bili 检测结果也会销毁整个编辑器及菜单。头部同时使用全局快照 revision，选项区包含 Bili 全局 generation，导致无关字段变化时重复重建。测试夹具没有跟随 daemon 单源改造补齐 Agent 查询。

## 正确修复

- 成员编辑器外层只按弹窗结构身份重建；新 `stableChannelRegion` 监听频道通知但不将通知序号作为结构身份。其他弹窗保留原有通知语义。
- 头部由实际草稿、主理身份、运行状态和队列数量决定更新；权限选择区只按实际选项变化更新，Bili 检测由现有的独立响应式状态行刷新。
- 频道测试夹具通过确定性 `agents.list` RPC 返回测试 Agent 安装结果，不访问真实机器。

## 防回归措施

- 扩展 `TestMemberAvatarPicker`：打开头像菜单后显式模拟晚到频道更新，再点击「使用默认」。
- 扩展 `TestPhase5MergedInstructionsUnifiedPermissionAndKnowledge`：打开权限菜单后模拟 Bili 探测完成通知，再选择自动审批。
- 单个复现测试循环执行五次；保留完整远端 CI 测试，不跳过这两个用例。
