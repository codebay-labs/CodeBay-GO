# Daemon 核心服务化与多端薄 UI 架构重构方案

> **状态**：v2 · 已实施完成（Phase 0–4 全部落地，实施记录与遗留边界见第八节）  
> **日期**：2026-12-30（2026-12-31 补充实施状态）  
> **适用范围**：CodeBay Go 桌面端（`internal/app`）、核心后台（`cmd/codebay --daemon` / `cmd/codebayd`）、桥接层（`internal/chatbridge`）、Android 客户端（`android/`）及后续 iOS / Web / CLI 客户端。

> **版本修订摘要（v1 → v2，对照评审 `#1564`）**
> 1. 固化 4 项正式拍板决策（`/v2/rpc` + `/v2/blob` 主协议、取消无 Daemon 降级、移动端默认最小权限并支持按设备授权、Phase 0 → 1 → 2 严格串行推进）。
> 2. **P0 · 鉴权前移至 Phase 0**：重构 Phase 0 内部顺序，先落地 `CallerContext`、方法元数据白名单、Scope 强制校验与防间接越权守卫，再将 `chatbridge` `IPCBackend` 切换为经鉴权中间件分发的进程内直调。
> 3. **P0 · 补齐事件恢复与写请求幂等机制**：针对 `internal/daemoncmd/run.go` 当前 512 条内存 `evRing` 且重启归零的限制，补充 `instance_id` + `seq` 信封、状态缓冲与流式 Delta 分离、缺口检测与全量快照恢复，以及基于 `rpc_idempotency` 的写请求幂等状态机。
> 4. 细化移动端 **6 档权限划分表**、按设备即时撤销（`scope_rev`）及 **Chat-to-Execution Guard**（防止通过聊天触发 Agent 间接绕过设备权限）。
> 5. **P1 · 明确跨端契约五要素边界**：统一方法命名、公共 DTO 白名单隔离（禁止暴露桌面 UI 私有状态或底层数据库结构）、错误码、事件信封及版本能力协商。
> 6. **P1 · 增加阶段硬性退出条件**：为 Phase 0–4 建立以「单写者 / 客户端依赖约束 / 断线恢复 / 契约一致性与越权阻断」为核心的 Exit Gates，代码减少量仅作参考观测指标。

> **实施状态（2026-12-31）**：Phase 0–4 已按串行顺序实施完成。Phase 0/1/2 分别提交于 `2615be9`/`3ee8a22`/`b0a0e55`；Phase 3/4 完成 HostRouter、`git.*`/`files.*`/`lsp.*`/`vfs.*` daemon 化与 app 薄壳迁移，验收记录与仍保留的边界见第八节。

---

## 一、目标与架构原则（North Star）

本方案将 CodeBay Go 收口为 **Daemon-First** 架构：

- **Daemon 是唯一业务核心**：统一承载数据持久化、文件操作、Git 读写、ACP 引擎适配、上下文压缩、频道协作 Hub、远程 SSH 路由、终端 PTY、AI 调用、Quota 计量、Cron 调度、Feishu 同步、LSP 等全部业务逻辑与副作用。
- **App 是纯粹的 UI 客户端**：macOS / Windows / Linux 桌面端（`internal/app`）、Android（Kotlin）、未来的 iOS / Web / CLI 均通过同一套 Daemon 契约与实时事件流接入，做到**「新端接入零后端重写、新功能一次实现多端复用」**。

### 六条硬性架构原则

1. **单一真相源（Single Writer）**：所有 SQLite / JSON 配置与缓存文件只允许 Daemon 进程打开与写入，任何客户端不得直连本地库文件或本地 Store。
2. **正式取消无 Daemon 降级模式**：Daemon 为桌面端运行的硬前提，启动时自动拉起、断连时自动重连；失败时仅展示明确诊断与一键修复/重启入口，**永久禁止回退到 UI 直接操作业务数据库**。
3. **鉴权前置与最小权限**：所有调用路径（包括进程内桥接）必须先经过统一身份识别、方法白名单与 Scope 校验；配对移动端默认最小权限、支持按设备单独授权与即时撤销；聊天触发 Agent 执行同样受发起方执行权限约束，严防间接绕过。
4. **协议语义统一，传输与投影解耦**：所有客户端共用同一组控制面 RPC 方法、错误码、DTO 与事件语义；Unix Socket / Named Pipe、WebSocket、局域网 Pinned TLS、Relay E2EE 仅作为传输载体；本机与移动端的体积差异通过统一投影与预算中间件表达，而非复制一套 BFF。
5. **执行主机透明路由**：本机与 SSH 远端（如 `dev-server`）的 `codebayd` 统一由 Daemon 内单一 `HostRouter` 管理；领域 RPC 通过 `host` 参数透明路由，客户端不再各自维护 SSH 连接与隧道。
6. **UI 壳职责最小化**：客户端只保留窗口/导航/布局、主题与双语渲染、临时表单与编辑器未保存缓冲、平台原生能力（托盘、快捷键、剪贴板、扫码、Keystore、应用更新器）及终端显示端（`libghostty-vt`）。

---

## 二、现状盘点与根因诊断（基于实测代码数据）

### 2.1 当前代码规模量化

| 模块 | 非测试文件数 | 代码行数 | 现状摘要 |
|---|---:|---:|---|
| `internal/app` | 140 | 90,264 | 直接 import 40+ 个内部核心包；含 **72 处** `os.*` 文件操作、**20 处** `exec.Command` |
| `internal/chatbridge` | 20 | 11,010 | 维护 **58 条**手写 HTTP `/v1/*` 路由，膨胀为重型 BFF |
| `android/`（`core` + 根包） | 37 | 15,281 | 大量手写 DTO、JSON 解析、API 客户端与轮询控制器 |
| `android/`（`ui`） | 24 | 16,241 | 移动端 UI 层 |
| `internal/daemoncmd` | 8 | 3,336 | Daemon 入口与 RPC 注册（当前 `evRing` 仅 512 条内存缓存且重启归零） |
| `internal/channelsapi` | 5 | 3,341 | 频道服务 Daemon 适配器（仅部分能力收口） |
| `internal/remotessh` | 7 | 2,469 | Daemon 侧远端 SSH 桥接（与桌面端并行） |
| `internal/protocol` | 3 | 406 | 已定义 **159 个** RPC 方法（`internal/app` 仅调用 **97 个**，**62 个**被绕过） |

> 统计说明：`internal/protocol/methods.go` 已定义的 159 个方法中，`internal/chatbridge` 使用 66 个，`internal/remotessh` 使用 17 个，`cmd/codebayctl` 使用 14 个，而 `internal/app` 仍有 62 个已有 RPC 未启用（如 `projects.*`、`tabs.*`、`git.{status,diff,stage,unstage,commit}`、`branches.*`、`ai.complete`、`quota.sources.*`、`channels.policy.*`、`channels.knowledge.*`、`channels.workspace.*` 等）。

### 2.2 五大结构性病灶

