# CodeBay Go — 项目规则

## 语言

- 回复、提交信息、文档：中文。
- 代码注释：英文；界面文案走 `t("中文", "English")`。

## 文案与示例脱敏（硬性）

- 界面文案、Placeholder、提示说明、示例、代码注释、文档与渲染夹具中，严禁出现个人本地路径（如 `/Users/<用户名>`）、公司名、业务项目名或内部代号、私有主机名。
- 所有示例统一使用通用中性占位名（如 `backend/api`、`frontend/web`、`my-app`、`dev-server`）。
- 修改文案或新增示例时注意扫描非测试源码确认无泄漏。

## Daemon 单源与薄客户端（Phase 3/4 规则）

- **Daemon 是唯一业务核心**：本机与 SSH 远端共用同一套 `internal/hostrouter`、`git.*`/`files.*`/`lsp.*`/`vfs.*`/`channels.*`/`quota.*`/`ai.*` RPC；`internal/app` 只做 UI 状态、视图与 RPC 客户端，禁止直连 SQLite/Store/Hub、直接起 SSH/PTY/LSP/文件进程，或直接读写项目业务文件。新增能力先设计协议 DTO + RPC 方法 + 元数据，再实现 daemon 服务，最后接 UI。
- **所有 RPC 必须显式声明元数据**：用 `RegisterWithMeta`（`LocalOnlyMeta` / `PublicMeta` / `ScopedMeta` / `ScopedAnyMeta`，按需 `.HostRouted()`），`newHandler` 末尾必须 `ValidateAllMeta() == nil`。新增/修改方法后同步更新 `meta_test.go` 的 public/high-risk 列表；非 LocalOnly 方法会进入 `docs/openrpc.json` 与 Android `GeneratedRpc.kt`，变更契约后用 `UPDATE_V2=1 go test ./internal/daemoncmd -run TestV2Contract` 重生并在提交中带上生成物。
- **Middleware 顺序固定为 `AuthMiddleware → HostRouteMiddleware → IdempotencyMiddleware`**（`chain[0]` 最外层）。`AuthMiddleware` 默认拒绝（缺 `CallerContext`/未声明元数据 `unauthorized`，非本机 `LocalOnly` `local_only`，配对设备缺 scope 或 `scope_rev` 不匹配 `forbidden_scope`）；本机桌面经 Unix Socket 为 `CallerLocalIPC`，远端 tunnel 走 `--daemon-stdio`（远端亦为 `CallerLocalIPC`），`CallerOptionalToken` 仅用于兼容旧 loopback/WS 链路，不能作为配对设备直连身份。
- **`host` 参数与 routing**：只有声明 `.HostRouted()` 的方法由 `HostRouteMiddleware` 剥离 `params.host` 并路由到 HostRouter（空 host = 本机）；自行解释 `host` 的方法（如 `quota.snapshot`、`agent.options`）不得标 `HostRouted`。本机专属管理动作（`hosts.*`、`vfs.*`、配对管理、凭据/密钥写入、`git.run`）保持 `LocalOnly`。断连/远端不可达/重连中一律映射 `host_unavailable`（`data.reason` 说明），不得伪装成功或回退直读本地。
- **HostRouter**：SSH master、远端 daemon 同步/安装/重启、密码质询与 keychain、心跳/退避重连、进度/日志事件、channel 远端能力、隧道统一在 `internal/hostrouter`；晚到回调按 `attempt` 过滤，`events.subscribe` ACK 后才派发，密码质询按 `challenge_id` 校验、取消后不重弹（`declined`），直到显式 `hosts.connect/retry`。不要在其他包再写第二套 SSH/转发/密码逻辑。
- **SSH 只读数据面**：授权后的 `files.listDir/stat/read/preview` 通过同一 SSH master 的独立 SFTP channel，`protocol.IsSSHDataGitRead` 白名单通过受限的远端只读 Git argv；`git.repos` 走 SFTP 有界发现。此路径不依赖远端 daemon 的安装、架构检查或启动。写入、递归文件搜索、Git 操作及 stash 元数据、Agent/PTY/LSP/MCP 等仍由所属 daemon 处理。每主机单一读操作、全局有界、失败冷却、精确取消；禁止 UI 自起 SSH、任意 shell、读路径自动降级本机或启动第二 writer。
- **LSP/VFS/文件/Git**：语言服务器进程与安装、远端共享目录挂载均由 daemon 管理（`lsp.*`、`vfs.*`）；app 只通过 RPC、`lsp.*`/`vfs.status.changed` 事件和 `protocol` 类型工作。远端产生的 `lsp.*` 事件由 HostRouter 带 `payload.host` 转发到本机事件总线。
- **arch_guard 棘轮只紧不松**：`internal/app/arch_guard_test.go` 中的禁止 import / 禁止调用 / 字面量 / `legacyImportCaps` / `os.*` 与 `exec.Command` 上限只能随迁移下降，新增/放宽必须在评审说明理由。迁移一个包后立即把其从 cap 清零并加入 banned，不要留双轨（复盘 011）。

