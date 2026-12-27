# Android 手机扫码配对并入主 App 实施计划

> **面向 AI 代理的工作者：** 逐项实现本计划，在专属隔离 worktree 中提交增量。代码注释用英文，界面和文档使用 `t("中文", "English")`。测试必须使用带 `-run` 的定向命令；每次改动后运行 `make build`。

**目标：** 将已完成的 Android 扫码配对接入 CodeBay 主 App 与本机后台服务，用户从侧栏面板启动、配置端口、展示/刷新二维码，并在关闭面板时停止配对服务。

**架构：** 现有一次性码、会话令牌、HTTP 路由和 Tailscale 校验作为 daemon 内部库运行，由本机 daemon 持有生命周期和内存状态。主 App 通过本地 IPC RPC 控制启动、快照、刷新与停止；二维码只通过本地 IPC 传回主 App 并在侧栏浮层内存显示。移除独立 `cmd/chatbridge` 可执行入口，不增加 Web 配置监听。

**技术栈：** Go、现有 IPC/RPC、MyGo UI、go-qrcode、Tailscale 本机 CLI 校验、httptest。

---

## 已核实的现状

- A2 桌面配对与 Android 扫码实现存在于本话题集成提交 `efe4abb`；独立命令位于 `cmd/chatbridge`，服务逻辑在 `internal/chatbridge`。
- 主 App 用同一程序启动本机后台服务（`--daemon`）；daemon 的 Unix socket RPC 已有注册机制，适合承载面板控制请求。
- 当前主工作区有 beta.17 适配未提交变更。必须在新隔离 worktree 开发，不能覆盖、清理或提交主工作区现有变更。

## 设计决定

1. 仅本机 App 管理的本机 daemon 可启动手机配对服务。远端 SSH daemon、stdio daemon 和独立 `codebayd` 不自动启动 Tailscale HTTP 服务。
2. 默认端口 8787；面板提供端口配置，限制为 1–65535。地址由 daemon 自动发现并严格核验为本机在线 Tailscale IPv4；不得提供手输 IP、令牌或 URL。
3. 打开面板即按配置启动配对服务并生成二维码；刷新只废止旧码并产生新码；关闭面板立即撤销未使用码并关闭 HTTP listener。daemon 退出时也必须关闭 listener 并清空进程内令牌。
4. 面板显示二维码、剩余有效期、配对状态和已配对设备数量。只在 UI 内存中保留原始二维码载荷；不得写日志、剪贴板、文件或 URL。
5. 继续保留 A2 的严格 QR JSON、120 秒一次性码、原子核销、Tailnet 来源校验、仅群聊授权及错误脱敏。静态/会话令牌不能兑换配对码。
6. `internal/chatbridge` 可作为 daemon 内部实现包复用；不得再构建、分发或要求用户手动运行 `chatbridge` 程序。

## 文件边界

- 删除：`cmd/chatbridge/**` 独立程序及其窗口入口。
- 修改：`internal/daemoncmd/run.go`、daemon RPC handler/协议定义及其定向测试，接入本机 daemon 的 pairing manager 生命周期与 RPC 控制；不在远端 daemon 开启服务。
- 修改：`internal/app/app.go`、`internal/app/daemon_ui.go`、`internal/app/rail.go` 及 daemon UI 测试，增加手机图标、浮动配对面板、关闭/ESC/点外部关闭时 stop。
- 修改：`internal/settings` 及必要的设置 UI/测试，只保存非敏感监听端口，默认 8787。
- 修改：根模块依赖（仅在确实需要时）及 `docs/android-chat.md` / daemon 文档；删除 `docs/chatbridge.md` 中要求独立运行程序的说明，改为 App 内操作说明。
- 保留：`internal/chatbridge` 协议与安全实现。Go 版 Android 客户端（`cmd/android`、`internal/mobilechat`）已移除，Android 端改用 Kotlin（`android/`）。

## 实施步骤

### 任务 1：隔离工作区并接入 daemon 生命周期

