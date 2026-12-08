# 调查：把 Mutagen 当 Go 库直接引入 CodeBay 的好处与问题

> 2026-12-08。背景：共享目录 MVP（[研究文档 §8.7](2026-12-07-shared-virtual-directory.md)）目前用 `exec` 调系统 `mutagen` CLI（internal/app/mutagen.go）。用户问：Mutagen 本身是 Go 写的，能否直接 import 它的代码（当库用），先调查好处和问题，不急着改。
> 本文只做调查与选型，不改代码。所有结论基于实测仓库源码（master + v0.18.1）与官方文档。

## 0. 结论速览

- **能 import，但不是「引个库就完事」**：Mutagen 官方嵌入是 *experimental*，没有稳定公共 Go API；而且**远端 agent  bundle 仍是必须单独交叉编译、随包发行的外部产物**，import 省不掉它。
- **进程内托管 daemon 有一堆集成坑**（全局信号、stderr 日志、cobra 全局态、prompting 回调、同步寿命绑定 app）。
- **懒路径推荐**：若目标是「去掉 brew 依赖 / 锁版本」，走 **路线 B**——源码构建纯 MIT 的 mutagen 二进制 + linux agent bundle 内置进 app，用隔离数据目录跑 `daemon run` 子进程，**保留现有 exec 同步代码**（小 diff）。真·库嵌入（路线 C1）只在需要深度结构化同步状态/冲突 UI 时再上。
- 许可：默认源码构建（不带 `mutagensspl` tag）= **纯 MIT**；官方 release 二进制含 SSPL 增强，**不要直接打包官方二进制**。

## 1. Mutagen 架构与「可嵌入面」（实测）

三件套：**CLI**（`cmd/mutagen`）+ **daemon**（每用户单实例后台进程，托管 sync/forward 会话）+ **agent**（`cmd/mutagen-agent`，部署到远端端点）。CLI 的所有会话命令都通过 **gRPC over IPC**（unix socket / Windows named pipe）发给 daemon。

官方嵌入文档（https://mutagen.io/documentation/introduction/daemon/ 「Embedding」）明说 *experimental*，两步：
1. 设 `MUTAGEN_DATA_DIRECTORY`（绝对路径）→ 隔离的数据目录 + IPC endpoint + 锁（默认 `~/.mutagen`）。
2. 可选：由宿主进程直接托管 daemon——调用隐藏的 `mutagen daemon run` 入口（`daemon start` 会后台化，`run` 不会）。

可 import 的包（实测源码）：
- `cmd/mutagen/daemon`（**package daemon，可 import**）导出 `DaemonCommand`（cobra），内含隐藏 `runCommand{RunE: runMain, Hidden: true}`。`runMain` 流程：`daemon.AcquireLock()` → `signal.Notify(TerminationSignals)` → `forwarding.NewManager` + `synchronization.NewManager` → `grpc.NewServer` 注册 daemon/prompting/forwarding/synchronization 服务 → `ipc.NewListener(endpoint)` → `server.Serve` → select{信号 / `daemonServer.Termination` / serverErrors}。
- `cmd/external`（doc.go + flags.go）导出嵌入开关，须在 `init()` 设：`DisableDaemonAutostart bool`（等价 `MUTAGEN_DISABLE_AUTOSTART=1`）、`UsePathBasedLookupForDaemonStart bool`（宿主非 mutagen CLI 时用 PATH 找 mutagen 起 daemon）。v0.18.1 已存在。
- `pkg/service/synchronization`（`synchronization_grpc.pb.go`，生成代码已 check-in）→ 标准 gRPC 客户端 `NewSynchronizationClient(conn)`，方法 Create/List/Flush/Terminate/Pause/Resume…（FullMethodName `/synchronization.Synchronization/Create` 等）。**这是「结构化状态」的来源**。
- `pkg/daemon`：`EndpointPath()`（`<data>/daemon/daemon.sock`）、`AcquireLock()`（`daemon.lock`）、register_darwin/windows。
- `pkg/agent`：`ExecutableForPlatform(goos, goarch, outputPath)` 从 bundle 解压 agent；`BundleName = "mutagen-agents.tar.gz"`；`ExpectedBundleLocation`（Default=可执行文件同目录或 FHS libexec；BuildDirectory=仅集成测试）。
- `pkg/synchronization`（controller/manager/session/state/core…）= 同步引擎本体。
- `pkg/api/models/{synchronization,forwarding,types}`：**只是「人类可读配置文件」的模型**（doc.go 原文），**不是 client API**，别误当 SDK。

