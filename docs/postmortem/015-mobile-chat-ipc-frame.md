# 015 - 话题工具日志超过进程通信上限导致手机反复重连

- **日期** 2026-12-27
- **级别** P1
- **领域标签** `channels-hub`、`chatbridge`
- **涉及文件** `internal/channelsapi/mobile.go`、`internal/chatbridge/backend.go`、`android/src/main/assets/app.js`

## 现象与影响

扫码成功，手机能读取会话列表。进入工具调用较多的话题时，消息为空，手机持续显示连接中断。关闭配对面板还会中断所有设备的 HTTP 连接。

## 根因分析

桌面后台将最近 50 条消息连同完整工具输出及附件编码进同一个 IPC 帧，超过 4 MiB 时写入失败。原先在 HTTP 桥接层过滤工具字段的时机太晚。手机把消息接口错误也当成网络离线。另一个独立问题是关闭面板和退出应用共用停止监听的路径。

## 修复

手机请求明确指定精简字段。在 IPC 序列化前过滤工具详情和附件，保留工具名，按字节预算返回连续的最新消息。手机按游标自动补齐一页，单条超长正文按 UTF-8 边界拆分并校验版本。只读复查问题话题的 50 条记录，精简后约 60 KiB。关闭面板时先撤销一次性码，再检查已配对设备数。已有设备继续聊天，退出应用仍停止监听。

## 防回归措施

`TestMobilePageProjection` 覆盖超过帧上限的工具输出，`TestMobilePageByteBudget` 覆盖长文本的分页方向和边界，`TestMobileLargeMessageParts` 和 `TestMobileMessageContinuation` 检查多字节正文重组、过期版本和授权，`TestPairingControllerStartRefreshStopAndRestart` 验证关面板后旧二维码失效且已有会话仍可访问。
