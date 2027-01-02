# 039 - 新版操作入口与实际作用范围不一致

- **日期**：2027-01-02
- **级别**：P1（复核发现的潜在数据丢失风险，未执行用户真实删除或提交）
- **领域标签**：`mygo-ui`、`channels-hub`、`git`
- **涉及文件**：`internal/app/channels_ui.go`、`channels_modals.go`、`channels_archives_ui.go`、`gitworkbench*.go`、`app.go`

## 现象与影响

在普通话题中打开更多操作却可删除整个群聊；私聊清空来自多个入口，其确认行为不一致。Git 文件筛选后批量暂存仍可能修改不可见文件；多仓库统一提交无法逐仓核对和独立填写说明。旧快捷键可能绕过核对页。

## 根因分析

把页面选择、操作对象与实际执行范围混为一谈；重新设计入口时仅复用旧命令，不区分话题和群聊，不区分匹配文件与全部暂存，也未统一键盘和按钮入口。确认回调若读取可变选择状态，还可能和显示对象不一致。

## 正确修复

- 删除/清空只针对确认弹窗显示的标识；清空单一 RPC 路径允许明确选择备份，取消与失败保留正确状态。群聊级操作从群聊入口发起。
- Git 批量匹配按真实仓库和路径计算，全部操作用明确标签；提交按选中的仓库及真实暂存快照核对，说明可独立覆盖。过滤不改变提交 index 的语义。
- 键盘与按钮都进入同一核对页；重复打开不重置选择，未完成的暂存操作不能越过提交门禁。

## 防回归措施

`TestChannelConversationActionScopes`、`TestChannelDMClearCancelAndRetry`、`TestGitWorkbenchFilteredStageAndReview`、`TestGitWorkbenchReviewScopeAndRetry`，使用隔离临时 Daemon 与真实合成 Git 仓库验证，未触碰用户业务记录或仓库历史。