不可 import / 注意：
- `cmd/mutagen` 本身是 **package main**，不能当库 import。`cmd/mutagen/tagcheck.go` = `//go:build !mutagencli` → `panic("executable built with without correct tag")`；agent 同理需 `-tags mutagenagent`。这些是 **main 包的构建守卫**，import 子包（daemon/sync）不触发。
- `cmd/mutagen-sidecar` 也是 package main，是**容器 sidecar 入口**（images/sidecar/linux/Dockerfile，供 garden 之类 dev-container 用），不是给桌面 app 的库。

## 2. 好处（import 的吸引力）

1. **去外部依赖**：不再要求用户 `brew install mutagen`、不依赖 PATH、版本随 app 锁定，单安装包即可用。
2. **结构化状态**：直接拿 gRPC 的 List/Create/Flush（staging 进度、conflict、problem、receiver_state），不用解析 CLI 文本 → 同步状态/冲突 UI 可深度集成。
3. **程序化控制**：flush 带 `context` 取消、与 app 生命周期/取消语义统一；错误是 typed gRPC status 而非 exit code + stderr。
4. **隔离**：`MUTAGEN_DATA_DIRECTORY` 让 app 自带独立 daemon 实例，不与用户手动跑的 mutagen 冲突。
5. **许可干净**：默认源码构建（无 `mutagensspl`）= 纯 MIT（LICENSE 原文：除 sspl/ 目录外全部 MIT）。

## 3. 问题与代价（实测证据）

### 3.1 没有稳定公共 API（最大风险）
- 官方文档：embedding **experimental**；「The API that session management commands use to communicate with the daemon **isn't currently stable**」，升级需重启 daemon。
- `pkg/*` 无兼容性承诺；`pkg/api/models` 只是配置模型不是 SDK。
- 最新 release **v0.18.1（2025-02-24）**，master 已领先（go.mod `go 1.25.0`、grpc v1.80.0、protobuf v1.36.11、`go.yaml.in/yaml/v4 v4.0.0-rc.4`）。→ 要用就得 **pin 具体 commit/tag**，升级自担破裂。

### 3.2 agent bundle 仍是外部产物（import 省不掉）
- BUILDING.md 原文：`go get`/`go install` 得到的是**不完整安装**，因为需要一捆交叉编译的 agent 二进制随可执行文件发行。
- bundle **不是 go:embed**：`pkg/agent/bundle.go` 在**可执行文件同目录**（或 FHS libexec）找 `mutagen-agents.tar.gz`。
- 必须自己交叉编译 `cmd/mutagen-agent`（`-tags mutagenagent`）并 tar（条目名 `linux_amd64`/`linux_arm64`…，见 scripts/build.go `target.Name()`）。
- **Mac↔Linux 场景只需 linux agent**：本地端点原生、无需 agent；远端 linux agent 纯 Go（`CGO_ENABLED=0`）。这与本仓现有 `resources/codebay-linux.xz`（Makefile 交叉编译 linux daemon）是同一套路，可复用经验。
- 打包细节：bundle 要放在 app 可执行文件旁（`.app/Contents/MacOS/`）或 libexec；需纳入签名/公证。

### 3.3 cgo 取舍（与本仓纯 Go 构建冲突）
- `pkg/filesystem/watching/watch_recursive_darwin_cgo.go` = `//go:build darwin && cgo`，用 `github.com/fsnotify/fsevents`（cgo）做 macOS 原生递归监听。
- **本仓 mygo build 默认 `CGO_ENABLED=0`**（实测 `mygo@v0.11.1/cmd/mygo/proc.go:91-92`：env 未设则置 0；sqlite 用 modernc 纯 Go、ghostty 用 purego）。→ import mutagen 后 **darwin 原生 FSEvents 被排除**，回退 portable 轮询监听。
- 这与现有 `--watch-mode=portable` 一致，**无回归**，但也拿不到原生加速。要原生就得开 cgo → 破坏纯 Go 交叉编译简洁性、darwin 构建需 Xcode clang。
- linux agent 一律 `CGO_ENABLED=0`（scripts/build.go：仅 darwin-on-darwin 开 cgo）；SSPL 的 linux fanotify 递归监听（`watch_recursive_linux_sspl_fanotify.go`）默认不启用。