## 编译（硬性）

- **每次改动之后都要把 app 编译好**：执行 `make build`，确认 `build/<os>-<arch>/` 里的包是最新的。
- 只改文档、注释、测试也要跑一遍，确认能编译通过，不能以「只改了文案」为由跳过。
- 编译失败必须在回复里写明失败原因与报错，不得声称已改好。
- 用户会直接打开 app 验收，所以交付前的包必须包含最近一次改动。
- `make build` 就是 `go tool mygo build`：窗口与 daemon 已合并成同一个二进制（`--daemon` 分流），不再有 `make helper` 或随包资源。

## 验证

- **禁止全量单测**：`make test`、`go test ./...`、不带 `-run` 过滤的包级全量（尤其 `./internal/app/`，约 400 秒）都不允许日常跑——时间太久，且含存量 flake（`TestEnsureSSHMasterReusesLiveMaster` 全量必超时）。
- 只跑与改动相关的包/用例：如 `GOTOOLCHAIN=auto go test ./internal/channels/ -count=1`、`GOTOOLCHAIN=auto go test ./internal/app/ -run 'TestChannel|TestAgent' -count=1`（前缀按改动面选）。
- 确需全量时先征得用户同意，并加 `-skip TestEnsureSSHMasterReusesLiveMaster`。
- 改动后编译照「编译（硬性）」节执行。
- `make render` 无窗口渲染截图到 `/tmp/codebay-go-*.png`。**禁止全量跑它做日常验证**，见下节。

## 渲染截图（硬性）

- 全量 `make render` 一次渲染 50+ 张 2560×1640 PNG，约 60–70 秒，CPU/内存/磁盘同时吃满。2026-12-07 事故：验证循环里多个 render 并发（bash 超时被转后台后下一轮又起新实例），24GB 机器被顶到 Jetsam 边缘、WindowServer 合成 fence 超时，整个桌面卡死近两小时；卡在 write() 近两小时的实例是 IO 饥饿的受害者，`tools/dev/render` 自身没有重试逻辑，重复拉起来自会话侧循环。
- 日常验证只跑受影响单测 + `make build`，不跑 render，也不跑全量单测（见「验证」节）。
- 确需核对 UI 时只跑受影响的帧：`make render ONLY=agent,history` 或 `go run ./tools/dev/render -only agent,history`（名字 = `/tmp/codebay-go-<名字>.png` 的 `<名字>`）。
- 同一时刻只允许一个 render 实例：Makefile 已加 `/tmp/codebay-render.lock` 锁，第二个实例直接退出；不得绕锁、不得后台并发、失败一次就停、不自动重试。
- 跑任何 render 前先看内存余量：OrbStack、DataGrip 等大内存常驻在跑时最容易把 24GB 顶满。

## 工作树与磁盘限制

