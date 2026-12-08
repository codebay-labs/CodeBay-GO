# cbvfs：挂载式按需共享目录设计（取代 mutagen 同步）

日期：2026-12-08 ・ 状态：设计已获用户批准（m00837「1、设计ok，mutagen直接删」）・ 下一步：writing-plans 出实现计划

## 1. 背景与决策

- 用户诉求演进：mutagen 双向同步「太吓人」（自主全量首传占满上行，ssh 饿死，见研究文档 §8.4）→ 要「按需同步」→ 选定**挂载式**（读哪传哪、零副本）→ 但嫌 FUSE-T/sshfs 安装麻烦 → 要求**参照 mutagen 的零安装部署模型**自研挂载模块。
- 批准决策：① 采用下述设计；② **mutagen 整套直接删除**（代码+Makefile 目标+ bundled 资源），不留 fallback——挂载式没有首传，就没有回退全量同步的必要；两套策略并存是维护噩梦。
- 场景不变（m00122）：Claude 在远端跑，看到并可直接改 Mac 共享目录；Mac 是唯一真相源，**无副本→无冲突→无同步引擎**。

## 2. 真机可行性证据（vm121，Ubuntu 22.04，普通用户 wujianhua，无 sudo）

- `/dev/fuse` = `crw-rw-rw-`（0666）；`/usr/bin/fusermount3` = setuid root（系统自带）→ **非特权 FUSE 挂载可行，零安装**。
- PoC（hanwen/go-fuse v2.7.2，CGO_ENABLED=0 GOOS=linux 静态二进制 **3.6MB**，scp 部署）实测：
  `cbprobe on /home/wujianhua/cbprobe-mnt type fuse.rawBridge (rw,nosuid,nodev,relatime,user_id=1016,group_id=1017,max_read=131072)`；挂载点读文件成功；`fusermount3 -u` 卸载成功。
- 反向通道实测：`ssh -R /tmp/cbprobe.sock:127.0.0.1:8765 vm121` 后服务器 `curl --unix-socket` 拿到 Mac 文件内容 → **服务器够到 Mac 文件不需要 Mac 开 sshd、不需要穿 NAT**。
- Mac 侧零安装：Mac 只当文件服务端（app 进程内），**不需要 FUSE-T/macFUSE**（那是 Mac 当 FUSE 客户端才需要）。
- 反证已排除：服务器 NFS 挂载需 root（`sudo -n` 要密码）→ NFS 路线不可行；sshfs 未安装且静态交叉编译 libfuse 痛苦 → 不选。

## 3. 架构与数据流

```
Mac app 进程                          服务器（ssh 可达）
┌────────────────────────┐           ┌──────────────────────────┐
│ vfs.MacServer          │  ssh -R   │ cbvfs-agent（自动部署）    │
│  pkg/sftp server       │◄──────────│  go-fuse FUSE server      │
│  root jail = Mac 目录   │ unix sock │  FUSE op → sftp client    │
│  listen 127.0.0.1:0    │           │  mountpoint = 项目服务器路径│
└────────────────────────┘           └──────────────────────────┘
        ▲ os FS（唯一真相）                    ▲ kernel VFS
   Mac 编辑器/Claude本地                  远端 Claude / rg / git / shell
```

- 每个 FUSE op（lookup/getattr/readdir/open/read/write/setattr/unlink/rename/mkdir/rmdir/symlink/readlink/statfs）→ 一次 SFTP 请求 → unix socket → ssh 反向通道 → Mac server → os FS。**零首传、零副本、写穿立即落 Mac**。
- 带宽口径：只有被读/写的字节过网；没有扫描、没有 staging、没有后台 bulk → 「抢带宽」恐惧源从机制上消失。
- 部署模型照抄 mutagen agent：版本戳 + scp 一次 + 隔离目录（`~/.codebay/vfs/`），app 升级换版本戳自动重部署。

## 4. 组件与接口

### 4.1 新模块 `internal/vfs`（Mac 端，app 内）

- `func Serve(ctx context.Context, root string) (addr string, stop func(), err error)`：listen 127.0.0.1:0，每连接起 `sftp.NewRequestServer`；**root jail 必做**（信任边界）：四个 handler（FileGet/FilePut/FileCmd/FileList）包装 `filepath.Join(root, filepath.Clean("/"+p))`，拒绝逃逸 root 的路径；socket/端口只绑 loopback。
- 依赖：`github.com/pkg/sftp`（MIT，client+server 现成，比自己写文件协议少几百行）。

