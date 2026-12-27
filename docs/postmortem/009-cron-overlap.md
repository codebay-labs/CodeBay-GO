# 009 - 定时任务只在投递期间防重叠

- **日期** 2026-12-26
- **级别** P1
- **领域标签** `channels-hub`、`cron`
- **涉及文件** `internal/cron/scheduler.go`、`internal/daemoncmd/run.go`、`internal/channels/cron_activity.go`、`internal/channels/hub.go`、`internal/channels/lease.go`、`internal/channels/mcp.go`、`internal/channels/types.go`

## 现象与影响

上次投递仍在排队、等待审批或交给其他成员处理时，同一任务再次触发仍返回成功。

## 根因分析

调度器只统计投递函数调用次数。消息入队后该函数就会返回，后面的成员工作仍在进行。

## 错误模式 vs 正确修复

防重叠要覆盖一次投递所触发的完整协作。每次投递使用独立的运行标识，多个成员、等待目录锁、自动接力和额度接管沿用它。出队至派发的空档也计入活动范围。跳过策略同时检查投递和群聊活动，允许并发的任务仍按原设置执行。运行记录中的成功表示投递成功。

## 防回归措施

定向回归用例为 `TestCronOverlapThroughQueueAndRelay`、`TestSchedulerLifecycleAndOverlapSkip`。沿用现有测试门禁，无需新增项目级硬约束。
