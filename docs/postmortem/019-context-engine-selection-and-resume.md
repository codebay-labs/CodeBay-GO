# 019 - 上下文引擎切换错误使用发起端设置、旧协议被切到内置引擎、首启失败未拦截及续接绑定写入非原子

- **日期**：2026-12-29
- **级别**：P1
- **领域标签**：`acp-lifecycle`、`ssh-remote`、`channels-hub`
- **涉及文件**：`internal/remotessh/bridge.go`、`internal/daemoncmd/run.go`、`internal/app/settings_bili.go`、`internal/app/channels_driver.go`、`internal/app/channels_modals.go`、`internal/app/channels_options.go`、`internal/channels/hub.go`、`internal/channels/store.go`、`internal/channelsapi/driver.go`、`internal/acpservice/service.go`

## 现象与影响

内置上下文引擎接入后存在四类阻塞问题：远端成员按发起端机器的引擎设置选择引擎，可能覆盖执行端配置；未显式传 `context_engine` 的旧客户端在 daemon 端被读取当前设置并切到内置引擎，破坏旧协议兼容；首次启用超长上下文时若执行端设置未加载或写入失败会被静默忽略，界面显示已启用但实际仍走旧引擎；切换引擎后已有会话续接没有持久记录原引擎，可能丢压缩引用或静默换引擎，且会话 ID 与引擎分两步写入、错误被忽略，引擎写失败时新 ID 仍落库，重启后内置会话会按未记录老会话回退旧引擎。

## 根因分析

- 引擎选择分散在发起端与 daemon，执行端设置读取不完整，写入错误被忽略且仍继续启用流程。
- 会话与引擎的绑定只存在于当前进程内存，重启或切换设置后只能按当前设置推断。
- 旧协议缺少 `context_engine` 字段时 daemon 自行补了默认值，违反“缺省保持旧路径”的兼容约定。
- 会话续接绑定先写 `channel_known_sessions` 的会话 ID，再单独写引擎且忽略错误；即使引擎写失败仍继续 `UpdateTopicMemberSession`，留下无引擎记录的 ID，重启后被当作老会话切回旧引擎。

## 修复

- 统一由执行端设置决定新会话引擎：远端桥接通过执行端 `settings.get` 读取并校验 `context.engine` 能力，旧 daemon 明确提示升级；daemon 不再为缺省引擎的旧请求注入设置；GUI/本地/远端启动入口均显式传 `context_engine`，仅 `builtin` 才要求能力位。
- 首次启用引擎默认选择改为失败关闭：设置未加载、本地写失败、远端读取/写入失败均报错并停止启用，覆盖成员开关、成员新增编辑和档案保存。
- 会话持久记录实际引擎：hub 续接时从存储读取随回合传给 driver；driver 对已有会话校验并按记录沿用原引擎（未记录的老会话回退旧引擎），新会话使用执行端当前设置；记录无效时明确报错要求重置，不清历史、不丢引用。
- 会话 ID 与引擎记录合并为同一 SQLite 事务（`Store.UpdateTopicMemberSessionWithEngine`）：事务内写 topic 成员绑定与 known sessions 引擎，任一失败整体回滚，原有绑定与记录保持不变；GUI 与 daemon 共用 `Hub.OnSessionIDWithEngine`，写入失败时调用 `FailAttempt` 明确报错并停止本轮，不更新内存会话 ID，避免留下可错误续接的绑定；已有非空引擎记录不被后续事件改写。
- 设置页文案说明切换只影响新会话、已有会话保持原引擎且不删除历史与压缩引用，bill 压缩内容暂无法无损迁移。

## 防回归措施

- `TestBridgeUsesExecutorContextEngineSetting`、`TestBridgeUsesExecutorBuiltinWithCapabilityCheck`、`TestBridgeContextEngineSettingsReadFailureAndOldDaemon`、`TestBridgeResumesWithRecordedContextEngine`
- `TestHubResumeCarriesRecordedContextEngineAcrossRestart`、`TestHubResumeLeavesPretrackingSessionForLegacyFallback`
- `TestEnsureContextEngineDefaultFailsClosedWhenSettingsUnloaded`、`TestEnsureContextEngineDefaultWritesBuiltinAndPreservesExistingMembers`、`TestEnsureContextEngineDefaultReportsLocalWriteFailure`、`TestEnsureContextEngineDefaultUsesRemoteExecutorSettings`
- `TestDaemonDriverFailsClosedWhenEngineSettingUnavailable`、`TestDaemonDriverRejectsInvalidRecordedEngineOnResume`、`TestResolveChannelContextEngine`
- `TestSessionEngineWriteFailureRollsBackResumeBinding`（SQLite 触发器只拒绝带引擎值的写入，验证失败后不落新 ID、旧绑定保留，重开数据库重启后仍按原会话与原引擎续接）