### 4.2 新二进制 `cmd/cbvfs-agent`（linux，CGO0 静态）

- `main(sockPath, mountPoint string)`：dial unix socket → `sftp.NewClient(conn)` → go-fuse `fuse.NewServer(nodeFS, mountPoint, &fuse.MountOptions{Options: []string{"fsname=cbvfs", "default_permissions"}})` → `server.Wait()` 阻塞（PoC 教训：`select{}` 空转会在卸载后 deadlock fatal）。
- node 实现 `fs.InodeEmbedder` + LookUp/Getattr/Readdir/Open/Read/Write/Setattr/Unlink/Rmdir/Mkdir/Rename/Symlink/Readlink/Statfs，全部转发 sftp；错误映射 ENOENT/EACCES/EIO。
- **uid/gid 映射**：sftp 返回 Mac 的 uid/gid，agent 一律改写为服务器运行用户的 uid/gid（否则远端文件属主错、权限检查怪）；mode 位保留。
- 依赖：`github.com/hanwen/go-fuse/v2 v2.7.2`（BSD，PoC 已验证）。
- 断链语义：socket 断 → 所有 op 返回 EIO；进程不退出（等 app 重连重挂或 app kill）。

### 4.3 app 侧生命周期（`internal/app/vfs.go`，取代 mutagen.go）

- `func (a *App) mountProject(p projects.Project)`（off-main，UI 走 a.post）：
  1. guard：`p.Remote != ""` 且 `remote.sharedDirEnabled`；mirror 目录存在（**不再 MkdirAll 造空目录**，空目录提示保留）。
  2. `ensureSSHMaster`（remote.go:916，密码主机 askpass 一次）。
  3. 预检远端：`test -w /dev/fuse && command -v fusermount3` → 不满足报明确错误（不静默回退）。
  4. 部署 agent：复用 `installRemoteDaemon`（remote.go:655）/ `remoteDaemonXZ`（remote.go:636）的架构探测+scp+版本戳套路；目标 `~/.codebay/vfs/agent-<version>-<arch>`。
  5. 挂载点：`mkdir -p`；**非空拒挂**（防遮盖服务器现有文件）；已挂载（`mount | grep` + agent 存活）则幂等跳过。
  6. Mac `vfs.Serve` → 起 `ssh -R <sock>:127.0.0.1:<port>` forward（复用 remote_forward.go:75 `startRemoteForward` 的管理套路，方向改 -R；sock 路径 `~/.codebay/vfs/<projectID>.sock`，远端 0600）。
  7. 远端起 agent（nohup + pidfile）→ `stat mountPoint` 健康检查 → `projectsStore.SetSync(p.ID, mirror, "cb-"+p.ID)`（**字段名保留**，语义改共享会话标识）。
- `func (a *App) unmountProject(ctx, p)`：`fusermount3 -u` + kill agent + 停 -R forward + 停 Mac server；幂等。
- `func (a *App) remountProject(p)`：unmount + mount，供 UI「重挂」与断连恢复。
- 健康检查：app 定时（如 30s）`stat` 挂载点；EIO/消失 → 状态行「断开」+ 自动 remount 一次。

### 4.4 集成点替换（旧→新）

| 旧调用 | 位置 | 新调用 |
|---|---|---|
| `go a.createProjectSync(p)` | internal/app/remote.go:238、internal/app/workspace.go:118 | `go a.mountProject(p)` |
| `flushProjectSync(ctx, p.SyncSession)`（启动前） | internal/app/remote_launch.go:21 | 删除（挂载是活的，无需 flush）；改为 ensure mounted |
| `flushProjectSync(fctx, p.SyncSession)`（退出 flush） | internal/app/remote.go:462（closeRemotes） | `unmountProject`：挂载离 app 不存活，退出必须卸载+停 forward |
| `terminateProjectSync` | internal/app/projects_ui.go:76、:275 | `unmountProject`（:76 mirror 变更先 unmount 再 mount；:275 删项目） |
| `go a.createProjectSync(np)` | internal/app/projects_ui.go:91 | `go a.mountProject(np)` |
| app 退出 flush | closeRemotes | `unmountProject`（挂载不像 mutagen daemon 能离 app 存活） |

## 5. 删除清单（mutagen 整套）