#### 1. 双写者与假 Daemon 化（Split Brain）
- `internal/app/app.go` 直接实例化 `settings.Open`、`projects.Open`、`tabs.Open`、`indexdb.Open`、`workspace.Open`、`remotecache.Open`（`remote-cache.sqlite`）。
- `internal/app/channels_driver.go` 仍直接调用 `channels.Open` 与 `channels.NewHub`，并散落 **50 处** `daemonBacked` 双轨分支。
- 共有 **21 个** `internal/app/channels_*.go` / `bot_directory_ui.go` 文件仍在直读或直写 `st.store`（含 `channels_driver.go`、`channels_member_gateway.go`、`channels_modals.go`、`channels_member_modal.go`、`channels_policy.go`、`channels_workspace.go` 等）。
- 该问题已直接引发 [复盘 025](../postmortem/025-member-profile-copy-sync-and-handle-lifecycle.md) 中的 `daemonBacked` 绕过 Hub、配置覆写丢失与多写者状态分裂。

#### 2. `chatbridge` 膨胀成 11K 行重型 BFF，导致「一功能三写」
- `internal/chatbridge` 实际运行在 Daemon 进程内，但 `IPCBackend`（`internal/chatbridge/backend.go`）却回拨本机 Unix socket 调用 `channels.*` RPC，再手工映射为 58 条 `/v1/*` REST 路由。
- 更严重的是 `internal/chatbridge/member_options.go` 直接 import `modernc.org/sqlite`、`acp`、`acpservice`、`bilicontext`、`launch`、`skillsapi`，自行直读 `remote-cache.sqlite` 做引擎与选项探测。
- `internal/chatbridge/quota.go` 重复实现冷却与缓存逻辑，导致同一功能在 `internal/app/quota_ui.go`、`internal/daemoncmd/quota_rpc.go`、`internal/chatbridge/quota.go` 存在**三份实现**。
- 缺乏服务端推送与完善恢复机制，Android 被迫持续高频轮询（拉取 inbox / messages / runtime），功耗与延迟均不理想，且每次新增桌面功能都要再写 `chatbridge` 路由与 Android API/Model/Controller。

#### 3. 两套并行 SSH 远程管理栈
- 桌面端 `internal/app/remote.go`（1,486 行）+ 其余 `remote_*.go`（共 8 文件 2,734 行）及 `internal/app/vfs.go` 自行维护 SSH 建连、隧道转发、密码质询与缓存。
- Daemon 端 `internal/remotessh/`（7 文件 2,469 行）又单独维护了一套远端桥接与连接状态。
- 手机端与未来客户端无法共享桌面端已有的完整远端项目能力，同一远端主机（如 `dev-server`）的状态在两套栈间可能不一致（历史竞态见 [复盘 005](../postmortem/005-remotessh-subscribe-and-late-callback.md)）。

#### 4. 领域能力散落在 UI 进程
- **文件操作**：`internal/app` 直接使用 `internal/files` 类型与 72 处 `os.*` 调用（如 `remote.go`、`channels_workspace.go`、`fileops_clip.go`、`reader_actions.go`、`preview.go`）。
- **Git 读写与工作树**：`gitworkbench.go`、`branches.go`、`worktrees.go`、`blame.go`、`diff.go` 直接调用 `gitread` / `gitwrite` / `gitlog` / `gitgraph`，而 `git_remote.go` 仅走 `git.run` 与 `git.repos` 字符串命令，本地与远端路径割裂。
- **AI 与补全**：`ai.go`、`completion.go`、`inline_edit.go`、`settings_pages.go` 中有 5 处直调 `ai.New`，未使用 Daemon 已注册的 `ai.complete`。
- **LSP**：`lsp.go` 与 `lsp_remote.go`（共 6 文件 3,452 行）将语言服务器生命周期放在桌面 UI 进程中。
- **会话扫描与选项目录**：`scan.go` 直接调用 `agentsapi.New` 并写 `.index`；`catalog.go` 在 UI 侧维护 `remoteCache` 下的引擎目录。

#### 5. 缺乏单一契约 Schema、事件恢复与统一投影
- RPC 参数与响应大量以匿名 `struct` 散落在各 `*api` 包与 `daemoncmd` 中，缺少单一强类型定义源，无法自动生成 Kotlin / Swift / TypeScript 类型与校验代码。
- `internal/daemoncmd/run.go` 当前采用 **512 条内存 `evRing`** 且事件序号随进程重启归零，无法在 Daemon 重启或高频流式输出溢出时正确恢复客户端状态。
- 移动端体积裁剪靠 `internal/channelsapi/mobile.go` 的 `mobile: true` 散点开关，再叠加 `chatbridge` 二次字段拷贝与裁剪，缺乏通用的 `view` / `budget` 投影机制（历史问题见 [复盘 015](../postmortem/015-mobile-chat-ipc-frame.md)）。

---

## 三、目标架构设计（Daemon-First 四层模型）

```mermaid
flowchart TD
    subgraph Clients["第四层：多端薄 UI 壳（零核心逻辑与本地数据库）"]
        Desktop["桌面端 internal/app (mygo + libghostty-vt)"]
        Android["Android 客户端 (Kotlin)"]
        Future["未来 iOS / Web / CLI"]
    end

    subgraph SDK["第三层：Schema-First 契约五要素与薄 SDK"]
        Schema["单一契约源 internal/protocol + 自动生成 Schema"]
        GoClient["internal/client (统一 Go Daemon SDK)"]
        MobileSDK["生成 Kotlin / Swift / TS DTO 与 WS RPC Client"]
    end

    subgraph Gateway["第二层：Unified Gateway（传输、鉴权、恢复与投影）"]
        LocalIPC["本机 IPC (Unix Socket / Named Pipe, 含 PTY 二进制帧)"]
        V2WS["统一 /v2/rpc (WS JSON-RPC + instance_id/seq 推流与快照恢复)"]
        V2Blob["统一 /v2/blob (文件 / 附件 / 产物二进制流)"]
        LegacyV1["过渡期 /v1/* 薄兼容层（切换完渐进退出）"]
        AuthMW["Auth & Scope Middleware (Phase 0 前置 · 按设备授权与撤销)"]
        IdemMW["Idempotency & Event Recovery (幂等表 + 缺口检测/全量快照)"]
        ProjMW["Unified Projection & Budget (view=full|compact, max_bytes)"]
    end

    subgraph Core["第一层：Daemon Core（唯一核心服务与 Single Writer）"]
        Stores["统一存储层 (settings / projects / tabs / index / channels / workspace / cache / rpc_idempotency)"]
        Router["统一 HostRouter (本机 + SSH 远端 codebayd 透明路由)"]
        Domains["12 大领域服务 (Files / Git / PTY / ACP / Context / Channels / Cron / Quota / AI / LSP / Pairing / Verify)"]
    end

    Desktop --> GoClient
    Android --> MobileSDK
    Future --> MobileSDK
    GoClient --> LocalIPC
    MobileSDK --> V2WS
    MobileSDK --> V2Blob
    MobileSDK -.-> LegacyV1
    Schema -.生成类型.-> GoClient
    Schema -.生成类型.-> MobileSDK
    LocalIPC --> AuthMW
    V2WS --> AuthMW
    V2Blob --> AuthMW
    LegacyV1 --> AuthMW
    AuthMW --> IdemMW
    IdemMW --> ProjMW
    ProjMW --> Domains
    Domains --> Router
    Domains --> Stores
```