### 3.4 进程内托管 daemon 的集成坑
- **全局信号**：`runMain` 调 `signal.Notify(SIGINT/SIGTERM…)`，与 CodeBay 自身信号处理抢；进程内跑会互相干扰。
- **日志污染**：daemon logger 写 `os.Stderr`（`MUTAGEN_LOG_LEVEL` 可调级别但仍是 stderr）。
- **cobra 全局态**：import 的 cmd 包 `init()` 改 `cobra.EnableCommandSorting`/`MousetrapHelpText` 等进程级全局。
- **prompting host**：SSH 密码/passphrase/hostkey 提示经 prompting 服务回调；CLI 模式由 CLI 托管，库模式要自己接 `pkg/prompting`（或靠 SSH ControlMaster 免提示）。
- **单实例锁**：`daemon.AcquireLock()` 每数据目录单实例 → 必须用 `MUTAGEN_DATA_DIRECTORY` 隔离。
- **同步寿命绑定 app**：进程内 daemon 随 app 退出而停，**改变现有「外部 daemon 后台持续同步」行为**（closeRemotes 只 flush 不 terminate，靠外部 daemon 续跑）。
- **os.Exit 风险**：若改为进程内执行 cobra CLI 命令（路线 C2），错误路径可能 os.Exit，需逐一排查。

### 3.5 依赖膨胀与工程量
- 新增重依赖：`google.golang.org/grpc` + `protobuf` + `genproto/googleapis/rpc`、`spf13/cobra`+`pflag`、`fatih/color`、`fsnotify/fsevents`(darwin cgo)、`Microsoft/go-winio`、`hectane/go-acl`、`bmatcuk/doublestar/v4`、`eknkc/basex`、`mutagen-io/extstat`、`mutagen-io/gopass`、`zeebo/xxh3`、`go.yaml.in/yaml/v4`(**RC**)。
- 已有可复用（MVS 取高版本）：`klauspost/compress`(本仓 1.18.6 ≥ mutagen 1.18.5)、`x/sys`、`x/net`、`x/text`、`google/uuid`、`dustin/go-humanize`、`mattn/go-isatty`。
- 二进制预计 +~10–20MB（现 app 33MB）；构建变慢；go 1.27.3 ≥ mutagen go 1.25.0 兼容。
- 路线 C1 集成量：**数百行**（daemon 托管 + gRPC client + prompting + 状态映射 + 生命周期）+ 构建系统改造（agent 交叉编译/打包/签名）。对比现状 ~5 个 exec 调用（buildSyncArgs/flush/terminate/list/create）。

## 4. 三条路线对比

| 维度 | A 现状：exec PATH 上的 CLI | B 内置源码构建二进制 + app 托管隔离 daemon 子进程 | C1 真 import：进程内 daemon + gRPC 客户端 |
| --- | --- | --- | --- |
| 去 brew/PATH 依赖 | ✗ 用户自装 | ✓ 随 app | ✓ 随 app |
| 版本锁定 | ✗ 漂移 | ✓ pin 源码 tag | ✓ pin commit |
| 结构化状态/冲突 UI | ✗ 解析文本 | ✗ 仍解析文本（可加 `--format`?） | ✓ gRPC 原生 |
| 代码改动 | 0 | 小（二进制路径解析 + env + daemon 子进程起停） | 大（数百行 + 不稳定 API） |
| 构建改动 | 0 | 中（源码构建 CLI + linux agent bundle + 打包签名） | 中-大（同左 + 依赖膨胀） |
| API 稳定性风险 | 低（CLI 接口稳） | 低（CLI 接口稳） | **高（experimental/unstable）** |
| 进程耦合/信号/prompting 坑 | 无 | 无（子进程隔离，CLI 自管 prompting） | **有（见 3.4）** |
| 退出后后台同步 | ✓ 外部 daemon 续跑 | 可选（detached 子进程续跑 / 随 app 停） | ✗ 随 app 停 |
| agent bundle | 用户 brew 自带 | **需自建自管** | **需自建自管** |
| 许可 | brew 源码构建 MIT | 源码构建纯 MIT（勿打包官方 SSPL 二进制） | 纯 MIT（无 mutagensspl） |
| cgo | 无关 | CGO_ENABLED=0 → portable（同现状） | CGO_ENABLED=0 → portable；要原生需开 cgo |

> C2（import `cmd/mutagen/sync` 等 cobra 子命令在进程内执行）介于 B/C1 之间：复用 argv 逻辑，但 cobra 全局态/os.Exit/信号坑仍在，不推荐。

## 5. 推荐（ponytail）

**现在不要把 Mutagen 当 Go 库 import。** 「直接引用代码」的吸引力被三件事抵消：① 无稳定公共 API（experimental）；② agent bundle 照样要自建自发，import 不省事；③ 进程内 daemon 把信号/prompting/日志/寿命坑引进 app 进程。为当前 ~5 个 exec 调用引入 grpc/protobuf/cobra 一大家子，性价比低。