- [ ] 从集成提交 `efe4abb` 创建新的专属 worktree；核对路径、分支和干净状态。
- [ ] 为 daemon pairing controller 写定向测试：未启动时返回 empty；start 使用配置端口并返回 active snapshot；refresh 让旧码失效；stop 撤销旧码并关闭 listener；重复 stop 安全；listener 绑定失败不泄漏状态。
- [ ] 在 `internal/daemoncmd` 实现 controller：依赖注入 listen、Tailscale 节点核验、时钟等；只在本机交互 daemon 可用；进程 shutdown 走同一 stop 路径。
- [ ] 注册最小 RPC：`chat.pair.start`（端口）、`chat.pair.snapshot`、`chat.pair.refresh`、`chat.pair.stop`。RPC 错误对 UI 脱敏；配对 payload 不进日志。
- [ ] 运行 `GOTOOLCHAIN=auto go test ./internal/daemoncmd -run 'Test.*Pair' -count=1`，再运行 `GOTOOLCHAIN=auto go build ./... && GOTOOLCHAIN=auto go vet ./...`。

### 任务 2：主 App 侧栏面板与配置

- [ ] 先为 daemon client RPC 包装、端口设置默认/边界和 UI 状态转换新增定向测试。
- [ ] 在侧栏后台服务按钮附近增加手机配对图标，使用现有 rail tooltip/图标规则；点击打开与 daemon popover 同风格的浮动面板。
- [ ] 面板启动时读取设置端口并调用 start；显示 daemon 返回的二维码、120 秒倒计时、active/expired/paired 状态、已配对设备数及刷新操作。
- [ ] 添加端口数字配置控件，默认 8787；只接受 1–65535。保存普通设置不保存二维码、配对码、session token 或 endpoint。
- [ ] 所有关闭路径（面板按钮如有、点外部、Escape、切换互斥浮层、App quit）调用 stop；异步回调必须防止旧代次覆盖新二维码。
- [ ] 运行 `GOTOOLCHAIN=auto go test ./internal/app -run 'Test.*(Pair|DaemonPopover)' -count=1`，再运行 `GOTOOLCHAIN=auto go build ./... && GOTOOLCHAIN=auto go vet ./...`。

### 任务 3：清理独立程序与更新文档

- [ ] 删除 `cmd/chatbridge` 命令及 standalone window 代码，移除只供该入口使用的依赖；保留 daemon 内部可复用的 HTTP/配对库。
- [ ] 更新 Android/daemon 用户文档：电脑端从 App 侧栏手机图标启动、配置端口、刷新二维码；明确失效与关闭行为。不得写真实凭据、二维码原文或个人本地路径。
- [ ] 增加命令不存在/构建目标不包含独立程序的回归检查（仅若仓库已有适当测试模式）。
- [ ] 执行定向测试（全部 `go test` 都必须带 `-run`）、`GOTOOLCHAIN=auto go build ./...`、`GOTOOLCHAIN=auto go vet ./...`、`make build`；不要运行全量单测或 `make render`。
- [ ] 安全复核：配对码超时/重放拒绝；刷新撤销；关闭撤销；配对码不能访问群聊；会话令牌不能换码；非 Tailscale 来源拒绝；多设备上限；HTTP 无代理/重定向行为仍与 A2 一致。用假时钟、假节点与 httptest，不开放真实端口、不操作真机。
- [ ] 提交代码并回报提交号、改动文件、每条验证命令及结果、构建产物路径、未验项；不推送、不发版。

## 验收条件

- 主 App 中可见手机配对图标与悬浮面板；不存在需要用户运行的独立 `chatbridge` 程序。
- 面板可配置端口（默认 8787），从本机 daemon 自动获得经过验证的 Tailscale IPv4 endpoint。
- 面板展示二维码，Android 使用现有扫码流程可按契约连接；过期、重放、刷新、关闭行为均正确。
- 关闭浮层或退出 App 后 HTTP listener 结束、未用配对码撤销；daemon 退出清空会话令牌。
- 主树 beta.17 未提交变更保持原样；没有新增敏感落盘/日志/URL/剪贴板，也没有真实设备或对外端口验证。