- 每仓库 `.codebay-worktrees/` 下由 CodeBay 管理的受管工作树默认最多 3 棵（以同仓库主树目录为基准，不计主树及用户自建的普通工作树；从普通/受管附加工作树或嵌套目录调用也按主树判定）。由 `internal/gitwrite` 的 `AddWorktree` 在公共创建路径按仓库串行计数与创建，超限直接报错且不自动删除已有工作树；远端 daemon 与本机走同一限制。
- 默认复用已有受管工作树与验收树，禁止通过换后缀等方式另建树绕过上限；同一验收树上的构建/测试必须串行执行；磁盘不足时先停下回报。
- 不得自动清理用户共享的 Go 构建缓存（如 `GOCACHE` / `go-build`），也不得自动删除其他成员的工作树。
- 该限制只约束 CodeBay 自动创建工作树的产品路径，不覆盖手动 `git worktree add` 等 git 命令。

## 故障复盘（Postmortem，强制）

- **改前必查**：修改 `internal/app`、`internal/daemoncmd`、`internal/hostrouter`、`internal/lspapi`、`internal/vfsapi`、`internal/channelsapi`、`internal/channels`、`internal/acpservice`、`internal/gitapi`/`gitwriteapi`、`tools/dev/render` 等核心模块前，必须先查阅 [docs/postmortem/INDEX.md](docs/postmortem/INDEX.md) 并阅读对应领域的复盘文档（至少 002/003/004/005/006/007/011/012/013/015/025），避免重复引入历史事故。
- **修后必写**：凡修复 P0/P1 竞态、状态丢失、崩溃或 CI 随机失败（flake），提交前必须按 [docs/postmortem/TEMPLATE.md](docs/postmortem/TEMPLATE.md) 新增或更新复盘文档并登记到 `INDEX.md`。
- **禁止重复造组件或功能（见复盘 `011`）**：新增 UI 入口、弹窗、表单或业务流程前，必须先检索仓库里是否已有同类实现；优先通过模式/配置参数扩展复用单一实现，避免同一能力出现两套 UI 或两套状态路径。

## CI 高发错误（详见 `docs/postmortem/INDEX.md`）