**若真实目标是「去掉 brew 依赖 / 锁版本 / 单安装包」→ 走路线 B（懒甜点位）：**
- 源码构建 mutagen CLI（**不带 `mutagensspl`**，纯 MIT；`CGO_ENABLED=0` 保持纯 Go，watching 用 portable，与现状一致）。
- 交叉编译 **linux/amd64 + linux/arm64** agent（`-tags mutagenagent`，`CGO_ENABLED=0`）→ tar 成 `mutagen-agents.tar.gz`（条目名 `linux_amd64`/`linux_arm64`）。
- 把 CLI + bundle 放进 `.app`（bundle 置于可执行文件同目录 `Contents/MacOS/` 或 libexec），纳入签名/公证。
- app 起一个**隔离 daemon 子进程**：env `MUTAGEN_DATA_DIRECTORY=<app 私有目录>` + `MUTAGEN_DISABLE_AUTOSTART=1`，命令 `mutagen daemon run`；退出时经 gRPC `Daemon.Terminate` 或信号停（想要后台续跑就 detached）。
- **现有 internal/app/mutagen.go 几乎不动**：把 `ensureMutagen` 的 `exec.LookPath` 换成内置二进制路径；create/flush/terminate/list 仍 exec，但指向内置 CLI + 隔离 env。小 diff 拿到「去 brew + 锁版本 + 单包」绝大部分收益。
- 构建草案（Makefile，复用现有 linux 交叉编译套路）：
  ```make
  # 伪码：源码构建 mutagen + linux agent bundle（pin v0.18.1 或某 commit）
  mutagen-bin:
  \tCGO_ENABLED=0 go build -tags mutagencli -trimpath -ldflags '-s -w' -o .build-helpers/mutagen github.com/mutagen-io/mutagen/cmd/mutagen
  agents:
  \tGOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags mutagenagent -o .build-helpers/linux_amd64 github.com/mutagen-io/mutagen/cmd/mutagen-agent
  \tGOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -tags mutagenagent -o .build-helpers/linux_arm64 github.com/mutagen-io/mutagen/cmd/mutagen-agent
  \ttar czf resources/mutagen-agents.tar.gz -C .build-helpers linux_amd64 linux_arm64
  ```
  （注：`cmd/mutagen` 是 main 包，`go build` 它需 `-tags mutagencli` 否则 tagcheck panic；构建 CLI 时加 `-tags mutagencli`。）

**路线 C1 留作 Phase 2+ 备选**：当且仅当需要深度结构化同步状态/冲突 UI、且愿意 pin commit、自担 unstable gRPC API、接受同步随 app 退出而停时再上。届时优先「进程内 daemon + 生成 gRPC 客户端」，并先解决信号/prompting/日志隔离。

## 6. 待验证 / 开放问题（若推进 B 或 C1）
- agent bundle 在 `.app` 内的确切放置（`Contents/MacOS/` 旁 vs libexec）与签名/公证流程。
- daemon 子进程退出策略：detached 后台续跑 vs 随 app 停（影响现有 closeRemotes 语义）。
- portable watching 在大仓（ignore node_modules 后）的 CPU/延迟实测；是否需要为 darwin 开 cgo 拿 FSEvents。
- pin 哪个版本：v0.18.1（release，稳）vs master commit（新但 yaml v4 RC、grpc 1.80）。
- B 路线下 CLI 状态输出能否结构化（`mutagen sync list --format`?）以减少文本解析。
- 源码构建 mutagen 是否需 `-tags mutagencli` 之外的 tag；SSPL 默认关闭已确认（licenses_nosspl.go `//go:build !mutagensspl`）。

## 7. 参考（实测来源）
- 官方嵌入文档：https://mutagen.io/documentation/introduction/daemon/ （Embedding：MUTAGEN_DATA_DIRECTORY + 隐藏 `daemon run`）
- BUILDING.md：https://raw.githubusercontent.com/mutagen-io/mutagen/master/BUILDING.md （go get/install 不完整；agent 交叉编译 + cgo only darwin；scripts/build.go local/slim/release/release-slim）
- 仓库源码（master）：`cmd/external/flags.go`、`cmd/mutagen/daemon/{main,run}.go`、`cmd/mutagen/tagcheck.go`、`cmd/mutagen-agent/tagcheck.go`、`pkg/agent/bundle.go`、`pkg/daemon/paths.go`、`pkg/service/synchronization/synchronization_grpc.pb.go`、`pkg/filesystem/watching/watch_recursive_darwin_cgo.go`、`pkg/mutagen/licenses_{sspl,nosspl}.go`、`sspl/README.md`、`LICENSE`、`scripts/build.go`、`go.mod`
- 本仓 cgo 立场：`mygo@v0.11.1/cmd/mygo/proc.go:91-92`（默认 CGO_ENABLED=0）；Makefile `resources/codebay-linux.xz` 交叉编译套路。
- 许可背景：mutagen.io blog 2023-02-21（Docker 收购、core MIT、官方二进制含 SSPL 增强）。

