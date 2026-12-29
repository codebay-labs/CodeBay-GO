# 024 - Android 配对后聊天请求在主线程执行，持续显示离线

- **日期** 2026-12-29
- **级别** P1
- **领域标签** `android`、`chatbridge`
- **涉及文件** `android/src/main/java/com/codebay/chat/core/Routing.kt`、`ChatViewModel.kt`、`ui/Screens.kt`

## 现象与影响

手机完成配对后持续重连，会话列表为空。个人页同时出现橙色离线提示和绿色已连接标记。Android 14 模拟器连接本地 Go 中继和桌面隧道时，服务端收到配对与直连能力探测，没有收到会话列表请求。

## 根因分析

配对和直连探测显式切换到后台线程，日常聊天则通过 `viewModelScope.launch` 在主线程调用 `BridgeTransport`。挂起函数直接执行阻塞式网络调用会触发 Android 的主线程网络限制。异常被统一处理为离线。原 JVM 互通测试没有 Android 主线程限制，模拟 HTTP 夹具也没有检查线程。

另一个竞态出现在粘贴新链接时。旧请求仍在等待响应，新配对沿用旧刷新标记，首次刷新可能被跳过。旧请求迟到的 401 还会清除新配对凭据。

## 修复

在生产传输层用 `withContext(Dispatchers.IO)` 执行阻塞调用，返回后由原协程更新界面。新会话重置旧任务的忙碌标记，并按会话代次忽略过期错误。离线状态不再拼接已连接文案。

## 防回归措施

- `ChatCheck.pairedInboxRunsOffMainThread` 从扫码入口触发首次加载，模拟 HTTP 夹具拒绝主线程网络访问，并区分未鉴权探测和已鉴权请求。
- `PairingLifecycleTest.lateUnauthorizedInboxCannotClearNewLinkPairing` 在新配对成功后释放旧请求的 401，检查新凭据和列表。
- Android 14 模拟器使用本地隔离的 Go 中继、桌面隧道和模拟会话数据复测，确认配对后实际到达 `GET /v1/inbox`。
