# 018 - 电脑后台重启后丢失已配对手机

- **日期**：2026-12-28
- **级别**：P1
- **领域标签**：`chatbridge`、`daemon`
- **涉及文件**：`internal/chatbridge/session_store.go`、`internal/daemoncmd/pairing.go`、`internal/app/pairing_ui.go`

## 现象与影响

桌面后台重启后设备列表归零，手机拿原有凭据访问会收到 401 并清除本地凭据。只退出窗口时，留在后台的服务也会停止监听，重新打开应用后需手动进入配对面板。

## 根因分析

手机持久保存了会话，但电脑端验证会话所需的摘要只存在于进程内。原有测试只验证同一个控制器停止再启动时能重连，未覆盖重新创建控制器。监听启动还依赖打开配对面板。

## 修复

本机后台在签发和撤销时同步更新私有设备文件，保存令牌摘要、授权顺序、设备资料和原监听端点。写入失败时回滚内存变更。一次性二维码不落盘。后台启动和窗口重新连接时，只在本机原 Tailscale 端点恢复监听。没有已配对设备时不启动监听。旧版已遗失的授权需重新扫码。

## 防回归措施

- `TestPairingPersistentRestart` 使用全新控制器和原手机凭据发起 HTTP 请求，覆盖原端口恢复、未用码作废、离线设备可见和换端口失效。
- `TestPairingPrivateStore` 和 `TestPairingStoreFailure` 覆盖设备淘汰、双端撤销、文件权限、损坏和写入失败。
- `TestPairingWindowResumeWithoutPopover` 验证窗口未打开配对面板时的恢复和退出顺序。
