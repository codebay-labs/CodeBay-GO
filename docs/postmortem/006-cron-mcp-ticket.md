# 006 - 过期的群聊回合仍能创建定时任务

- **日期** 2026-12-26
- **级别** P0
- **领域标签** `channels-hub`、`acp-lifecycle`
- **涉及文件** `internal/channels/mcp.go`、`internal/channelmcp/bridge.go`、`internal/acpservice/service.go`

## 现象与影响

模拟成员已回复后，旧请求仍成功写入一条定时任务。自动执行可以晚于用户关闭窗口的时间。

## 根因分析

定时任务入口比普通消息写入更早返回，只核对成员归属。重试还会复用原消息编号，单看消息号无法区分两次执行。

## 错误模式 vs 正确修复

定时任务操作必须同时校验成员、话题、消息编号和执行 ID。在读取调用内容之前，桥接层在同一把锁内取得消息编号和执行 ID，远端转发及重传沿用这份凭证。只有运行中、未被打断且尚未进入收尾的当前回合可以管理任务。已完成话题拒绝调用。

## 防回归措施

定向回归用例为 `TestCronRejectsStaleTicket`、`TestChannelMCPCronManage`、`TestChannelMCPRoutesEveryOperation`。沿用现有测试门禁，无需新增项目级硬约束。