### 3.1 第一层：Daemon Core（唯一核心服务）

- **唯一存储写者**：`settings.json`、`projects.json`、`terminal-tabs.json`、`session-index.sqlite`、`channels.sqlite`（含 `rpc_idempotency`）、`workspace-state`、`diff-notes.json`、`remote-cache.sqlite`、`phone-pairing.json`（含设备级 Scope 与 `scope_rev`）全部只在 Daemon 进程内打开、迁移与写入。
- **统一 `HostRouter`**：融合 `internal/app/remote.go` 与 `internal/remotessh/`，统一管理本机与各 SSH 主机（如 `dev-server`）的 `codebayd` 连接、自动部署、心跳、重连、订阅确认与交互式密码质询事件。所有需要执行端上下文的 RPC 统一携带 `host` 参数（空字符串表示本机）。
- **12 大领域服务边界**：
  1. `settings`（配置与代理副作用）
  2. `projects`（项目增删改查、分组与位置迁移）
  3. `workspace`（标签、编辑器布局、`diff-notes`、缓存）
  4. `sessions`（索引查询、归档、Agent 历史扫描）
  5. `files`（目录浏览、搜索、读写、预览、附件上传下载）
  6. `git`（状态、Diff、暂存/提交、分支、工作树、Log/Graph/Blame）
  7. `terminal`（PTY 会话生命周期、快照与二进制数据面）
  8. `acp`（Agent 进程托管、选项目录 `agent.catalog`、审批/追问、`contextengine` / `bilicontext`）
  9. `channels`（群聊/私聊/话题/成员/档案/知识库/产物/快照/Feishu 同步）
  10. `cron`（持久化定时任务调度与运行历史）
  11. `quota & ai`（订阅额度查询、自定义源管理、AI 补全/改写/内联编辑）
  12. `lsp & verify & pairing`（语言服务管理、验收命令执行、三路配对控制器与设备授权）

### 3.2 第二层：Unified Gateway & Protocol（传输、鉴权、恢复与投影）

#### 3.2.1 传输层与协议演进（决策 1 已拍板）

- **本机桌面 / CLI**：继续使用 Unix Socket（Windows 预留 Named Pipe），共享同一套业务契约，并在连接上承载控制面 `TypeRPC` 与终端二进制帧（`TypeOutput` / `TypeInput` / `TypeResize`）。
- **Android / iOS / Web / 远程**：复用既有三路安全传输（Tailscale 直连、局域网 Pinned TLS、Relay E2EE 隧道），统一承载 **`/v2/rpc` WebSocket**（JSON-RPC 双向调用 + 服务端实时事件推送）与 **`/v2/blob`**（HTTP 大文件、图片附件、产物与补丁流式上传下载，绕开 4 MiB 单帧上限）。
- **旧 `/v1/*` 过渡策略**：Phase 0 在**鉴权前置落地后**将 `IPCBackend` 改为经统一鉴权中间件分发的进程内直调；Phase 2 将其逐步收缩为 `/v2/rpc` 之上的薄兼容层；待 Android 完成切换并经观察窗口确认后渐进退出。

#### 3.2.2 统一鉴权、移动端权限矩阵与防间接绕过（Phase 0 前置）

- **统一调用上下文 `CallerContext`**：
  - 本机 Unix IPC / Named Pipe：`kind: "local-ipc"`，固定持有 `local-admin` 权限。
  - 配对远端/移动端设备：`kind: "paired-device"`，携带 `device_id`、`scopes`（已授权集合）、`scope_rev`（权限版本号）。
  - 进程内桥接（如 `chatbridge`）：**必须**携带真实来源的 `CallerContext` 经过 `rpc.Registry` 鉴权中间件分发，严禁持有上帝权限旁路直调 Store 或内部服务。
- **方法注册强制元数据（默认拒绝）**：
  - 所有在 `rpc.Registry` 注册的方法必须显式声明：`RequiredScopes`、`LocalOnly`、`Mutating`、`Idempotent`。
  - 未声明元数据的 RPC 在启动自检与运行时一律**默认拒绝（fail-closed）**，禁止隐式放行。
- **移动端 6 档权限矩阵（按设备持久化于 `phone-pairing.json`）**：

| 能力分类 | 默认策略 | 标准 Scope / 约束 |
|---|---|---|
| 聊天、消息收发 | ✅ 默认开放 | `chat:read`、`chat:send` |
| 运行状态、成员、档案、工作区、额度 | ✅ 默认只读 | `runtime:read`、`members:read`、`profiles:read`、`workspace:read`、`quota:read` |
| 任务暂停、取消、审批 | 🔐 按设备单独授权 | `runtime:control` |
| 成员及档案修改 | 🔐 按设备单独授权 | `members:write`、`profiles:write` |
| 文件读写、Git 操作、终端 | 🔐 按设备分项授权 | `files:read`、`files:write`、`git:read`、`git:write`、`terminal:use` |
| 配对管理、Daemon 管理、凭据管理 | ⛔ 永久仅本机 | `LocalOnly: true`（仅 `local-admin` 本机 IPC 可调，不可向任何配对设备开放） |

- **Daemon 强制校验与即时撤销**：
  - 所有鉴权与 Scope 判定均在 Daemon 服务端强制执行，客户端隐藏按钮仅作体验优化。
  - 每次在本机修改或撤销某设备权限时，原子递增该设备的 `scope_rev` 并持久化至 `phone-pairing.json`；Daemon 同步对存量 WS 连接触发权限重验（必要时主动关闭受影响会话并推送 `auth.scope_revoked`），确保撤销**立即生效**。
- **防间接绕过授权（Chat-to-Execution Guard）**：
  - 仅拥有 `chat:send` 的设备通过聊天发送指令触发 Agent 运行、工具调用或频道派单时，**必须**将发起方的 `CallerContext`（`device_id` + 有效 `scopes` Snapshot）透传至 `channels.Hub` → `acpservice` / `channelmcp` 策略层。
  - 当触发链触及发起设备未获授权的能力（例如文件写入、Git/终端命令执行、成员/档案/定时任务修改或自动批准高危操作）时，**严禁借聊天通道绕过授权自动放行**：必须拦截并转入待审批队列（仅本机或已同时获 `runtime:control` 与对应能力 Scope 的设备可批准），或直接以 `forbidden_scope` 拒绝并回写审计记录。

#### 3.2.3 事件恢复机制与写请求幂等（解决 512 环形缓冲与重启）

- **实测现状限制**：`internal/daemoncmd/run.go` 当前仅维护 **512 条内存 `evRing`**，且 `evSeq` 在 Daemon 重启后归零。单纯依赖 `since_seq` 无法识别「Daemon 重启导致序号回绕/语义错位」以及「长文本流式输出挤爆 512 条缓冲导致状态丢失」。
- **机制一：Daemon 实例标识与分层事件缓冲**：
  - Daemon 每次启动生成 128-bit 随机 `instance_id`（重启必变）。
  - 所有实时推送与补拉统一采用信封：`{instance_id, seq, event, ts, reason, payload}`。
  - 将**状态变更环形缓冲**（建议扩容至 **4,096 条**，仅存会话/消息终态、成员、配置、权限、任务等关键事件）与**高频流式 Delta**（token/输出切片）分离存储，防止一次长输出挤爆状态恢复窗口。