## 8. 路线 B 实现状态（2026-12-08 已落地）

按用户「按路线b吧」实现：保留现有 exec 同步代码，去掉 brew 依赖，内置源码构建的 MIT 二进制 + linux agent bundle，隔离 daemon。

- **源码构建**（Makefile `resources/mutagen` 目标，pin `MUTAGEN_VERSION := v0.18.1`）：
  - `go mod download github.com/mutagen-io/mutagen@v0.18.1`（经 goproxy.cn；实测不污染本仓 go.mod/go.sum）。
  - 从模块缓存目录原地构建（mutagen 为主模块，replace 指令生效；`go install pkg@version` 因 go.mod 含 replace 被拒，故不用）：
    - CLI：`CGO_ENABLED=0 go build -tags mutagencli -trimpath -ldflags '-s -w' -o resources/mutagen ./cmd/mutagen`（darwin，13.2 MB）。
    - agents：`GOOS=linux GOARCH=amd64/arm64 CGO_ENABLED=0 go build -tags mutagenagent … ./cmd/mutagen-agent` → `tar czf resources/mutagen-agents.tar.gz linux_amd64 linux_arm64`（5.7 MB；条目名 `linux_amd64`/`linux_arm64` 与 `pkg/agent/bundle.go:124` 的 `fmt.Sprintf("%s_%s",goos,goarch)` 匹配）。
  - 守卫：版本戳 `resources/mutagen.version` + 产物齐全则跳过重建，否则构建（phony `force` 前置让配方每次运行、内部判断）。产物 gitignore，不提交。
  - **许可实测**：`./mutagen legal | grep -ci sspl` = 0 → 纯 MIT（默认 `!mutagensspl`）。
- **入包**：mygo build 把 `resources/` 拷进 `Contents/Resources/` 并签名其中程序 → `Contents/Resources/mutagen` + `Contents/Resources/mutagen-agents.tar.gz`。app 32.9→51.0 MB，dmg 13.4→22.3 MB。
- **二进制解析**（`internal/app/mutagen.go`，复用 `internal/app/remote.go:629 remoteDaemonXZ` 套路）：`bundledMutagen()` 先 `exe/../Resources/mutagen`，再相对 `resources/mutagen`、`../../resources/mutagen`；`mutagenBin()` 内置优先 → PATH 兜底（dev）→ 都无报「run make build」。
- **隔离 daemon（懒实现）**：不写显式 daemon 子进程管理。单点 `mutagenCommand(ctx,args…)` 给每次 exec 设 `MUTAGEN_DATA_DIRECTORY=<homeDir>/.codebay/mutagen`，CLI autostart 自动在该目录起隔离 daemon（后台续跑，合 closeRemotes 只 flush 不 terminate 的现状）。`syncStatus/flushProjectSync/terminateProjectSync/createProjectSync` 统一走此 helper（root-cause 单点，删 `ensureMutagen`）。
- **agent bundle 自动定位**：exec 内置 mutagen 时其 `os.Executable()` = 该路径，`pkg/agent/bundle.go` 默认 `BundleLocationDefault` 在可执行文件同目录找 `mutagen-agents.tar.gz` → app 无需显式管 agent 路径。
- **冒烟实测**（隔离数据目录 /tmp/mgverify，本地↔本地 two-way-resolved）：内置二进制 version=0.18.1、autostart daemon、create+flush 后 beta 收到 alpha 文件内容、terminate + daemon stop 清理 → 引擎与 IPC 通。远端 ssh agent 部署路径由源码确认（bundle 命名 + exe 目录搜索）。
- **测试**：`TestMutagenDataDir`、`TestMutagenCommandEnv`（fake mutagen 于 PATH，断言注入 `MUTAGEN_DATA_DIRECTORY`）；删旧 `TestEnsureMutagenMissing`。`make test` 全绿、`make build` exit 0。

§6 开放问题落地裁决：agent 放置 = `Contents/Resources/`（exe 同目录，非 libexec）；daemon 退出 = detached 后台续跑（autostart，不随 app 停）；pin = v0.18.1；watching = portable（CGO_ENABLED=0，与现状一致，暂不开 cgo FSEvents）。
