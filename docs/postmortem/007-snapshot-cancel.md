# 007 - 开始快照采集期间取消仍然派发

- **日期** 2026-12-26
- **级别** P0
- **领域标签** `channels-hub`、`ssh-remote`
- **涉及文件** `internal/channels/hub.go`

## 现象与影响

在采集开始快照的回调中取消成员，驱动仍收到一次发送请求。此时界面已经显示停止。

## 根因分析

派发前先检查了执行 ID，再调用耗时的 Git 或 SSH 操作。采集期间取消会清空活动回合，旧调用返回后仍按此前的判断继续。

## 错误模式 vs 正确修复

阻塞操作返回后重新检查执行 ID。保存快照前在锁内核对成员实例、执行 ID 和消息编号。即使采集返回空结果，调用驱动前也必须再确认该回合仍然有效。

## 防回归措施

定向回归用例为 `TestSnapshotCancelDuringCapture`、`TestTurnLifecycleRetryRejectsLateCallbacks`。沿用现有测试门禁，无需新增项目级硬约束。