- **机制二：缓存缺口检测与全量快照恢复**：
  - 客户端订阅/重连时携带 `{instance_id, since_seq, kinds}`。
  - 当服务端检测到以下任一情形：
    - `req.instance_id != current.instance_id`（原因：`instance_changed` / Daemon 重启）；
    - `since_seq < ring.min_seq - 1` 或 `since_seq > ring.head_seq`（原因：`buffer_overflow` / 缓存缺口或越界）；
  - 服务端立即返回 `resync_required: true`、`resync_reason` 及当前 `{instance_id, head_seq}`，不再强行拼接残缺增量。
  - 客户端收到后丢弃本地脏增量缓冲，按确定顺序调用对应域快照 RPC（如 `channels.snapshot`、`runtime.snapshot`、`members.list`、`workspace.get`）重建完整视图，再对齐新 `(instance_id, head_seq)` 继续消费推送。
  - 所有补发与推送事件同样经过 `CallerContext` Scope 过滤，避免向未授权设备泄漏敏感事件。
- **机制三：写请求幂等机制（防断线重连重复执行）**：
  - 所有非幂等写 RPC（如 `channels.send`、`channels.topic.create`、`channels.create`、`channels.editAndRerun`、`channels.member.*`、`channels.profiles.save`、`git.commit`、`cron.save` 等）支持请求级 `idempotency_key`（UUIDv4，**跨端写请求强制携带**）。
  - Daemon 在 SQLite 持久化幂等表 `rpc_idempotency`，以 `(caller_id, method, idempotency_key)` 为联合主键（含 `params_hash`、`state`、`response_json`、`error_code`、`expires_at`，默认 **24h TTL** 并定期清理），跨 Daemon 重启窗口依然生效。
  - 状态机语义：`in_flight` → `succeeded` / `failed_terminal`：
    - 同 key 且 `params_hash` 一致且已 `succeeded`：直接返回历史响应，不重复执行；
    - 同 key 且 `in_flight`：返回错误码 `in_progress` 提示客户端退避重试/等待事件；
    - 同 key 但 `params_hash` 不一致：返回错误码 `idempotency_conflict` 拒绝请求。

#### 3.2.4 统一投影与预算中间件

- 在网关编码成 IPC / WS 帧**之前**统一执行 `view: "full" | "compact"`、`max_bytes` 字节预算、敏感字段白名单脱敏与 UTF-8 安全分页续传（`next_cursor` / `next_part`）。
- 彻底替代散落在 `internal/channelsapi/mobile.go` 与 `internal/chatbridge/` 的二次裁剪与拷贝，确保所有响应绝不突破 4 MiB 单帧上限（见 [复盘 015](../postmortem/015-mobile-chat-ipc-frame.md)）。

### 3.3 跨端契约五要素边界与薄 SDK（Schema-First）

所有跨端契约统一在 `internal/protocol`（或按域拆分的强类型子包）定义并导出 OpenRPC / JSON Schema，严格规范以下 **5 项边界**：

| 契约要素 | 规范要求与边界红线 |
|---|---|
| 1. RPC 方法与元数据 | 统一 `<domain>.<resource>.<action>` 命名，绑定 `RequiredScopes`、`LocalOnly`、`Mutating`、`Idempotent` 声明。 |
| 2. 公共 DTO 隔离 | **严禁将桌面 UI 私有状态**（窗口布局、面板折叠态、滚动位置、未提交草稿、本地主题/选中页签）或**底层数据库表结构/原始 JSON 列**直接暴露为跨端协议；全部经显式白名单映射转换，过滤本机绝对路径与凭据明文。 |
| 3. 机器可读错误码 | 统一标准枚举：`invalid_params`、`unauthorized`、`forbidden_scope`、`local_only`、`not_found`、`conflict`、`idempotency_conflict`、`in_progress`、`resync_required`、`payload_too_large`、`host_unavailable`、`internal`。 |
| 4. 事件信封与原因 | 统一 `{instance_id, seq, event, ts, reason, payload}`；显式区分 `EventReason`（如真实回合终态 `turn_transition` 与状态同步 `state_sync`），禁止客户端靠字段缺失猜语义。 |
| 5. 版本与能力协商 | 新增 `daemon.describe` RPC，返回 `protocol_version`、`schema_version`、`instance_id`、`capabilities`、`granted_scopes`、`max_frame_bytes`、`min_supported_client`；握手不兼容时明确报错引导升级。 |

- **跨端代码生成**：从 Schema 自动生成 Kotlin（Android）、Swift（未来 iOS）、TypeScript（未来 Web）DTO 与 WS RPC 存根，消除手工维护 `ApiParsing.kt`、`ChatModels.kt`、`MemberModels.kt` 等易漂移代码。
- **统一 Go 客户端 `internal/client`**：合并现有 `internal/app/daemon_client.go` 与 `internal/app/agentclient.go`，内置自动重连、`instance_id/seq` 缺口恢复、`idempotency_key` 生成与 PTY 数据流封装，供 `internal/app` 与 `cmd/codebayctl` 共用。
- **架构依赖护栏 `arch_guard_test.go`**：在 CI 中校验 `internal/app` 的 import 白名单与直接 `os.*` / `exec.Command` 调用存量，建立只减不增的棘轮门禁。

### 3.4 第四层：UI 壳边界清单

| 必须留在各端 App（UI 壳） | 严禁留在 App（必须迁入 Daemon） |
|---|---|
| 窗口、多栏布局、响应式组件树、主题与双语（`t(中, 英)`） | 任何 SQLite / JSON 持久化读写与迁移（含降级路径） |
| 持久化 `*ui.ScrollState`、列表虚拟化、输入草稿与焦点管理 | 直接实例化 `channels.Hub`、`acpservice`、`quota.Service`、`ai.Client` |
| 终端渲染显示端（`libghostty-vt`）与选区/搜索交互 | 直接调用 `gitread` / `gitwrite` / `gitlog` / `files` / `os.*` 操作项目文件 |
| 代码编辑器缓冲区（未保存文本、光标、选区、高亮渲染） | 独立维护 SSH 连接、隧道、远端进程部署或密码重试状态机 |
| Daemon 失联时的诊断面板、自动重连进度与一键重启/修复入口 | 引擎/模型/Skill 探测与缓存（`remote-cache.sqlite`） |
| 托盘、原生菜单、全局快捷键、通知、剪贴板、移动端扫码与 Keystore | 为移动端单独重写一套业务控制面与冷却/缓存逻辑 |

---

## 四、全域能力迁徙矩阵（14 个子系统）