- **主内容卡片背景单一真相源（见复盘 013）**：非编码页面（私聊、群聊、项目、Git、档案、定时任务等）以群聊为基准分左右两区：①左侧列表=`p.Drawer`、②右侧主内容=群聊消息区 `workspaceContentGround(p)`（亮 `mixColor(Canvas,Surface,.42)` / 暗 `Canvas`）；②内 header/正文/分栏/右侧 dock/footer 同属 `workspace-card-surface` 整体透明继承，仅由 `a.workspaceCardGround()` 在卡片根部响应式绘制。设置窗口导航用 ①（`SettingsSide=p.Drawer`）、内容根用 ②（`SettingsGround=workspaceContentGround(p)`）。编码工作区（`Code`/`Agent`）整体保留原样（终端/山水背景、编辑器、终端等不改不套群聊配色）。严禁子页面/分栏/dock/footer 各自硬编码 `Background(p.SideFill)` / `Background(p.Drawer)` / `Background(p.Surface)` / `Background(p.Canvas)` 作为整页/整栏底色（局部卡片、气泡、输入框等小组件除外）。
- **所有响应式子树内的 ScrollView 必须绑定持久化 ScrollState（见复盘 012）**：凡位于 `watchModel` / `watchUI` / `Dynamic` 内的 `ui.ScrollView()`，必须通过 `.TrackScroll(a.scrollState("<稳定key>"))` 绑定持久化 `*ui.ScrollState`（共享封装 `panelDialogList` / `panelFormScroll` 已强制要求传入 `*ui.ScrollState`）；严禁在视图构建里裸建无状态 `ui.ScrollView()` 或传递零值 `ui.ScrollState{}`。
- **mygo beta.14 的 UI/reactive Context 栈是全局的，不能跨 goroutine 写 UI**：后台回调（频道 hub、SSH/LSP/补全、文件监听等）禁止直接修改视图状态、写 `ui.Signal` 或调用 `ui.OnFrame`/`ui.AfterFrame`/`ui.Current`；统一走 `a.post(func(){...})` 回到 UI 线程（窗口模式走 `win.Update`，headless Tester 走 `modelContext.Post`）。有 UI 上下文（窗口或 Tester）时测试里的桩回调同样必须走 `state.post`，否则会随机出现 `ui.OnFrame called outside a window`、`slice bounds out of range` 或输入/点击丢事件；无 UI 的纯逻辑测试不要在桩回调里再嵌套 post（`a.post` 的同步路径已持有 `stateMu`）。
- **视图只构建一次**：beta.14 下普通字段、`if`/`for` 在挂载时只求值一次；交互状态必须绑定 signal / `watchUI` / `refreshModel`，并在真实事件入口加测试。只改普通字段后 `tt.Frame()` 不会自动刷新，测试直接挂子视图时尤其容易漏掉响应式包装。
- **测试要适应当前 Tester 语义并保持独立**：窗口内弹层/菜单用 `Tester.Click` 点窗口内元素，不要用只读系统菜单的 `ChooseMenuItem`；`Tester.CloseMenu` 只清系统原生菜单，窗口内绘制的菜单必须用 `Escape` 关闭并断言已消失；`ClickAt` 默认单次点击，双击用整手势的 `ClickCount(p, 2)`，不要 `PressButton`/`ReleaseButton` 分帧；动画用 `Advance(duration)` 等结束，不要只数 `Frame()`；`View` 构建函数里不要调用剪贴板等主线程阻塞 API。测试结束不要留下仍会写 UI 状态的后台 goroutine；不要只靠固定次数的 `tt.Frame()` 等异步回调，也不要依赖本机已装的 LSP、SSH、剪贴板或平台路径。
- **响应式 key 只放可见内容，不放临时加载标志**：如 `workspacePageKey` 不要包含 `panel.loaded/loading` 这类后台扫描结束时必翻转的字段，否则扫描完成会 remount 整个页面并清空滚动位置/焦点；滚动测试曾在 `GOGC=1` 且先跑相邻用例时稳定暴露。
- **跨平台门禁**：CI 在 macOS arm64/amd64 跑 `go test ./internal/...`，Windows/Linux 跑 `CGO_ENABLED=0 go build ./... && go vet ./...`。新增测试必须是纯逻辑或假数据可过，涉及外部二进制/网络/剪贴板的路径只做注入或跳过；新增代码不能破坏 Windows/Linux 构建与 vet。
- **先注入夹具，再调用会启动真实后台任务的入口**：如测试手动构造 `workbench`/`wbLog` 时要在 `openWorkbenchTab()` 之前赋给 `state.workbench`（且 `loaded:true`），否则 `ensureWorkbench` 会发起真实扫描，回调在断言/点击时刷新或覆盖夹具，造成低概率菜单消失/flaky；同理，要在触发动作前把假服务、假客户端准备好，并等待真实回调条件而非固定帧数。
- **终止路径先置终态再关闭子进程**：后台 run 失败要直接调用统一 `fail()`（它先置 `closed=true` 并广播 failed 状态，再 `client.Close()`）；禁止在 `fail()` 前先 `client.Close()`，否则子进程 `onExit` 可能抢先置 `closed` 并吞掉 failed 事件，造成 CI 随机 15s 超时。
- **提交前验证顺序**：`gofmt -w` 改过的文件 → `GOTOOLCHAIN=auto go build ./... && GOTOOLCHAIN=auto go vet ./...` → 受影响包/用例定向 `go test`（共享 UI 状态改动用 `-count=3` 排除时序 flake）→ `make build` 更新 `build/<os>-<arch>/`。修 CI / 发版前经用户明确要求，再跑一次 `CODEBAY_LANG=zh-Hans GOTOOLCHAIN=auto go test ./internal/... -skip TestEnsureSSHMasterReusesLiveMaster -count=1` 对齐 CI（平时仍禁止全量）。
