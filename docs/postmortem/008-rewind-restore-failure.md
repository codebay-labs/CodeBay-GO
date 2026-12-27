# 008 - 回滚失败后仍清除历史并重跑

- **日期** 2026-12-26
- **级别** P1
- **领域标签** `channels-hub`、`ssh-remote`
- **涉及文件** `internal/channels/edit.go`、`internal/channels/lease.go`

## 现象与影响

模拟工作区恢复失败，编辑接口仍返回成功并再次调用成员，历史和原始快照随之丢失。

## 根因分析

先提交消息回退事务，再尝试回滚文件。恢复报错只发布提示，执行流程仍然继续。

## 错误模式 vs 正确修复

工作区恢复成功后才能提交消息回退并重跑。预检快照和确认范围，保留目录锁并停止原任务。恢复失败时保留历史和快照，返回错误，释放目录锁。多个目录中途失败时用撤销快照逆序恢复已成功的目录，补偿失败也向调用方报告。已停止的进程不会自动恢复。

## 防回归措施

定向回归用例为 `TestSnapshotFailureAbortsEdit`、`TestSnapshotPartialFailureCompensates`、`TestTurnSnapshotAndEditRerunRevert`。沿用现有测试门禁，无需新增项目级硬约束。