| # | 子系统 | 桌面端现状（`internal/app`） | Daemon 现有 RPC | Android / `chatbridge` 现状 | 目标契约与缺口 | 优先级 |
|---|---|---|---|---|---|---|
| 1 | `settings` | 直接 `settings.Open`，仅部分推送 | `settings.{get,patch,replace,markMigrated}` | 未直接暴露（间接读取） | 全量走 `settings.*` 并订阅 `settings.changed`；区分本机与远端 `host`，敏感字段经白名单脱敏 | **P0** |
| 2 | `projects` | 直接 `projects.Open` | `projects.{list,add,remove,rename,relocate,touch,setGroupPath}` | `chatbridge` 仅调 `projects.list` | 桌面改走已有 7 个 RPC，增补 `projects.changed` 事件与只读 Scope `workspace:read` | **P0** |
| 3 | `tabs & workspace & diff-notes` | 直接 `tabs.Open`、`workspace.Open`、手写 `diff-notes.json` | `tabs.{list,save,reorder,removeWorkspace}` | 无 | 补齐 `workspace.{get,save}` 与 `diffnotes.*` RPC（仅公开跨端必要字段，不含 UI 滚动/折叠私态） | **P0** |
| 4 | `sessions & agentscan` | `app.go` 直开 `indexdb.Open`，`scan.go` 直调 `agentsapi.New` | `sessions.{list,search,archive}`、`index.status`、`agents.{list,scan,resolve}` | 无 | 桌面删 `indexdb.Open` 与本地 `agentsapi.New`，全走 Daemon RPC | **P1** |
| 5 | `files` | 直调 `files.*` 与 72 处 `os.*` | `files.{list,listDir,search,read,write,stat,remove,rename,mkdir,copy,preview}` | 仅 `/v1/file/preview` | 补齐流式 `/v2/blob` 与 `files.changed`；受 `files:read` / `files:write` 分项 Scope 管控 | **P2** |
| 6 | `git / branches / worktrees` | `gitread`/`gitwrite`/`gitlog`/`gitgraph` 本地直调；远端靠 `git.run` | `git.{status,diff,stage,unstage,commit,run,repos}`、`branches.*`、`workspaces.*` | 无 | 补齐 `git.{log,graph,blame,show,stash,rebase,cherryPick,discard}`、`worktree.group.*`，受 `git:read`/`git:write` 管控 | **P2** |
| 7 | `terminal PTY` | 已走 `daemonTransport`（保留本地降级） | 二进制帧 `TypeSpawn/Attach/Output/Input/Resize/Kill` + `session.poll` | 无 | 保持二进制帧，纳入统一 `HostRouter` 与 `internal/client`，取消进程内降级分叉；远端受 `terminal:use` 管控 | **P1** |
| 8 | `acp & catalog & contextengine` | 走 `agent.*` RPC，但 `catalog.go` 自缓存、`settings_bili.go` 管本地安装 | `agent.*`（15 个）、`bili.{status,install}`、`skills.list` | `member_options.go` 直读 `remote-cache.sqlite` 并 import 6 个核心包 | 新增 `agent.catalog` / `agent.options` RPC 统一探测与缓存，透传 `CallerContext` 实现防间接绕过 | **P1** |
| 9 | `channels & feishu` | 21 文件直碰 `st.store`，50 处 `daemonBacked` 双轨 | `channels.*`（约 50 个）、`feishu.rpc(.v2-.v4)` | 58 条手写路由中大半转调 `channels.*` | 删除 `daemonBacked` 与桌面 `channels.Open`/`NewHub`；写 RPC 接入 `idempotency_key` 与 Chat-to-Execution 守卫 | **P0** |
| 10 | `cron` | 已走 `cron.*` RPC | `cron.{list,save,delete,toggle,runNow,runs}` | 暂未接入 | 保持现状，纳入 `/v2/rpc` Scope 与 `idempotency_key` 后多端零后端改动接入 | **P2** |
| 11 | `quota` | `quota_ui.go` 自持 `quota.Service/Store` + `remoteCache` | `quota.{snapshot,test}`、`quota.sources.{list,save,delete}` | `chatbridge/quota.go` 重复冷却/缓存/汇总 | 冷却与缓存统一下沉至 `daemoncmd/quota_rpc.go`，共用同一结果与 `quota.changed`（`quota:read` 只读开放） | **P1** |
| 12 | `ai & completion` | `ai.go`/`completion.go`/`inline_edit.go` 5 处直调 `ai.New` | 已有 `ai.complete`（未使用） | 无 | 桌面迁至 `ai.complete` 与新增 `ai.stream` / `ai.fim` / `ai.inlineEdit`，统一走 Daemon 代理配置 | **P1** |
| 13 | `remote SSH & VFS` | `app/remote.go`（1,486 行）+ `remote_*.go` + `vfs.go` | `internal/remotessh/`（仅频道/Quota 桥接） | 仅间接显示 `channels.remote.status` | 合并为 Daemon 单一 `HostRouter`，管理操作限定 `local-admin`，状态只读可按需暴露 | **P2** |
| 14 | `lsp` | `lsp.go` / `lsp_remote.go`（3,452 行）驻留 UI 进程 | 无 | 无 | 新增 `lsp.*` 驻留 Daemon，按工作区共享复用 | **P3** |

---

## 五、分阶段渐进式实施路线图（Phase 0 ~ Phase 4）

> **已拍板推进顺序**：**Phase 0 → Phase 1 → Phase 2 严格串行推进**。允许在 Phase 0 / Phase 1 期间提前设计与评审跨端契约及 Schema，但**暂不并行实施 Android 迁移**。每个阶段均可独立合入与回退，必须满足对应的硬性「退出条件」方可进入下一阶段。

### Phase 0：鉴权前置、契约五要素与恢复/幂等底座

- **目标**：先筑牢安全与契约地基，再切断进程内回环与依赖膨胀，不改变现有用户可见行为。
- **强制内部执行顺序**：
  1. **Step 0.1（鉴权前置）**：建立 `CallerContext`、`rpc.Registry` 强制方法元数据（默认拒绝未声明方法）、`Auth & Scope Middleware`、6 档移动端权限矩阵、`phone-pairing.json` 设备级 Scope 持久化与 `scope_rev` 即时撤销机制，以及 `Chat-to-Execution Guard` 权限透传守卫骨架。
  2. **Step 0.2（契约与恢复/幂等底座）**：落地跨端契约五要素（核心域强类型 DTO 白名单、标准错误码、`daemon.describe` 版本/能力协商）、升级 `evRing`（`instance_id` + `seq` + 状态缓冲与流式 Delta 分离 + 缺口检测/快照恢复协议），并建设 SQLite `rpc_idempotency` 幂等中间件。
  3. **Step 0.3（安全切换 `IPCBackend`）**：**仅在 Step 0.1 鉴权与越权阻断单测通过后**，将 `internal/chatbridge/backend.go` 的 `IPCBackend` 切换为**经鉴权中间件分发的进程内直调**（严禁绕过中间件直调 Store）。
  4. **Step 0.4（SDK 与依赖护栏）**：合并 `internal/client`（封装 `daemon_client.go` 与 `agentclient.go`），新增 `internal/app/arch_guard_test.go` 记录当前存量直连包与 `os.*` / `exec.Command` 白名单棘轮。
