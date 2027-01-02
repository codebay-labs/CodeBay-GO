# 040 - 发送消息同步等待 Daemon 导致窗口卡顿

- **日期**：2027-01-02
- **级别**：P1
- **领域标签**：`mygo-ui`、`channels-hub`、`ipc`
- **涉及文件**：`internal/app/channels_ui.go`、`channels_send_async.go`、`channels_async_refresh.go`、`channels_driver.go`、`channels_catalog_async.go`

## 现象与影响

用户点击发送时偶发鼠标转圈，窗口无法及时响应。隔离 Daemon 将 `channels.send` 延迟 450ms 后，真实 Composer 点击加首帧耗时 478.5ms，稳定复现 UI 等待后台的问题；真实环境中的网络或磁盘延迟更长时会进一步放大。未通过发送真实用户消息或调用付费模型复现。

## 根因分析

原 Composer 在点击回调中同步读取群聊、创建/更新话题、发送消息，然后同步全量刷新会话列表、最新消息、成果、知识及话题串统计。后台消息事件虽通过 `a.post` 回到窗口线程，却在回调中再次执行同步 RPC。控制链接串行化请求，哪怕发送调用移到后台，随后在窗口线程读消息也会等待同一调用锁。成员模型元数据在窗口线程同步写缓存是另一个同类路径。

## 修复

发送操作捕获目标、草稿、附件和引用，在后台执行真实 Daemon RPC；窗口只显示发送中状态并在收到真实消息回执后更新时间线。单话题只允许一个在途发送，失败保留草稿；新话题已创建而发送失败时保留真实话题及草稿。事件刷新采用单飞合并、后台读取，窗口线程仅应用快照；按目标/epoch 防止迟到快照覆盖新选择。流式增量补全较旧的持久化快照，已完成消息不被迟到增量覆盖。成员目录模型选项按内容去重后后台缓存。未增添网络协议或改动执行权限。

## 防回归措施

- `TestChannelSendDoesNotBlockWindow`：真实按钮注入发送延迟，检查点击和首帧耗时。
- `TestChannelSendSlowRefreshAndSwitchKeepsNewDraft`：消息刷新被阻塞时仍可切换话题，旧回调不覆盖新草稿。
- `TestChannelSendFailureKeepsDraftAndPreventsDoubleSend`：失败提示、原草稿保留、拒绝重复发送。
- `TestChannelSendLongTimelineResponsiveness`：180 条合成消息及 1080 条工具记录的大时间线；并验证图片、串内发送、忙碌队列、自动命名等已有功能。
