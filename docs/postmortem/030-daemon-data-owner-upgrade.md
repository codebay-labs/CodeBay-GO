# 030 - 跨版本 Daemon 重复打开同一数据目录

- **日期**：2026-12-31
- **级别**：P0
- **领域标签**：`daemon-core`、`sqlite`、`mygo-ui`、`upgrade`
- **涉及文件**：`internal/app/app.go`、`internal/app/daemon_probe.go`、`internal/app/daemon_ui.go`、`internal/app/settings_view.go`、`internal/daemoncmd/run.go`、`internal/lock/daemon_owner.go`

## 现象与影响

旧版本仍保留 Agent 会话，新版 UI 启动后生成版本专用 socket 并启动另一 Daemon。现场只读检查证实两个进程的 `channels.sqlite`、`session-index.sqlite`、`contextengine/context.sqlite` 与相应 WAL/SHM 均为同一 inode，且两个 Daemon 能独立响应 RPC。违反架构 Single Writer；虽然尚未确认数据损坏，但 JSON 配置整块写入、SQLite 事务、定时任务、会话恢复及外部频道消费者都面临重复或覆盖风险。

同次升级观察到启动期 `local daemon is unavailable`、SSH 端口暂不可用、工作区保存和 Git 扫描超时。启动错误来自安装托盘时抢先读取配置；SSH 端口后续恢复，不能将所有超时直接归因于数据库争用。

## 根因分析

旧实现按 socket basename 获取独立运行锁，并在发现不兼容旧进程仍运行时回退至版本专用 socket。所有后端存储仍通过同一 DataDir 打开，socket 切换不能隔离业务数据；旧版 `daemon.shutdown` 不提供原子“仅空闲时停止”保证，因此不能通过客户端先读状态再自动停止来安全升级。此外 `settingsLoadOnce` 在后台还未连接时返回错误并创建空配置快照。

## 正确修复

- 在打开任何 Store、SQLite、会话或后台服务前获取业务数据目录的独占 owner lock；锁覆盖同一目录的路径别名，且在关闭全部服务后释放。兼容保留默认旧锁及已有历史 runtime lock，失败时按反向顺序释放已取得的锁。独立 data/runtime 目录互不阻塞；同一 runtime 中无法从旧版锁获知其数据目录时保守拒绝。
- UI 只允许选择零个或一个兼容服务，多个服务或无法完成握手的旧服务明确阻塞。通过 `daemon.singleWriter` LocalOnly 能力标记确认旧版是否实现了新所有权规则；不再自动创建不同 build socket，不自动关闭或删除未知历史服务。
- 离线重试与重启共用同一检查，启动后再次确认唯一兼容服务才恢复连接；避免失败回退时误接管旧版本。显式正常重启仍保留已确认的原流程。
- 启动期间没有有效 Daemon RPC 时延迟设置读取，不生成假错误或空配置。

## 防回归措施

- `TestDaemonOwnerRejectsLegacyDefaultAndBuildLocks`、`TestDaemonOwnerDataDirectoryNotSocketIdentity`、`TestDaemonOwnerSameDataThroughSymlink`：覆盖旧锁、跨 socket/runtime 同数据拒绝、独立环境和锁释放。
- `TestChooseLocalDaemonBlocksLegacyWithoutStoppingIt`、`TestChooseLocalDaemonBlocksTwoLiveOwners`、`TestChooseLocalDaemonUsesOneCompatibleBuildOwner`、`TestProbeDaemonTreatsUnknownHandshakeAsLive`、`TestDaemonStartupAndRetryFailClosedOnLegacyOwner`：覆盖兼容协商、旧服务保留和启动门禁。
- `TestSettingsLoadDuringDaemonStartupDoesNotSeedEmptySnapshot`：避免托盘首次绘制时错误读取配置。
- 对已经运行的旧版进程，补丁无法追溯取得新锁；必须先让用户保存旧任务并安全收敛现场进程，再启动修复版。禁止删除正在使用的锁/socket 或强制终止未知任务。