- **阶段退出条件（Exit Gates）**：
  - [x] **权限与越权阻断**：100% 已注册 RPC 完成元数据声明（未声明方法单测断言被拒）；默认移动端设备调用 `LocalOnly` / 未授权写 RPC 必返 `local_only` / `forbidden_scope`；撤销 `scope_rev` 后存量连接即时失效；聊天触发未授权执行被拦截。
  - [x] **断线恢复与幂等**：单测覆盖 Daemon 重启（`instance_changed`）、状态缓冲溢出（`buffer_overflow`）触发 `resync_required` 全量快照恢复；`rpc_idempotency` 覆盖同 key 重放、并发 `in_progress`、异参 `idempotency_conflict` 及重启后去重。
  - [x] **跨端契约一致性**：`daemon.describe` 与核心域强类型 DTO / 错误码单测通过，确认不含桌面 UI 私有字段或原始 DB 列。
  - [x] **客户端依赖约束**：`arch_guard_test.go` 绿灯，`chatbridge` 进程内直调不再经由 Unix socket 回拨且无绕过中间件路径；`/v1/*` 兼容不变，Android 无需同步发版。
- **参考观测指标（不作为验收门槛）**：`chatbridge` 本机回环序列化开销下降、核心契约匿名结构体数量减少。

### Phase 1：消除双写者（桌面端数据 / 频道 / Quota / AI / Catalog 收口 Daemon）

- **目标**：彻底取消无 Daemon 进程内降级模式，消灭本地数据库直连与「一功能三写」重复实现。
- **核心改动清单**：
  1. 桌面启动改为强依赖本机 Daemon（自动拉起、自动重连；失败时展示诊断与一键修复入口），移除 `internal/app/channels_driver.go` 中的 `channels.Open`、`channels.NewHub` 与全部 50 处 `daemonBacked` 分支；清理 21 个文件中对 `st.store` 的直接调用。
  2. 将 `internal/app/app.go` 中的 `settingsStore`、`projectsStore`、`tabsStore`、`index` 切换至 Daemon 已有 RPC；将 `wsStore`、`diff-notes.json`、`remote-cache.sqlite` 收口为 Daemon 内部管理。
  3. 统一 `quota.*`：把冷却控制、缓存与主机列表汇总收口进 `internal/daemoncmd/quota_rpc.go`，移除 `internal/app/quota_ui.go` 与 `internal/chatbridge/quota.go` 的重复状态机。
  4. 新增 `agent.catalog` / `agent.options` RPC（整合引擎探测、模型/思考/模式目录与 Skill 列表及缓存），移除 `internal/chatbridge/member_options.go` 对 `modernc.org/sqlite`、`acpservice`、`bilicontext`、`launch`、`skillsapi` 的直接依赖。
  5. 将 `internal/app/{ai,completion,inline_edit}.go` 切换至 Daemon 的 `ai.complete`（及按需补齐的流式接口），统一继承 Daemon 代理设置。
- **阶段退出条件（Exit Gates）**：
  - [x] **业务数据单写者**：`internal/app` 与 `internal/chatbridge` 中零 `*.Open` 本地 SQLite/Store 直连（仅 Daemon 进程持有打开句柄），`daemonBacked` 分支与桌面 `channels.Hub` 实例清零。
  - [x] **客户端依赖约束**：`arch_guard_test.go` 白名单按 Phase 1 目标收紧并通过，`chatbridge/member_options.go` 不再 import `modernc.org/sqlite` 等 6 个核心包。
  - [x] **断线恢复**：桌面模拟 Daemon 崩溃/重启后自动重连并通过 `resync_required` 快照恢复视图，不回退到直读本地库；失败态正确展示诊断与修复入口；覆盖成员复制与档案级联（复盘 `025`）定向单测。
  - [x] **契约一致性**：桌面 `quota` / `agent.catalog` 与 `chatbridge` 读取同一份 Daemon 状态源，无三份独立状态机。
- **参考观测指标（不作为验收门槛）**：预计可削减 `internal/app` + `internal/chatbridge` 约 6,000–10,000 行重复代码。

### Phase 2：跨端统一协议 `/v2/rpc` WS 推流与 Android 迁徙瘦身

- **目标**：正式上线 `/v2/rpc` 与 `/v2/blob`，用带恢复保证的实时推送取代轮询，将 Android 改造为首个标准薄客户端样板。
- **核心改动清单**：
  1. 在 Daemon 网关层实现 `/v2/rpc` WebSocket（复用 Tailscale / 局域网 Pinned TLS / Relay E2EE 通道）与 `/v2/blob` 流式上传下载接口。
  2. 上线 **Unified Projection & Budget Middleware**（`view` / `max_bytes` / 游标续传），统一替换 `internal/channelsapi/mobile.go` 散点裁剪。
  3. 接入 `internal/protocol` → OpenRPC / JSON Schema → Android Kotlin DTO / WS RPC Client 自动代码生成管线。
  4. 按域渐进迁移 Android：`inbox/messages`（先接 `/v2/rpc` 事件流消灭轮询）→ `runtime` → `members/profiles` → `workspace` → `quota`；在桌面手机配对管理面板补齐按设备分项授权/撤销开关；待观察窗口稳定后渐进下线 `/v1/*`。
- **阶段退出条件（Exit Gates）**：
  - [x] **跨端契约一致性**：桌面与 Android 共用同一份 Schema 导出的 RPC 方法、DTO、错误码与事件语义，CI 校验生成代码与 Schema 无漂移。
  - [x] **断线恢复与幂等**：Android 端到端测试覆盖网络切换、Daemon 重启（`instance_changed`）、长输出溢环（`buffer_overflow`）及写请求超时重发（`idempotency_key` 不重复建消息/建任务）。
  - [x] **权限与帧上限**：按设备授予/撤销 `runtime:control`、`members:write`、`files:write` 等 Scope 实时生效；大消息/大附件严格走投影预算或 `/v2/blob`，无突破 4 MiB 单帧上限；E2EE 握手/排空/令牌轮换回归通过。
  - [x] **客户端依赖约束**：迁移完成的域停止调用 `/v1/*` 与高频轮询（`/v1/*` 仅作桌面兼容保留）。
- **参考观测指标（不作为验收门槛）**：`internal/chatbridge` 手写路由及 `android/core` 手写 JSON 解析代码显著下降；消息推送延迟降至毫秒级。

### Phase 3：合并双 SSH 栈与文件 / Git 全量 Daemon 化

- **目标**：统一本机与远端执行路由，让所有客户端在授权范围内透明操作本机与 SSH 远端项目。
- **核心改动清单**：
  1. 合并 `internal/app/remote.go`（及 `remote_*.go`）与 `internal/remotessh/` 为 Daemon 内单一 `HostRouter`；将 SSH 密码质询、安装进度与连接日志抽象为标准 RPC + 事件。
  2. 补齐 `git.{log,graph,blame,show,stash,rebase,cherryPick,discard}` 与工作树组相关 RPC；将 `internal/app/{gitworkbench,branches,worktrees,blame,diff,git_remote}.go` 切换为统一 RPC（携带 `host`），废除桌面本地 `gitread`/`gitwrite` 直调与 `git.run` 字符串拼命令。
  3. 收口 `internal/app` 剩余 `files` 与业务 `os.*` 文件操作至 `files.*` RPC 与 `/v2/blob`。
