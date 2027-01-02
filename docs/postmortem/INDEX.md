# 故障复盘索引（Postmortem Index）

> **强制规则**：修改下列领域代码前，必须先查阅对应编号的复盘文档，避免重复引入历史事故。修复 P0/P1 竞态、状态丢失、崩溃或 CI 随机失败后，必须按 [TEMPLATE.md](TEMPLATE.md) 新增复盘并登记到本表。

| 编号 | 标题 | 领域标签 | 涉及模块 | 一句话教训 |
|---|---|---|---|---|
| [001](001-render-oom-concurrent-lock.md) | `tools/dev/render` 并发执行引发 24GB 内存 OOM 与桌面卡死 | `render-oom`, `ci-flaky` | `tools/dev/render`, `Makefile` | 日常验证禁止全量 `make render`，仅按帧运行且严格串行加锁 |
| [002](002-mygo-beta14-goroutine-ui-context.md) | 后台回调跨 goroutine 写 UI 引发 panic 与事件丢失 | `mygo-ui`, `ci-flaky` | `internal/app` | `mygo beta.14` Context 栈非线程安全，后台回调一律走 `a.post` 回 UI 线程 |
| [003](003-mygo-reactive-key-remount-focus-loss.md) | 响应式 Key 含临时加载标志导致整页重挂载、掉焦与滚动丢失 | `mygo-ui`, `channels-hub` | `internal/app` | 响应式 Key 只放可见内容，输入框与滚动容器避免随后台扫描重建 |
| [004](004-acp-fail-close-race.md) | ACP 失败路径提前关闭子进程导致 `onExit` 吞掉失败态 | `acp-lifecycle`, `ci-flaky` | `internal/acpservice` | 终止路径必须先置终态并广播失败，再关闭子进程 |
| [005](005-remotessh-subscribe-and-late-callback.md) | 远端 SSH 订阅竞态与晚到回调污染成员状态 | `ssh-remote`, `channels-hub` | `internal/remotessh`, `internal/channels` | 必须等待 `events.subscribe` 确认后再派发，按 `attempt` 过滤晚到回调，广播状态带显式 `Reason` |
| [006](006-cron-mcp-ticket.md) | 过期的群聊回合仍能创建定时任务 | `channels-hub`、`acp-lifecycle` | `internal/channels/mcp.go`、`internal/channelmcp/bridge.go`、`internal/acpservice/service.go` | 定时任务操作必须同时校验成员、话题、消息编号和执行 ID。 |
| [007](007-snapshot-cancel.md) | 开始快照采集期间取消仍然派发 | `channels-hub`、`ssh-remote` | `internal/channels/hub.go` | 阻塞操作返回后重新检查执行 ID。 |
| [008](008-rewind-restore-failure.md) | 回滚失败后仍清除历史并重跑 | `channels-hub`、`ssh-remote` | `internal/channels/edit.go`、`internal/channels/lease.go` | 工作区恢复成功后才能提交消息回退并重跑。 |
| [009](009-cron-overlap.md) | 定时任务只在投递期间防重叠 | `channels-hub`、`cron` | `internal/cron/scheduler.go`、`internal/daemoncmd/run.go`、`internal/channels/cron_activity.go`、`internal/channels/hub.go`、`internal/channels/lease.go`、`internal/channels/mcp.go`、`internal/channels/types.go` | 防重叠要覆盖一次投递所触发的完整协作。 |
| [010](010-snapshot-write-lease.md) | 结束快照混入下一位成员的改动 | `channels-hub`、`ssh-remote` | `internal/channels/hub.go` | 在释放写入权之前采集并记录结束快照。 |
| [011](011-duplicate-ui-editor-component.md) | 机器人档案另写简化编辑弹窗，未复用已有成员配置组件 | `mygo-ui`、`channels-hub` | `internal/app` | 新增入口前先排查现有组件，禁止重复造弹窗/表单/功能；通过模式参数扩展复用唯一实现 |
| [012](012-scrollview-reset-on-reactive-rebuild.md) | 响应式重建下无状态 ScrollView 导致状态更新时滚动条回跳顶部 | `mygo-ui`, `ci-flaky` | `internal/app` | 响应式子树内的 `ui.ScrollView()` 必须通过 `.TrackScroll(a.scrollState("<稳定key>"))` 绑定持久化 `*ui.ScrollState` |
| [013](013-workspace-card-inconsistent-pane-backgrounds.md) | 主内容卡片内子页面与右侧栏各自硬编码背景色导致 header / body / dock / footer 色差割裂 | `mygo-ui` | `internal/app` | 非编码页面按群聊双区对齐：①左列表=`p.Drawer`、②主内容=`workspaceContentGround(p)`，由 `workspaceCardGround()`/`SettingsGround`/`SettingsSide` 在根部响应式绘制，子区域透明继承；编码工作区保留原终端/山水/编辑器样式 |
| [014](014-dsh-bili-output-budget-collapse.md) | `dsh` 开启 `billion-context` 后输出预算塌缩至 1024 及 `llm-pi-ai` 补丁整块覆盖 | `acp-lifecycle` | `internal/bilicontext` | 托管代理注入 `BILI_LAUNCHER_MODEL_MAX_OUTPUTS`，`dsh` 优先走 `BILLION_CONTEXT_ATTACH` 原生插件并避免重复挂载/覆盖用户配置，降级路径完整克隆 `llm-pi-ai` `yaml.Node` |
| [015](015-mobile-chat-ipc-frame.md) | 手机话题消息超过 IPC 帧上限 | `channels-hub`、`chatbridge` | `internal/channelsapi`、`internal/chatbridge` | 手机分页在 IPC 编码前精简字段，关面板只撤销未用码并保留已配对连接 |
| [016](016-managed-context-window.md) | 超长上下文误报与 agy 窗口回退 | `acp-lifecycle`、`channels-hub` | `internal/bilicontext`、`internal/acpservice`、`internal/app` | 按会话和时间匹配最后一次主请求，保留 ACP 计量基线，声明 agy 模型窗口 |
| [017](017-agy-parallel-fold.md) | agy 并行工具批次折叠后丢失首项签名 | `acp-lifecycle`、`bilicontext` | `internal/bilicontext` | 带签名的并行调用应整组保留或折叠，旧会话只恢复可验证的原始调用与结果 |
| [018](018-phone-pairing-restart.md) | 后台重启后丢失手机配对 | `chatbridge`、`daemon` | `internal/chatbridge`、`internal/daemoncmd`、`internal/app` | 持久化授权摘要，在原端点恢复已配对连接，一次性码仅在内存中保留 |
| [019](019-context-engine-selection-and-resume.md) | 上下文引擎切换错误使用发起端设置、旧协议被切到内置引擎、首启失败未拦截及续接绑定写入非原子 | `acp-lifecycle`, `ssh-remote`, `channels-hub` | `internal/remotessh`, `internal/daemoncmd`, `internal/app`, `internal/channels`, `internal/channelsapi`, `internal/acpservice` | 引擎选择必须以执行端设置为准、旧协议缺省保持旧路径、首启失败关闭，会话 ID 与引擎原子持久化，按会话记录原引擎保证续接不丢引用 |
| [020](020-phone-relay-e2ee-handshake-and-close.md) | 手机中转 E2EE 握手失败与响应被提前截断 | `relay`, `android`, `ci-flaky` | `android/.../RelayE2ee.kt`, `internal/relay/server.go` | 客户端帧必须设置 MASK 位并支持完整分片/控制帧；中转关闭手机流前必须先刷出已入队响应，短时满队列有界等待，桌面隧道心跳保活 |
| [021](021-android-repair-clears-pairing.md) | Android 重新配对提前清空旧授权导致重复设备记录 | `chatbridge`, `android` | `android/.../ChatViewModel.kt`, `android/.../Bridge.kt`, `internal/chatbridge/pairing.go` | 进入配对流程与重新配对不得清空旧凭据或先撤销远端授权，仅在匹配桌面轮换且本地保存成功后替换；异桌面不发旧令牌 |
| [022](022-pairing-pending-token-rotation.md) | 配对轮换提前撤销旧令牌导致跨端丢授权与重复设备 | `chatbridge`, `android` | `internal/chatbridge/pairing.go`, `internal/chatbridge/session_store.go`, `internal/chatbridge/server.go`, `android/.../PairingLifecycleTest.kt` | 同设备重配先挂待定令牌并保留旧授权，首次鉴权或再次出示待定令牌时原子提交，丢响应仍保留手机持有的授权，撤销覆盖待定令牌 |
| [023](023-pairing-multi-route-resume-and-fingerprint.md) | 三路配对丢桌面指纹与恢复监听误发二维码 | `chatbridge`, `android`, `daemon` | `internal/chatbridge`, `internal/daemoncmd`, `internal/app`, `android/.../Bridge.kt`, `SessionStore.kt`, `ChatViewModel.kt`, `ChatRepository.kt` | 未固定线路也持久化桌面指纹但 proof 仅发原端点或已固定线路；恢复/重连只同步线路不签发新码，独立模式与 Tailscale 互切保留授权 |
| [024](024-android-chat-main-thread.md) | Android 配对后持续离线 | `android`、`chatbridge` | `Routing.kt`、`ChatViewModel.kt` | 阻塞网络访问统一切到 IO 线程，旧请求不得清除新授权 |
| [025](025-member-profile-copy-sync-and-handle-lifecycle.md) | 成员与档案复制误改原对象、@Handle 可变、重启自动重绑及 `daemonBacked` 绕过 Hub | `channels-hub`、`mygo-ui`、`acp-lifecycle` | `internal/channels`、`internal/channelmcp`、`internal/channelsapi`、`internal/app` | Handle 自动生成且三层不可变，复制彻底解耦并切换弹窗，迁移仅一次且覆写由 Store 重算，档案变更级联重置会话，所有写入经 Daemon RPC |
| [026](026-builtin-context-budget-and-storage.md) | 内置引擎长对话超限与跨会话暂停折叠 | `acp-lifecycle`、`channels-hub` | `internal/contextengine`、`internal/acpservice`、`internal/app` | 纯对话与工具共用可恢复计划，原文与引用原子持久化，按请求重试并保留原生压缩兜底，压缩前提示模型，按提问补回原文 |
| [027](027-context-retrieval-loop.md) | 长编码任务重复检索与会话切换后旧内容可见 | `acp-lifecycle` | `internal/contextengine` | 仅检索当前计划及候选，切换提供方时失效旧状态；按任务去重和限制恢复量，保留代码位置与修订顺序 |
| [028](028-mobile-duplex-rpc.md) | 移动端长连接阻塞与 TLS 并发写入风险 | `chatbridge`、`android`、`daemon` | `v2.go`、`RelayE2ee.kt`、`RpcSocket.kt` | 业务调用有界并发，数据帧单写，TLS 记录生成与发送串行，换线保留逻辑写入键 |
| [029](029-member-editor-background-remount.md) | 后台刷新关闭成员头像与权限菜单 | `mygo-ui`、`channels-hub`、`ci-flaky` | `internal/app` | 通知序号仅唤醒而不作为成员编辑器结构身份，局部字段按真实变化更新；测试夹具补齐 daemon Agent RPC |
| [030](030-daemon-data-owner-upgrade.md) | 跨版本 Daemon 重复打开同一数据目录 | `daemon-core`、`sqlite`、`mygo-ui`、`upgrade` | `internal/app`、`internal/daemoncmd`、`internal/lock` | 锁绑定数据目录而非 socket，兼容历史锁；旧服务忙或身份未知时安全阻塞，不自动创建第二 writer 或停旧任务 |
| [031](031-context-mitm-http-framing.md) | 内置上下文 MITM 导致 Codex workspace discovery 失败 | `acp-lifecycle`、`ssh-remote` | `internal/contextengine`、`internal/contextlaunch`、`internal/acpservice` | TLS 正确分帧，控制面原样转发、鉴权及目的地隔离，窗口以真实执行端为准 |
| [032](032-remote-host-lifecycle.md) | 已移除 SSH 主机被历史档案重新注册 | `ssh-remote`、`acp-lifecycle` | `internal/hostrouter`、`internal/app`、`internal/daemoncmd` | 明确注册才可执行，撤销推进 attempt，停用保留历史，远端停止仅已证所有权，不误停共享 daemon |
| [033](033-cold-workspace-reconnect-storm.md) | Git/Explorer 冷启动卡顿与 SSH 重连风暴 | `mygo-ui`、`ssh-remote`、`git` | `internal/app`、`internal/hostrouter`、`internal/rpc` | 异步缓存及工作区保存，每主机有界后台请求、单 flight 退避、截止时间，真实进度与合并任务栏 |
| [034](034-ssh-read-data-plane.md) | 基础文件/Git 读取被远端 daemon 部署阻塞 | `ssh-remote`、`git`、`mygo-ui` | `internal/hostrouter`、`internal/files`、`internal/gitapi`、`internal/app` | 本机授权、共享 SSH 连接、闭集只读分流，有界取消；写入与运行态单一 daemon 协调 |
| [035](035-ssh-checking-stale-clock.md) | SSH checking 耗时不增长及控制通道失败 | `ssh-remote`、`mygo-ui` | `internal/hostrouter`、`internal/app` | 真实 attempt 时间和实例 epoch、终态过滤；SSH master 活性不等于 channel 可用，单次有界探测保留诊断 |
| [036](036-component-upload-failure-and-budget.md) | 远端组件校验失败被误判为需要重传 | `ssh-remote` | `internal/hostrouter`、`internal/app` | hash异常不上传、单次上传后验证、独立有界升级预算与准确进度 |
| [037](037-cascader-fixture-home-lifecycle.md) | 模型选择器测试后台 RPC 与临时 HOME 清理竞态 | `mygo-ui`、`ci-flaky` | `internal/app/cascader_cover_test.go` | 渲染前显式绑定隔离测试 daemon，保留所有界面断言与重复回归 |
| [038](038-mesh-replication-partition-and-authorization.md) | Mesh 分区复制冲突、双执行风险及授权撤销 | `channels`、`mesh`、`chatbridge`、`android` | `internal/channels`、`internal/mesh`、`internal/daemoncmd`、`android` | 原子事件与冲突分支、owner 隔离、签名目录、节点间故障恢复、手机防回退与安全离线队列 |
| [039](039-desktop-operation-scope.md) | 新版操作入口与实际作用范围不一致 | `mygo-ui`、`channels-hub`、`git` | `internal/app` | 确认回调绑定显示对象，匹配批量操作与全部操作分开，所有提交入口统一核对真实暂存范围 |
| [040](040-channel-send-ui-thread-block.md) | 发送消息同步等待 Daemon 导致窗口卡顿 | `mygo-ui`、`channels-hub`、`ipc` | `internal/app` | 发送与事件读取均离开窗口线程，单飞合并快照，失败保留草稿并防止重复发送 |
| [041](041-ui-legacy-import-boundary.md) | 桌面 UI 拆分扩大旧领域包依赖，触发 CI 架构门禁 | `mygo-ui`、`architecture`、`ci` | `internal/app`、`internal/protocol` | 共享 DTO/模式、领域适配函数与纯 UI 分离，不提高预算 |
