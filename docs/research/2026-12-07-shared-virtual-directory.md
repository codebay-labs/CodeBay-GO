# 远端 Claude × Mac 共享目录 —— 方案整理（确认场景版）

> 日期：2026-12-08 · 状态：场景已确认，方案待评审
> 上一版通用调查见本文[附录 B](#附录-b背景调查通用路线对比)，本版按用户确认的场景重新组织。

## 0. 确认的场景

用户原话（m00122）：

> 「Claude 在远端跑，但是能看到我 mac 机器上面共享的目录，可以直接修改、查看、删除等操作，双向实时同步 mac 端修改了，远端也能实时看到。」

精确化：

| 维度 | 确认值 |
| --- | --- |
| agent 执行位置 | **远端服务器**（CodeBay 现状不变） |
| 目录权威副本 | **Mac 本地**（用户日常编辑的那份） |
| 远端能力 | 查看 / 修改 / 删除 / 新建，完整 POSIX 文件操作 |
| 同步方向 | **双向**：Mac 改 → 远端即时可见；远端 Claude 改 → Mac 即时可见 |
| 实时性 | 持续传播，近实时；命令级可压到零窗口 |
| 透明性 | 远端 Claude 看到的就是一个普通目录，不知道它是 Mac 的镜像 |

这是上一版调查里 **S2（远端 agent + 本地目录）+ S3（双端可写）** 的合体。决定性问题「agent 在哪跑」已答：**远端**。据此选型收敛。

## 1. 结论先行

**推荐：Mutagen 双向同步（two-way sync），Mac 为 alpha 端，远端镜像为 beta 端。**

不推荐反向挂载（Mac 起 NFS/SFTP 服务 + `ssh -R` + 远端 mount），三条硬伤：

1. **远端 Linux 挂载权限**：CodeBay 远端 daemon 以普通用户跑（`installRemoteDaemon` scp 到 `$HOME/.codebay`，非 root）。Linux `mount -t nfs` 需要 root；sshfs/fuse 可非 root（内核 FUSE 文档确认 non-privileged mount），但要求服务器装 fuse3 + sshfs，且把 Mac 的 SFTP 经反向隧道暴露给远端，链路复杂。
2. **每操作 RTT 致命**：Claude 在远端跑 git status / rg 全仓 / npm / build，全是遍历型重活。反向挂载让每次 stat/open 都付 server→Mac 的网络往返。RockDesk 基准（60ms RTT，200×4KiB 小文件）：SSHFS 写 70.5s、stat 刷新 7.0s，而本地真文件 14.8s / 0.20s（§附录 B.3）。远端 agent 会卡到不可用。
3. **断线即挂死**：挂载断线 = EIO / 进程卡 U 状态（上一版 go-nfs 探针实测 hard mount 卡死）。同步断线 = 远端副本仍可用，恢复后追平。

同步路线把远端变成**本地速度的真文件**，git/rg/build 原生语义、离线可用、双向 watch 近实时——正好命中「远端跑 agent + 双向实时 + 透明」。且 Mutagen 是单静态二进制、跨平台、远端自动装 agent，与 CodeBay「单二进制 + 自动装远端组件」哲学一致。已有 DDEV、Docker Desktop、Coder/devbox、vagrant-mutagen、claude-remote 等生产背书。

> 「实时」的诚实口径：Mutagen 用文件系统 watch 持续传播（macOS FSEvents 递归监听、Linux inotify），小改动在 LAN 上亚秒级到达对端；不是硬实时。要命令级零窗口，在远端 agent 每条命令前 `mutagen sync flush`（claude-remote / mrun 的成熟做法，§3.4）。

## 2. 为什么是 Mutagen 而不是别的同步工具

| 工具 | 双向 | 实时 watch | 冲突处理 | 远端安装 | 跨平台 | 许可 | 适配度 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| **Mutagen** | ✅ two-way-safe/resolved | ✅ portable（FSEvents/inotify） | ✅ 三方合并 + 冲突策略 | 自动装 `~/.mutagen` agent | 单二进制全平台 | core MIT（官方二进制含 SSPL 组件，源码构建纯 MIT） | **最高**：专为开发目录设计 |
| Syncthing | ✅ | ✅ | 冲突文件 | 常驻进程 + 发现协议 | 全平台 | MIT | 偏重：P2P 发现/常驻/端口，与「按 SSH 目标临时连接」模型不符 |
| rsync + fswatch | 需自拼 | 自拼 | 自己写 | 系统自带（Win 缺） | Win 摩擦 | GPL | 适合 MVP 验证，不适合产品级持续双向 |
| Unison | ✅ | 无持续 watch | ✅ 成熟 | 远端装同版本 | OCaml | GPL | 维护活跃度一般，无 watch 需轮询 |
| 自研 watcher + 现有 RPC | 自己写 | 自己写 | 自己写 | 复用 daemon | — | — | **YAGNI**：等于重造 Mutagen，变更合并/冲突/原子 rename/断线重放全是坑 |

Mutagen 的关键能力（官方文档核实）：

- **同步模式**：`two-way-safe`（默认，双向，冲突仅在不丢数据时自动解决，否则标记冲突）；`two-way-resolved`（alpha 端权威，alpha 的删除/修改覆盖 beta，**无冲突**）。内部三方合并（three-way merge），端点称 alpha/beta（`sync create` 第一个=alpha，第二个=beta）。
- **watch 模式**：`portable`（默认，macOS/Windows 原生递归 watch，Linux/BSD inotify，无原生则 poll 回退）；`no-watch`（纯手动 flush）。
- **flush**：`mutagen sync flush <name>` 手动触发一次同步周期并**阻塞到传播完成**，配合 no-watch 可精确控制同步时机。
- **ignore**：默认传播所有文件；`--ignore-vcs` 忽略 .git 等 VCS 目录；git 风格 ignore 语法；全局 `~/.mutagen.yml` +  per-session。
- **SSH 传输**：用系统 OpenSSH（ssh + scp），honor `~/.ssh/config`（含 ControlMaster/ControlPath），远端自动装 agent，非 root。
- **符号链接/权限模式**：symlink `portable`/`posix-raw`/`ignore`；permissions `defaultFileMode`/`defaultDirectoryMode`（如 0644/0755）。
- **大小限制**：`--max-staging-file-size`、最大条目数，防大文件/海量文件撑爆。

## 3. 推荐架构（CodeBay 具体设计）

### 3.1 拓扑

```
Mac（alpha，权威副本）                 远端服务器（beta，镜像）
/Users/wu/proj  ◄──Mutagen 双向同步──►  ~/.codebay/mirrors/<projectID>
   │  FSEvents watch                      │  inotify watch
   │  用户/编辑器/Finder 直接改             │  远端 Claude 直接改（真文件，本地速度）
   └────────────── SSH（复用现有 master）──┘
                   远端 agent 的 Project.Path 指向镜像目录
```

- 远端 Claude 打开 `~/.codebay/mirrors/<projectID>`，就是一个普通目录，**完全不知道是 Mac 镜像** → 透明。
- Mac 用户改文件 → FSEvents → Mutagen 传播 → 远端 inotify 触发扫描 → 远端可见（近实时）。
- 远端 Claude 改/删文件 → inotify → 传播 → Mac FSEvents → Mac 可见（近实时）。
- 遍历型重活（git/rg/build）在远端真文件上跑，本地速度，不付 RTT。

### 3.2 端点与模式（已锁定，§4）

- **alpha = Mac 本地目录，beta = 远端镜像**。
- **模式 = `two-way-resolved`，Mac 权威**：Mac 改动覆盖远端，无冲突 UI；远端改动在 Mac 未分叉时回传。
- 已知角落：两端同时改同一文件（尤其 .git commit）→ Mac 覆盖远端。兜底见 §4.1。two-way-safe + 冲突 UI 留作 Phase 2 备选。

### 3.3 路径映射

- 默认：Mac `/Users/wu/proj` → 远端 `~/.codebay/mirrors/<projectID>`。远端 agent 的 `Project.Path` 改指向镜像。
- 可选 PATH_IDENTITY（claude-remote 做法）：远端也用 `/Users/wu/proj` 绝对路径（Linux 上创建该路径），消除路径翻译，透明度最高。代价是远端路径不自然、需建目录权限。**默认用镜像路径即可，PATH_IDENTITY 作为可选开关。**

### 3.4 实时性与 flush 钩子

- **持续 watch（默认）**：portable 模式，双端 FSEvents/inotify 持续传播，近实时。满足「mac 改了远端实时看到」。
- **命令级零窗口**：远端 agent 每条 shell 命令前 `mutagen sync flush cb-<projectID>`，确保远端看到 Mac 最新改动再执行；命令后再 flush 把远端产物推回 Mac。claude-remote 的 `$SHELL` wrapper、第三方 mrun（「flush 当前目录的 sync session 并在远端镜像路径跑命令」）、zenn 的 docker+mutagen 构建流程都是这个模式。
- CodeBay 集成点：远端 agent 启动命令走 `remote_launch.go` / `lsp_remote.go` 的 sshOutput 协议，在命令前插 flush（或让远端 daemon 在执行前 flush）。Mac 侧编辑无需 flush，watch 自动传播。

### 3.5 ignore 规则（大仓性能关键）

默认模板（per-session 或 `~/.mutagen.yml`）：

```yaml
sync:
  defaults:
    mode: "two-way-resolved"
    ignore:
      vcs: false            # 决策2：.git 双向同步，不忽略 VCS
      paths:
        - node_modules/
        - .venv/
        - .cache/
        - dist/
        - build/
        - .DS_Store
        - "._*"             # macOS AppleDouble，防污染远端
        - ".git/**/*.lock"   # 忽略 git 瞬时锁，防跨端 stale lock
        - ".git/index.lock"
    symlink:
      mode: "portable"
    permissions:
      defaultFileMode: 0644
      defaultDirectoryMode: 0755
    watch:
      mode: "portable"
```

- `node_modules`/`.venv` 等**不同步**：远端需要时自己 `npm install`/`pip install`（远端跑构建，依赖装远端更快更原生）。海量小文件同步是初始扫描的最大负担。
- `.DS_Store`/`._*` 必须 ignore，否则 Mac 元数据污染远端目录、进 git status。
- `.git` 同步与否是重要决策，见 §4。

### 3.6 生命周期（复用 CodeBay 现有纪律）

| 时机 | 动作 | 复用 |
| --- | --- | --- |
| 连接远端项目 | 引导装 Mutagen（本地 brew / 远端自动 agent）→ `mutagen sync create --name=cb-<id> <macDir> ssh://user@host/<mirrorDir>` | `installRemoteDaemon` 的进度/失败 UI 模式 |
| 会话运行 | portable watch 持续双向；远端命令前 flush | `remote_launch` sshOutput 协议 |
| 断线 | Mutagen 自动重连；远端镜像仍可用（离线）；UI 提示同步状态 | 现有断线提示 |
| 断开/退出 | `mutagen sync flush` → `mutagen sync terminate cb-<id>` | `closeRemotes` 清理纪律 |
| 冲突（two-way-safe） | 冲突文件落盘 + app UI 提示解决 | `remotecache` sqlite 状态存储 |

### 3.7 与现有代码的集成点

| 现有资产 | 位置 | 复用方式 |
| --- | --- | --- |
| SSH ControlMaster | internal/app/remote.go:866-919（ensureSSHMaster，/tmp/cb-ssh-<host>，ControlPersist=600） | Mutagen SSH 传输 honor ssh config，可指向同一 master 免二次认证 |
| 远端组件自动安装 | internal/app/remote.go:639（installRemoteDaemon，scp+xz+mv 换 inode） | Mutagen 远端 agent 自动安装照搬此模式（Mutagen 本身也会自动装 ~/.mutagen） |
| 项目模型 | internal/projects/store.go（Project.Remote/Path） | 增加 `LocalMirror string`（Mac 权威目录）+ `SyncSession string`；远端 Path 指向镜像 |
| 文件服务缝 | internal/app/remote.go:1042-1068（fileService/filesForProject） | 远端项目文件树可继续走 RPC（快），也可走镜像本地 FS；两者等价 |
| 远端执行 | internal/app/remote_launch.go、lsp_remote.go | 命令前插 flush 钩子 |
| 本地缓存/状态 | internal/remotecache/store.go（sqlite kv） | 同步状态、冲突记录、session 元数据 |
| 设置 | internal/settings/schema.go:81-89（remoteFields） | 新增共享目录开关、sync mode、ignore 规则、权威端 |

## 4. 决策（已锁定，m00150）

| # | 决策点 | 选定 | 含义 |
| --- | --- | --- | --- |
| 1 | 冲突模式 | **two-way-resolved，Mac alpha 权威** | 无冲突 UI；Mac 改动覆盖远端，远端改动在 Mac 未分叉时回传 |
| 2 | .git 同步 | **双向同步**（不 ignore-vcs） | 远端 git 状态 == Mac git 状态，透明度最高；并发提交角落见 §4.1 |
| 3 | 大目录 ignore | **接受**：node_modules/.venv/.cache/dist/build 不同步 | 远端自装依赖，初始扫描负担小 |
| 4 | Mutagen 分发 | **brew install 引导** | 官方二进制（含 SSPL 组件，core MIT）；许可口径写进文档 |
| 5 | 实时性 | 持续 portable watch + launch/命令前 flush | 近实时；连接/launch 时 flush 压窗口 |
| 6 | 路径映射 | 远端镜像 ~/.codebay/mirrors/<id> | PATH_IDENTITY 留作可选，MVP 不做 |

### 4.1 决策1+2 的已知角落（必须工程化兜底）

two-way-resolved（Mac 权威）+ .git 双向 = **两端同时 git commit 时，Mac 覆盖远端，远端那次 commit 丢失**。这是选定组合的固有天花板，不是 bug。兜底：

- ignore 掉 `.git/**/*.lock` / `.git/index.lock`，防瞬时锁跨端传播造成「another git process running」。
- 远端 agent 启动 / git 重操作前后 flush，把分叉窗口压到最小。
- 同步状态 UI 暴露「两端 .git 均变更」的分叉警告，提示 git 操作尽量集中在一端。
- 若实测频繁丢远端 commit → 升级 two-way-safe + 冲突 UI（Phase 2 备选，不在 MVP）。

> ponytail: two-way-resolved + 双向 .git 的并发提交丢失是已知天花板，升级路径 = two-way-safe + 冲突 UI。

## 5. 本场景特有的风险与坑

1. **Mutagen 硬编码 `ServerAliveCountMax=1`**（PostHog devbox PR #61680 实证：`pkg/agent/transport/ssh/transport.go` 里 `serverAliveCountMax = 1` 常量，无 flag/config/env 可改，且命令行 `-o` 覆盖 `~/.ssh/config`）。一次 keepalive 丢失即断连。网络抖动路径（如 Tailscale DERP 中继 ~26s 重置）会频繁掉线。**缓解**：走稳定直连 SSH 路径；依赖 Mutagen 自动重连；必要时 fork 改常量。CodeBay 现有 SSH master 是直连，风险较低，但要监控同步状态。
2. **`.git` 并发提交丢失**（决策1+2 固有角落，见 §4.1）：two-way-resolved 下两端同时 commit，Mac 覆盖远端。兜底：ignore git 锁文件 + git 操作前后 flush + 分叉警告 UI；频繁丢失则升 two-way-safe。
3. **大仓初始扫描**：node_modules 十万文件会撑爆首次同步。必须 ignore（§3.5）；`--max-staging-file-size` / 最大条目数兜底。
4. **macOS FSEvents 递归 watch 边界**：Mutagen 文档指出 macOS/Windows 原生递归 watch 在「被监听目录本身被删/改」时行为不一致。Mac 侧整个项目目录被移动/删除时需重建 session。
5. **Linux inotify 上限**：远端大仓需调 `fs.inotify.max_user_watches`（默认 8192 可能不够），否则 watch 退化为 poll、实时性下降。
6. **权限/属主映射**：Mac uid 501 vs 远端 uid 不同；Mutagen permissions 模式按 defaultFileMode/DirectoryMode 统一，属主按远端会话用户。NFS 那套 uid 映射问题在同步路线不存在（远端就是本地文件）。
7. **符号链接跨平台**：node_modules/.bin 等符号链接，symlink portable 模式在 Mac/Linux 间转换；Windows 远端需单独验证（本场景远端是 Linux，风险低）。
8. **冲突文件污染 git status**：two-way-safe 的冲突文件（`.mutagen-conflict-*`）要 ignore 或 UI 清理，否则进 git。
9. **断线分叉**：离线期间双端各自改 → 重连后冲突。two-way-resolved 按权威端覆盖（可能丢远端改动），two-way-safe 标冲突。UI 要提示「离线期间有分叉」。
10. **AppleDouble / .DS_Store**：Mac 元数据文件必须 ignore（§3.5），否则污染远端。
11. **Mutagen 许可**：core MIT，官方二进制含 SSPL 组件（§2）。分发口径写清。

## 6. 路线图

| 阶段 | 内容 | 验收 |
| --- | --- | --- |
| Phase 0（已完成） | 通用调查 + 本机 NFS 机制验证（附录 B）；场景确认（远端 agent + Mac 目录 + 双向实时） | 本文档 |
| Phase 1 MVP | brew 引导 + `sync create`（two-way-resolved，Mac alpha，.git 双向 + 锁 ignore + 大目录 ignore）+ Project.LocalMirror/SyncSession 字段 + 远端 Path 指向镜像 + 生命周期（create/flush/terminate）+ launch flush 钩子 + 状态 UI | Mac 改文件远端 < 2s 可见；远端 Claude 改/删 Mac 可见；远端 git init/commit/status 全通过；断线不挂死；退出清理干净 |
| Phase 2 实时/一致性 | 远端 $SHELL wrapper 每命令前 flush（零窗口）；inotify 上限调优；two-way-safe + 冲突 UI（若并发提交丢失频发） | 命令级零窗口；大仓（ignore node_modules）初始同步 < 30s；冲突可解 |
| Phase 3 可选 | 源码构建纯 MIT Mutagen 内置（去外部 brew 依赖）；或评估嵌入 Mutagen core Go 库 | 单二进制分发，无外部安装 |

## 7. 一句话总结

**远端跑 Claude + Mac 共享目录 + 双向实时 = Mutagen two-way-resolved 同步（Mac alpha 权威，远端镜像 beta），.git 双向同步、ignore 掉 node_modules 等大目录与 git 瞬时锁，持续 watch 近实时 + launch/命令前 flush，brew 引导安装，复用 CodeBay 现有 SSH master 与远端组件自动安装。** 反向挂载因远端 Linux 权限 + 每操作 RTT + 断线挂死被否。决策已锁定（§4），实现设计见 §8。

## 8. 实现设计（决策已锁定）

> 用 writing-plans 纪律组织：文件职责清晰、任务可独立测试、TDD、频繁 commit。下面是设计；展开成逐任务可执行 TDD 计划 + 开始写代码需你点头（§8.6 末）。

### 8.1 锁定的 Mutagen 命令

```bash
mutagen sync create --name=cb-<projectID> \
  --sync-mode=two-way-resolved \
  --ignore-vcs=false \
  --ignore=node_modules/ --ignore=.venv/ --ignore=.cache/ \
  --ignore=dist/ --ignore=build/ --ignore=.DS_Store --ignore='._*' \
  --ignore='.git/**/*.lock' --ignore='.git/index.lock' \
  --symlink-mode=portable \
  --default-file-mode=0644 --default-directory-mode=0755 \
  --watch-mode=portable \
  /Users/wu/proj \
  ssh://user@host/~/.codebay/mirrors/<projectID>
```

alpha=Mac 目录，beta=远端镜像。远端 agent 由 Mutagen 自动装到 ~/.mutagen（非 root），传输走系统 OpenSSH（honor ~/.ssh/config ControlMaster，可复用 CodeBay 的 /tmp/cb-ssh-<host> master）。

### 8.2 文件级改动

| 文件 | 改动 | 职责 |
| --- | --- | --- |
| internal/projects/store.go:20-31 | Project 加 LocalMirror、SyncSession 两字段 + SetSync 方法 | 记录 Mac 权威目录与 session 名 |
| internal/settings/schema.go:81-89 | remoteFields 加 sharedDirEnabled、syncIgnore | 开关 + ignore 覆盖；模式固定不做设置（YAGNI） |
| internal/app/mutagen.go（新建） | buildSyncArgs / mirrorPath / ensureMutagen / createProjectSync / flushProjectSync / terminateProjectSync / syncStatus | Mutagen 生命周期，全 exec.Command，复用 a.post / a.remoteProgress 报状态 |
| internal/app/remote_launch.go:13 | resolveRemoteLaunch 返回 Spec 前 flush 该项目 session | launch 前零窗口 |
| internal/app/remote.go:248 | bootstrapRemote / 项目打开后 createProjectSync | 建会话 |
| internal/app/remote.go:447 | closeRemotes 关 backend 后 terminateProjectSync（先 flush 再 terminate） | 退出清理 |

新增签名（精确）：

```go
// internal/projects/store.go — Project 追加两字段：
//   LocalMirror string `json:"localMirror,omitempty"`  // Mac 权威目录
//   SyncSession string `json:"syncSession,omitempty"`  // cb-<id>
func (s *Store) SetSync(id, localMirror, session string) error // 走 s.update

// internal/settings/schema.go — remoteFields 追加：
//   "sharedDirEnabled": {kind: kindBool, def: false}
//   "syncIgnore": stringList("node_modules",".venv",".cache","dist","build",".DS_Store","._*")

// internal/app/mutagen.go（新建）
func buildSyncArgs(p projects.Project, mirror string) []string // 纯函数，可单测
func mirrorPath(id string) string                              // ~/.codebay/mirrors/<id>
func ensureMutagen(ctx context.Context) (string, error)        // PATH 探测，缺则返回 brew 引导错误
func (a *App) createProjectSync(p projects.Project) error
func flushProjectSync(ctx context.Context, session string) error
func terminateProjectSync(ctx context.Context, session string) error
func syncStatus(session string) (string, error)                // 解析 mutagen sync list
```

### 8.3 .git 双向安全（决策2 兜底）

- ignore `.git/**/*.lock` + `.git/index.lock`（§8.1），防瞬时锁跨端。
- createProjectSync 后、resolveRemoteLaunch 前 flush；git 重操作（commit/merge/rebase）前后 flush。
- syncStatus 检测两端 .git 均变更 → 分叉警告（a.post 状态 / UI）。
- 并发提交丢失天花板见 §4.1，代码处留 ponytail 注释 naming 升级路径。

### 8.4 实时性

- 持续 portable watch（Mac FSEvents / 远端 inotify）→ 近实时双向，满足「mac 改远端即时见」。
- Phase 1：连接 / launch 时 flush。Phase 2（可选）：远端 $SHELL wrapper 每命令前 flush（claude-remote 模式）压到零窗口；MVP 不做。
- 远端大仓需调 fs.inotify.max_user_watches（默认 8192 可能不够），否则 watch 退化 poll。
- **带宽口径（真机 2026-12-08）**：抢带宽只发生在**首传**——bulk staging 占满上行引起 bufferbloat，所有 ssh 交互饿死（实测 staging 期间裸 `ssh host echo ok` 12s、独立 TCP 握手 31s；首传完成后 0.216s）。两个叠加因素：上行饱和 + mutagen ssh 复用 ssh config ControlMaster（与 app ssh 命令同 TCP，队头阻塞；密码认证主机必需复用）。已落地缓解：默认 ignore `.build-helpers`（mygo 工具链缓存 3.0GB）+ `--compression=deflate`，本仓首传 3.2GB/13835 文件 → 84MB/2420 文件（commit 736991c）。首传期间需要 ssh 时：`MUTAGEN_DATA_DIRECTORY=~/.codebay/mutagen mutagen sync pause cb-<projectID>`，事后 `resume`。增量同步字节极小，稳态无争抢。

### 8.5 测试计划（Go 标准 testing，TDD）

| 测试文件 | 断言 |
| --- | --- |
| internal/projects/store_test.go | TestSetSync：SetSync 后 Load 回读 LocalMirror/SyncSession 一致 |
| internal/settings/store_test.go | TestRemoteSharedDirDefaults：缺省填 sharedDirEnabled=false、syncIgnore 默认列表 |
| internal/app/mutagen_test.go | TestBuildSyncArgs：argv 含 --sync-mode=two-way-resolved、--ignore-vcs=false、.git/**/*.lock，且 node_modules 在 ignore；TestMirrorPath；TestEnsureMutagenMissing：PATH 无 mutagen 返回 brew 引导错误 |

exec 包装（create/flush/terminate）靠真机手动验收；纯函数 buildSyncArgs/mirrorPath 单测覆盖 argv 正确性——最懒的可测缝。

### 8.6 任务分解（Phase 1 MVP，TDD + 频繁 commit）

1. Project 字段 + SetSync + 测试 → commit。
2. settings remoteFields 开关/ignore + 测试 → commit。
3. mutagen.go 纯函数 buildSyncArgs/mirrorPath/ensureMutagen + 测试 → commit。
4. create/flush/terminate exec 包装 + 连接/退出生命周期接线 → 手动验收（Mac 改远端 <2s 可见、远端改 Mac 可见、git init/commit/status 通过、断线不挂死、退出清理）→ commit。
5. resolveRemoteLaunch flush 钩子 + .git 锁 ignore + 分叉警告 → commit。
6. 同步状态 UI（复用 remoteProgress/status）+ 离线提示 → commit。

每步先写失败测试再实现。Phase 2/3（命令级 wrapper、two-way-safe 冲突 UI、源码构建内置 Mutagen）不在 MVP。

### 8.7 实现状态（Phase 1 MVP 已落地，2026-12-08）

逐任务 TDD 计划见 `docs/superpowers/plans/2026-12-08-shared-directory.md`。任务 1-6 已实现并 commit，`make test` 全绿、`make build` exit 0：

| commit | 内容 | 关键文件 |
| --- | --- | --- |
| c2a10f5 | Project 模型 + SetSync + 测试 | internal/projects/store.go（LocalMirror/SyncSession 字段、saveLocked 手动写出、SetSync 走 s.update） |
| e02830e | 远程设置字段 + 测试 | internal/settings/schema.go remoteFields：sharedDirEnabled(bool,false)/mirrorRoot(string,"")/syncIgnore(string,"") |
| 7c52998 | Mutagen 纯函数 + 测试 | internal/app/mutagen.go：buildSyncArgs/defaultLocalMirror/ensureMutagen/syncSessionName/defaultSyncIgnore |
| e2c9526 | 生命周期 + 钩子 | internal/app/mutagen.go：mirrorRoot/syncIgnoreList/syncStatus/flushProjectSync/terminateProjectSync/createProjectSync；workspace.go switchProject 建会话、remote_launch.go resolveRemoteLaunch 启动前 flush、remote.go closeRemotes 退出 flush、projects_ui.go removeProject terminate |
| a75ec8f | 设置页 UI | internal/app/settings_pages.go settingsProjectsPage 远程组：共享目录开关 / Mac 镜像根目录 / 同步忽略 |
| dbc14a9 | 每项目对话框 + 菜单 | internal/app/projects_ui.go beginSharedDir/commitSharedDir + Modal；rail.go 远程项目右键「共享目录…」；palette.go uiState 三字段 |

**模型确认**：远程项目 `Path`=服务器绝对路径（beta 镜像）、`Remote`=host；新增 `LocalMirror`=Mac 本地共享目录（alpha 权威）、`SyncSession`=Mutagen 会话名（cb-<projectID>）。`buildSyncArgs` 生成 `sync create … <LocalMirror> ssh://<Remote><Path>`，two-way-resolved、--ignore-vcs=false（.git 双向）、ignore 内置默认 + 用户 syncIgnore 叠加。

**app 内用法**：设置 → 项目 → 远程，开「共享目录（双向同步）」、设 Mac 镜像根目录（留空 ~/CodeBayMirrors）；远程项目右键「共享目录…」设 Mac 本地目录位置与服务器路径（远程叫什么），保存即建会话。打开远程项目自动建会话，启动 agent 前 flush，移除项目 terminate，退出 flush（会话保留，后台 Mutagen daemon 继续同步）。缺 mutagen 时报 `brew install mutagen-io/mutagen/mutagen` 引导。

**未做（Phase 2/3，YAGNI）**：命令级 $SHELL wrapper 零窗口 flush、two-way-safe 冲突 UI、同步状态进度条 UI（当前仅 a.err 报错 + reload）。

**后续真机修复（2026-12-08 下午）**：

- 0675967 路线B：源码构建纯 MIT CLI + linux agent bundle 内置（Makefile `resources/mutagen`），daemon 隔离到 `~/.codebay/mutagen`，去 brew 依赖。
- 42f79e6 / 444bf11：ssh master 对齐 ssh config 的 ControlPath（密码认证主机可复用 app 已建连接）；beta 端点用 scp 语法 `host:/path`（`ssh://` 被 Mutagen transport 误解析成字面主机 ssh）。
- cabb2b4：默认 ignore 加 `pkg/mod`（真机 22GB / ~69 万文件，首扫数十分钟陷阱）；sync create 前 `ssh mkdir -p` 预建远端根目录。
- 4c51531：共享目录对话框对「Mac 目录不存在或为空」加琥珀提示（空镜像→远端空是正确结果，不是故障）。
- 延迟修复：Makefile darwin CLI 改 `CGO_ENABLED=1`。CGO0 时 `portable` 在 macOS 无 FSEvents 退化为轮询（秒级）；cgo 构建后 FSEvents 递归 watch 生效（10ms coalescing）。真机实测 Mac→远端 建文件 560ms、删除 644ms（含 ssh 探测往返）。`--watch-mode=portable` 不变，语义随构建能力升级。

### 8.8 挂载模式落地（2026-12-08 晚，取代 8.7 的 Mutagen 路线）

真机暴露同步路线的硬伤后（22GB module cache 首扫数十分钟、首传打满上行 bufferbloat、双副本冲突面），用户拍板改**挂载式**：远端按需读写 Mac 真实文件，零拷贝零首传。设计见 `docs/superpowers/specs/2026-12-08-cbvfs-mount-design.md`，计划见 `docs/superpowers/plans/2026-12-08-cbvfs-mount.md`。**Mutagen 已全删**（代码、资源、配置字段）。

架构（方向反转：Mac 是服务端，服务器是客户端）：

- Mac：`internal/cbvfsserver`（pkg/sftp Handlers 包一层 jail：Clean+EvalSymlinks+Rel 越界拒绝）监听 127.0.0.1 随机端口。
- 隧道：`ssh -N -R <远端unix sock>:127.0.0.1:<port>`（复用 app 的 ssh master/askpass，服务器无需 sshd 反向可达 Mac）。
- 远端：`cmd/cbvfsagent`（hanwen/go-fuse v2.7.2，CGO0 静态 linux amd64/arm64，Makefile 交叉编译入 resources/，sha256 校验部署到 `~/.codebay/cbvfsagent`，套路同 remote daemon）把 unix sock 上的 sftp 挂成 FUSE；Entry/Attr 超时置 0 = 不缓存，改完即见。
- 生命周期 `internal/app/vfs.go`：mountProjectVFS / unmountProjectVFS / installVFSAgent / waitRemoteMarker；钩子=远程连接建立即挂载、退出/移除项目/改共享目录即卸载；无 flush 概念（常活）。
- 配置收敛：settings 只留 `sharedDirEnabled`；projects 只留 `LocalMirror`（SyncSession/mirrorRoot/syncIgnore 删除）。

真机 e2e（vm121，非 root uid1016）：读/写/改/删四向秒级可见，fusermount3 -u 后 agent 自退；可复跑命令在计划任务 5（TestManualE2E，CBVFS_E2E=1）。commit：68f9af3 / 15b9a53 / f36231d。包体 51→40.6MB（dmg 16MB）。

**已知天花板（ponytail）**：每文件操作一个 RTT，远端 rg/git 全仓遍历慢——零拷贝的代价；升级路径=遍历型命令放远端真目录跑，或 agent 加 readdirplus/attr 缓存。断线=挂载点 IO 错误（不静默给旧数据）。

---

## 附录 A：Mutagen 命令速查（历史路线，已删除，仅存档）

```bash
# 安装（Mac 本地）
brew install mutagen-io/mutagen/mutagen

# 创建同步会话（Mac alpha → 远端 beta，two-way-resolved，ignore 模板）
mutagen sync create --name=cb-<projectID> \
  --sync-mode=two-way-resolved \
  --ignore-vcs=false \
  --ignore=node_modules/ --ignore=.venv/ --ignore=.DS_Store --ignore='._*' \
  --ignore='.git/**/*.lock' --ignore='.git/index.lock' \
  /Users/wu/proj \
  ssh://user@host/~/.codebay/mirrors/<projectID>

# 查看状态
mutagen sync list

# 命令前 flush（阻塞到传播完成，零窗口）
mutagen sync flush cb-<projectID>

# 退出：先 flush 再终止
mutagen sync flush cb-<projectID>
mutagen sync terminate cb-<projectID>
```

远端 agent 由 Mutagen 自动安装到 `~/.mutagen`（非 root），传输走系统 OpenSSH（honor `~/.ssh/config` 的 ControlMaster）。

## 附录 B：背景调查（通用路线对比）

> 本版场景已确认，以下通用调查保留作证据与备选参考。

### B.1 为什么 app 内 RPC 缝不够

现有远程模式是 VS Code Remote 式：`filesForProject(p)`（internal/app/remote.go:1042-1068）按 `p.Remote` 分流，远端走 `remoteFiles`（RPC List/Read/Write/Search）。这条缝只服务 app 自己的 UI；Claude 派生的 rg/git/node 子进程直接走内核 VFS，**绕过 app**。要让任意进程透明访问，只有「内核可见挂载」或「本地真文件 + 同步」两条路。本场景 agent 在远端跑，远端真文件由同步提供，天然满足。

### B.2 路线 A 挂载 vs 路线 B 同步（本质权衡）

- 挂载：单一事实源、无冲突、断线即不可用；每操作付 RTT；FS 语义取决于实现完整度。
- 同步：本地操作全速、离线可用、git/构建原生语义；代价双份磁盘、同步延迟、冲突处理、flush 纪律。
- 本场景 agent 在远端跑遍历型重活 → 同步胜。

### B.3 性能基准（RockDesk，2026-11-21，Linux，60ms RTT，200×4KiB 小文件）

| 操作 | SSHFS | 本地真文件（RockDesk） | 差距 |
| --- | --- | --- | --- |
| 写 200 小文件 | 70.5s | 14.8s | 4.8× |
| 读 200 小文件 | 30.6s | 10.7s | 2.9× |
| stat() 刷新 | 7.0s | 0.20s | 35× |
| 暖目录列表 1001 项 | 网络往返 | 10ms（本地 RAM） | — |

机制：SFTP/SSHFS 读小文件 2-3 RTT，创建+写+setattr+close 5-6 RTT；盲超时缓存（~20s）在 stale 与慢之间二选一。官方建议：rg 全仓 / git status 放远端跑永远快于本地遍历网络挂载——CodeBay 现状已是远端执行，配同步后远端是真文件，更快。

### B.4 本机 NFS 机制验证（go-nfs 探针，2026-12-07，已清理）

证明「用户态 NFS 服务器 + macOS 原生客户端 + 非 root 挂载」机制可行，但 go-nfs v0.1.0 实现达不到开发负载：

| 测试 | 结果 |
| --- | --- |
| 非 root 挂载（uid 501） | ✅ mounted by wu |
| 读/写/mkdir/嵌套写/双向可见/rm/umount | ✅ 落盘到真实目录 |
| stat 延迟（loopback noac） | ✅ 0.12ms/stat |
| **git init** | ❌ O_EXCL 不支持（nfs_oncreate.go:43-45 `// TODO: support 'exclusive' mode.`） |
| NFSv4 挂载 | ❌ Invalid argument（v0.1.0 nfs4 实验性未完成） |
| memfs SETATTR | ❌ 未实现 billy.Change |

铁证：OrbStack 本机日常以普通用户 wu 挂载 NFSv4 loopback（`OrbStack:/OrbStack on /Users/wu/OrbStack (nfs, …, mounted by wu)`，127.0.0.1:49453，vers=4.0,soft,intr,nocallback,noresvport,negnamecache,nonamedattr,noacl,timeo=10,retrans=10,acregmin=5/acregmax=60,sec=sys）。

踩坑：`NewNullAuthHandler` 必须包 `NewCachingHandler(handler,1024)`（否则 FromHandle 返回 nil → nfs_ongetattr.go:22 panic）；hard mount 服务器死后 mount_nfs 卡 U 状态，探针必须 `soft,timeo=10,retrans=2`；macOS 客户端写 AppleDouble `._*`（xattr 不支持时）。

**结论**：纯 Go NFS 是「未来可走、今天不通」的远期可选路线（需补 exclusive create + 完整 NFSv4），本场景不选。

### B.5 平台 FUSE 矩阵（挂载路线备选参考）

| 平台 | 后端 | 内核扩展 |
| --- | --- | --- |
| macOS ≤15 | macFUSE（kext）或 FUSE-T（NFSv4 loopback） | macFUSE 需系统扩展批准；FUSE-T 无 kext |
| macOS ≥26 | FSKit（macOS 15.4 引入的用户态 FS 框架） | 无 kext；自研需受限 entitlement com.apple.developer.fskit.fsmodule + Apple profile（门槛高，依赖现成签名包） |
| Linux | fuse3 + sshfs | 非 root 可挂（fusermount3，内核 FUSE 文档确认 non-privileged mount） |
| Windows | WinFsp + SSHFS-Win | 一次驱动安装；UNC `\\sshfs\user@host` |

### B.6 混合参考实现 claude-remote

`github.com/langwatch/claude-remote` = Mutagen 同步 + `$SHELL` wrapper 命令转发：本地真文件（Read/Write/Edit/Glob/Grep 即时）、每条远端命令前 flush、SSH ControlMaster 转发、PATH_IDENTITY 同路径、离线回退本地执行 + 通知、智能 ignore。本场景 agent 已在远端，只需其同步 + flush 半边，更简单。

### B.7 参考资料

- Mutagen 同步模式/flush：https://mutagen.io/documentation/synchronization/ · https://mutagen.io/documentation/introduction/getting-started/
- Mutagen watch：https://mutagen.io/documentation/synchronization/watching/
- Mutagen ignore：https://mutagen.io/documentation/synchronization/ignores/
- Mutagen SSH 传输：https://mutagen.io/documentation/transports/ssh/
- Mutagen 大小限制：https://mutagen.io/documentation/synchronization/size-limits/
- Mutagen ServerAliveCountMax=1 硬编码（PostHog PR）：https://www.cubic.dev/pr/PostHog/posthog/pull/61680
- Mutagen 许可/收购：https://mutagen.io/blog/building-a-robust-future-for-mutagen · https://www.docker.com/blog/mutagen-acquisition/
- DDEV Mutagen 架构（2026-02-16）：https://ddev.com/blog/mutagen-functionality-issues-debugging/
- vagrant-mutagen 配置模板：https://preview.rubydoc.info/gems/vagrant-mutagen/0.1.2
- mrun（flush + 远端镜像执行）：https://pkg.go.dev/github.com/renyuan-fei/mrun/cmd/mrun
- claude-remote：https://github.com/langwatch/claude-remote
- RockDesk vs SSHFS 基准：https://rockdesk.io/vs-sshfs.html
- Linux FUSE non-privileged mount：https://docs.kernel.org/filesystems/fuse/fuse.html
- go-nfs：https://github.com/willscott/go-nfs · https://pkg.go.dev/github.com/willscott/go-nfs
- FUSE-T：https://github.com/macos-fuse-t/fuse-t · macOS 版本分界 https://raw.githubusercontent.com/Rudie-Verweij/reck-connect/refs/heads/main/docs/concepts/mount.md
- FSKit entitlement：https://developer.apple.com/forums/thread/817501
- loopback NFS 安全（LUKSbox）：https://github.com/PentHertz/LUKSbox（docs/MACOS_FUSE_T.md）
- NFS over SSH 隧道：https://help.ncmir.ucsd.edu（exportword pageId=58425527）
- SSHFS-Win/WinFsp：https://github.com/winfsp/sshfs-win · https://winfsp.dev