- **阶段退出条件（Exit Gates）**：
  - [x] **业务数据与执行单源**：本机与远端项目走同一套 `HostRouter` 与 `git.*` / `files.*` RPC，晚到回调按 `attempt` 过滤、密码质询取消不重弹。
  - [x] **客户端依赖约束**：`arch_guard_test.go` 清零桌面端对 `gitread`/`gitwrite`/`gitlog`/`gitgraph` 及非原生选择器业务 `os.*` 的直接依赖。
  - [x] **权限隔离**：配对设备未获 `files:write` / `git:write` / `terminal:use` 时无法经本机或远端 `host` 参数越权执行。
  - [x] **契约一致性**：远端与本机 RPC 返回统一 DTO 与错误码（远端断连明确返回 `host_unavailable`）。
- **参考观测指标（不作为验收门槛）**：桌面端 2,700+ 行并行 SSH 栈退出维护。

### Phase 4：LSP / VFS 下沉评估与 `internal/app` 彻底薄壳化

- **目标**：完成最后的重型非 UI 能力下沉，让桌面端只依赖薄 SDK 与 UI 框架。
- **核心改动清单**：
  1. 将 `internal/app/lsp*.go` 中的语言服务器进程管理、探测、安装与项目级复用迁入 Daemon `lsp.*` RPC，多窗口/多端共享实例。
  2. 评估 `internal/app/vfs.go`（远端共享目录挂载）是否由 Daemon 按主机统一生命周期管理。
  3. 更新 `docs/architecture.md` 与 `AGENTS.md` 中的架构说明与守护规则。
- **阶段退出条件（Exit Gates）**：
  - [x] **客户端依赖约束（部分达成，见第八节遗留边界）**：`internal/app` 不再 import 任何 daemon 域包（`hostrouter`/`lspapi`/`vfsapi`/`filesapi`/`gitapi`/`gitwriteapi` 等），`internal/lsp` 仅保留纯规格/位置/安装提示助手；terminal/频道/项目 UI 的既有依赖保留在棘轮 caps 内，`arch_guard_test.go` 进入终态严控。
  - [x] **契约与跨平台**：定向 LSP / 编辑器跳转 / 重命名及 `CGO_ENABLED=0 go build ./... && go vet ./...` 与 `make build` 全部通过。
  - [x] **恢复与生命周期**：UI 窗口重启后能无缝重接 Daemon 托管的 LSP 会话而不丢失项目级服务状态。

---

## 六、历史踩坑与防回归约束（强制关联 Postmortem）

后续按本方案分阶段改动时，必须严格遵守以下历史复盘红线：

| 关联复盘 | 核心红线 | 重构中的具体落实 |
|---|---|---|
| [002](../postmortem/002-mygo-beta14-goroutine-ui-context.md) / [003](../postmortem/003-mygo-reactive-key-remount-focus-loss.md) / [012](../postmortem/012-scrollview-reset-on-reactive-rebuild.md) / [013](../postmortem/013-workspace-card-inconsistent-pane-backgrounds.md) | mygo 主线程写入、稳定 Key、持久化滚动与统一底色 | `internal/client` 事件回调回到 `internal/app` 一律经 `a.post`；RPC 异步加载状态不得混入页面响应式 Key；`ScrollView` 绑定持久化 `ScrollState`；非编码页背景遵循单一真相源 |
| [004](../postmortem/004-acp-fail-close-race.md) / [005](../postmortem/005-remotessh-subscribe-and-late-callback.md) | ACP 终态广播顺序与 SSH 订阅就绪 | 失败路径先置终态并广播再 `Close()`；统一 `HostRouter` 必须等 `events.subscribe` 确认后再派发，按 `attempt` 过滤晚到回调并携带显式 `EventReason` |
| [006](../postmortem/006-cron-mcp-ticket.md) / [007](../postmortem/007-snapshot-cancel.md) / [008](../postmortem/008-rewind-restore-failure.md) / [009](../postmortem/009-cron-overlap.md) / [010](../postmortem/010-snapshot-write-lease.md) | 票据校验、取消重检、原子回滚、Cron 防重叠与写租约快照 | 迁徙 `channels` / `cron` / `snapshot` 接口时完整保留执行 ID 校验、写租约内采样结束快照及恢复成功后再提交回退的事务边界 |
| [011](../postmortem/011-duplicate-ui-editor-component.md) | 禁止重复造组件与遗留双轨 | 不得在新旧两套路径并行完成业务后长期保留冗余代码，每个 Phase 收尾必须删除已被替代的旧路径 |
| [014](../postmortem/014-dsh-bili-output-budget-collapse.md) / [016](../postmortem/016-managed-context-window.md) / [017](../postmortem/017-agy-parallel-fold.md) / [019](../postmortem/019-context-engine-selection-and-resume.md) / [026](../postmortem/026-builtin-context-budget-and-storage.md) / [027](../postmortem/027-context-retrieval-loop.md) | 上下文引擎以执行端为准及计量/恢复边界 | `agent.catalog` / `agent.start` 必须以执行端（`host`）配置为准，禁止桌面或网关替远端覆盖引擎选择；保留原生压缩兜底与按会话隔离 |
| [015](../postmortem/015-mobile-chat-ipc-frame.md) | 4 MiB 单帧上限与序列化前裁剪 | 统一投影中间件必须在编码成 IPC/WS 帧**之前**执行裁剪与预算分页，大文件/图片附件一律走 `/v2/blob` |
| [018](../postmortem/018-phone-pairing-restart.md) / [020](../postmortem/020-phone-relay-e2ee-handshake-and-close.md) / [021](../postmortem/021-android-repair-clears-pairing.md) / [022](../postmortem/022-pairing-pending-token-rotation.md) / [023](../postmortem/023-pairing-multi-route-resume-and-fingerprint.md) / [024](../postmortem/024-android-chat-main-thread.md) | 配对安全、E2EE 流排空与令牌轮换 | `/v2/rpc` 严格复用既有 Tailscale / 局域网 Pinned TLS / Relay E2EE 通道与待定令牌原子轮换逻辑；配对与 Daemon 管理维持仅本机 IPC；Android 阻塞 IO 均在后台线程且旧请求不得误清授权 |
| [025](../postmortem/025-member-profile-copy-sync-and-handle-lifecycle.md) | `@Handle` 不可变、覆写重算与禁止绕过 Daemon | 成员/档案一切写入必须经 Daemon RPC 与 `Store` 统一校验，彻底移除 UI 侧旁路写库 |

---

## 七、已拍板架构决策基准（评审结论 `#1564`）

以下 4 项决策已正式拍板，作为后续所有设计与编码工作的基准约束：

| 决策项 | 正式结论 |
|---|---|
| 跨端主协议 | **采用 JSON-RPC over WebSocket（`/v2/rpc`）+ HTTP 二进制流（`/v2/blob`）**。桌面保留 Unix Socket（Windows 预留 Named Pipe），共享同一套业务契约；`/v1/*` 渐进退出。 |
| 无 Daemon 降级 | **正式取消**。Daemon 自动启动、自动重连，失败时展示诊断与一键修复入口，禁止回退到 UI 直接操作业务数据库。 |
| 移动端权限模型 | **默认最小权限，支持按设备单独授权与即时撤销**。配对/Daemon/凭据管理永久限定仅本机；聊天触发 Agent 执行受发起方执行权限约束（详见 3.2.2 权限矩阵）。 |
| 实施推进顺序 | **Phase 0 → Phase 1 → Phase 2 严格串行推进**。允许提前设计跨端契约与 Schema，暂不并行实施 Android 迁移。 |

