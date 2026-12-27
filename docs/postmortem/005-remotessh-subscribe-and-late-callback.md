# 005 - 远端 SSH 订阅竞态与晚到回调污染成员状态

- **日期**：2026-12-18
- **级别**：P1
- **领域标签**：`ssh-remote`, `channels-hub`
- **涉及文件**：`internal/remotessh/`, `internal/channels/hub.go`

## 现象与影响

1. 远端 SSH 桥接刚建立就立即派发回合，早期事件因 `events.subscribe` 尚未完成确认而丢失（`TestBridgeRemoteTurnMCPApprovalWorktreeAndReconnect` 超时）。
2. 成员停止、重置或编辑重跑后，旧 ACP 会话的晚到回调仍能修改新会话状态，甚至误触发飞书完成通知或队列推进。

## 根因分析

1. `remotessh` 打开连接后异步发订阅但未等待服务端确认响应即返回就绪。
2. 状态同步/重连/重置事件与真实回合完成事件共用同一种 `ChangeMemberState` / `StatusReady` 广播，下游无法区分语义。

## 错误模式 vs 正确修复

- **正确做法**：
  - `remotessh` 必须等待 `events.subscribe` ACK 后才对外宣告连接就绪（v2.6.15）。
  - 所有回调按 `ChannelAttempt` 校验代际，丢弃过期 attempt 的晚到事件。
  - 所有广播事件必须携带显式 `Reason`（`turn_complete` / `reset` / `reconnect_sync` / `rewind` / `recover_interrupted`），完成类副作用严格门控在 `Reason == turn_complete`。

## 防回归措施

- `TestBridgeRemoteTurnMCPApprovalWorktreeAndReconnect` 覆盖远端订阅与重连恢复。
- `channels` 与 `acpservice` 语义防重载矩阵单测验证非 `turn_complete` 事件绝不触发完成类副作用。