- `internal/app/mutagen.go`、`internal/app/mutagen_test.go` 整文件。
- Makefile:27 的 `resources/mutagen` 依赖、:48-60 目标、`MUTAGEN_VERSION` 变量；删除 `resources/mutagen`、`resources/mutagen-agents.tar.gz`、`resources/mutagen.version` 产物。
- settings：`syncIgnore` 键（internal/settings/schema.go:95-97）、设置页输入（internal/app/settings_pages.go:520）、store_test.go:442-443 断言调整。**保留** `sharedDirEnabled`、`mirrorRoot`（语义不变：总开关、Mac 目录根）。
- `defaultSyncIgnore`/`buildSyncArgs`/`syncSessionName`/`bundledMutagen`/`mutagenCommand`/`mutagenDataDir`/`syncIgnoreList`/`syncStatus` 随文件删；`mirrorRoot()`、`defaultLocalMirror()` 移入 vfs.go 保留。
- 研究文档 docs/research/2026-12-07-shared-virtual-directory.md §8 标注「已被 cbvfs 挂载式取代（2026-12-08）」；docs/research/2026-12-08-mutagen-embedding.md 保留作历史调查。
- 新增依赖仅两个：go-fuse/v2、pkg/sftp；go.mod 移除 mutagen 相关（原本未入 go.mod，Makefile mod download 方式，随之消失）。

## 6. 错误处理与边界

- socket 断/Mac 睡眠 → FUSE EIO + 状态行「断开」+「重挂」按钮；自动 remount 一次失败则停手提示（不无限重试）。
- `/dev/fuse` 不可写或无 fusermount3 → 明确报错文案（含「该服务器不支持非特权 FUSE」），**不静默回退任何同步**。
- 挂载点非空 → 拒挂并提示换路径。
- 残留挂载（app 崩溃后）：mount 存在但 agent 死 → 先 `fusermount3 -u` 再挂。
- root jail 拒绝 `..` 逃逸；unix socket 0600（同用户信任域，与 ssh 同级）。
- ponytail 天花板注释：同用户恶意进程可经 socket 读 Mac 全盘（与 ssh 同权限域）；升级路径=Mac server 加 per-session token 校验。

## 7. 性能天花板（ponytail 注释记升级路径）

- 每 op 一次 RTT：远端 rg/git/大目录 ls 会慢（挂载式固有代价，用户已选）。先**不做**任何缓存。
- 升级路径（疼了再加，按序）：属性缓存（entry/attr timeout 1s）→ readahead/读缓存 → negative dentry 缓存 → 大文件分块并发读。
- 写穿无缓存 → 无一致性问题；Mac 改完远端**立即**可见（比 mutagen 的轮询更实时）。

## 8. 测试

- 纯函数单测：root jail 路径逃逸拒绝、部署 argv/版本戳路径、sock 路径、挂载点非空判定、uid/gid 改写。
- **一个真机端到端 check**（`make test` 内 env 守卫跳过无远端时；或 scripts/cbvfs-e2e.sh）：挂载→远端写文件→Mac 见→Mac 改→远端见→远端删→Mac 消失→卸载。断言基于文件内容，不用框架。
- 硬性：每步 `make test` + `make build` 全绿（AGENTS.md）。

## 9. UI 变更

- 共享目录对话框：标题/副标题改挂载语义（「服务器通过挂载直接读写 Mac 目录，按需传输、不复制」）；两框标签保留（Mac 目录 / 服务器挂载点）；空目录琥珀提示保留；开关未开警告保留。
- 项目 rail/状态：挂载状态行（已挂载 / 断开 / 未挂载）+「重挂」菜单项（rail.go:330 附近）。
- 设置页：删 syncIgnore 输入；sharedDirEnabled 副标题改「总开关…挂载式按需共享」。
- 添加远程对话框灰字改「仅远程打开、不共享 Mac 目录」。

## 10. 交付顺序

1. `internal/vfs` Mac server + root jail + 单测。
2. `cmd/cbvfs-agent` + Makefile 交叉编译目标（amd64/arm64）+ 打包入 Resources。
3. `internal/app/vfs.go` 生命周期 + 集成点替换 + 单测。
4. UI 文案/状态/重挂。
5. **删除 mutagen 整套**（§5）+ 研究文档标注。
6. 真机端到端 check + make test/build + 用户验收。

## 11. 参考

- PoC 源码与实测：/tmp/fuseprobe（go-fuse v2.7.2 非特权挂载）、ssh -R unix socket curl 实测（2026-12-08）。
- 研究文档：docs/research/2026-12-07-shared-virtual-directory.md（路线 A/C 对比）、docs/research/2026-12-08-mutagen-embedding.md（部署模型来源）。
- 依赖：github.com/hanwen/go-fuse/v2 v2.7.2（BSD）、github.com/pkg/sftp（MIT）。