### 启动 Phase 0 实施前待安排事项

1. **排期与任务拆解**：待确认启动时间后，按 Phase 0 的 `Step 0.1 → 0.2 → 0.3 → 0.4` 拆解 PR 与验收用例并分派成员。
2. **授权 UI 入口确认**：Phase 2 之前需在现有桌面「手机配对管理面板」内确定按设备分项授权 / 一键撤销开关的交互位置（遵循复盘 `011`，复用既有配对设置组件，不新建平行页面）。

---

## 八、实施状态与验收记录（2026-12-31）

### 8.1 分阶段交付

| 阶段 | 结果 | 提交 | 关键交付 |
|---|---|---|---|
| Phase 0 | ✅ 通过 | `2615be9` | `CallerContext` + 16 Scope + `DefaultMobileScopes`/`IsAssignableMobileScope`；`rpc.MethodMeta`/`RegisterWithMeta`/`ValidateAllMeta` 与 fail-closed `AuthMiddleware`；`phone-pairing.json` 设备级 Scope/`scope_rev` 与即时撤销；Chat-to-Execution Guard（TurnPolicies + MCP 拦截审计）；`instance_id`/`seq` 事件恢复、`rpc_idempotency`、`IPCBackend` 进程内直调、`internal/client` 与 arch_guard。 |
| Phase 1 | ✅ 通过 | `3ee8a22` | 取消无 Daemon 降级；settings/projects/tabs/workspace/diffnotes/sessions/quota/catalog/AI 全量 RPC；`daemonCache` + `remote-cache.sqlite` 单源；`quotaCoordinator` 单源；`aiapi` 下沉；`channels.*` 控制面 RPC 与 21 个 app 文件清零 `.store.`；频道测试全量迁 RPC 夹具；`daemonBacked`/`appChannelDriver` 与 app 本地 Hub 清零。 |
| Phase 2 | ✅ 通过 | `b0a0e55` | `/v2/rpc` WS + `/v2/blob`、投影预算、OpenRPC/Android `GeneratedRpc.kt` 生成管线、Android 各域迁移与按设备 Scope 授权/撤销、E2EE 回归；`events.poll` 公共订阅仍强制设备鉴权并按 Scope 过滤。 |
| Phase 3 | ✅ 通过 | 本次提交 | `internal/hostrouter` 取代 `internal/remotessh` 与 app 双 SSH 栈（`hosts.*` RPC + `host.*` 事件 + `--daemon-stdio` 隧道 + 密码质询 challenge/attempt、取消不重弹）；`git.*`/`branches.*`/`workspaces.*` 61 个 RPC 与 `files.*` 11 RPC 支持 `host` 路由（`Auth → HostRoute → Idempotency`）；app `git_gateway.go`/`files_service.go` 全量 RPC，`gitread`/`gitwrite`/`gitlog`/`gitgraph`/`gitdiff`/`gitx` 清零；业务 `os.*` 仅余原生选择器/剪贴板/上传源等边界（arch_guard：`os` 28、`exec` 6）；`channels` worktree 隔离补齐 `git:write` 校验与审计；openrpc 同步 `HostRoutable`。 |
| Phase 4 | ✅ 通过（含遗留边界） | 本次提交 | `internal/lspapi` 29 个 `lsp.*` RPC + `lsp.*` 事件（多窗口/多端共享 workspace、诊断回放、安装/重启/空闲回收）；`internal/vfsapi` 5 个 `vfs.*` RPC + `vfs.status.changed`，app `vfs.go` 改纯 RPC 薄客户端；app LSP 进程管理/`lsp_remote.go` 删除，`onLSPDiagnostics` 双轨清理；新增窗口重接与跳转/重命名定向测试；更新 `docs/architecture.md`、`AGENTS.md`、`README.md`、`docs/chatbridge.md`。 |

### 8.2 验证命令与结果

- `gofmt -l`（变更文件）无输出；新增/变更非测试源码脱敏扫描无个人路径、公司名或内部代号。
- `GOTOOLCHAIN=auto go build ./... && GOTOOLCHAIN=auto go vet ./...` 通过。
- `CGO_ENABLED=0 GOOS=linux|windows GOTOOLCHAIN=auto go build ./...` 通过。
- daemon 侧：`go test ./internal/protocol ./internal/rpc ./internal/hostrouter ./internal/vfsapi ./internal/lspapi ./internal/filesapi ./internal/gitapi ./internal/gitwriteapi ./internal/channels ./internal/daemoncmd ./internal/channelsapi ./internal/settingsapi ./internal/chatbridge -count=1` 通过。
- app 侧：变更测试文件 141 个用例通过；LSP/编辑器定向用例 `-race -count=1` 与 `-count=3` 通过；新增 `TestLSPWindowRestartReattachesDaemonWorkspace`、`TestLSPDocumentDefinitionAndRenameThroughDaemon`、`TestDiagnosticsFollowTheirVersion`（事件路径）。
- `TestArchGuard`：149 files、28 internal packages、`os` 28/28、`exec` 6/6。
- `make build` 更新 `build/<os>-<arch>/`。

### 8.3 遗留边界

1. **app 仍未达到「仅 `client`/`protocol` + mygo」的物理终态**：终端/Agent 会话、频道 UI、项目/工作区 UI 仍保留 `acp`/`acpservice`/`agentsession`/`channels`/`projects`/`workspace`/`launch`/`policy`/`skillsapi`/`bilicontext` 等既有依赖与 caps；Phase 4 已将所有 daemon 域包（`hostrouter`/`lspapi`/`vfsapi`/`filesapi`/`gitapi`/`gitwriteapi` 等）设为禁止 import，并将 `os`/`exec` 收敛到原生边界。`internal/lsp` 仅余纯规格/位置/安装提示/格式化命令助手（11 文件，构造器与进程启动调用已被 arch_guard 禁止）。
2. **`/v1/*` 兼容层与 `CallerOptionalToken`**：为桌面旧链路保留；新功能一律走 `/v2/rpc` 或 HostRouter 隧道，不再扩展 `/v1`。
3. **`git.run`**：保留为 LocalOnly 诊断/兼容入口，App 与配对设备均不再调用；后续可评估彻底移除。
4. **远端 shell/远端 VFS**：依赖远端 `codebayd` 与当前 daemon 同版本；远端 LSP 事件由 HostRouter 带 `payload.host` 转发。远端 host key 交互式确认（`ask`）在无 TTY 环境下不支持，只支持 `accept-new`/`yes`/keychain。
5. **`/v2` 移动端白名单**：`files.*`/`git.*`/`lsp.*`/`vfs.*` 目前未加入 Android `mobileMethod` 白名单，跨端开放需按 v2 权限矩阵与投影预算单独评审后放开。
6. **远端二进制与签名**：LSP 安装与远端 daemon 同步未做独立签名校验，沿用现有 SHA-256 对账；后续可在 `lsp.install` 增加签名校验。
