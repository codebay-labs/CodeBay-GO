# 033 - Git/Explorer 冷启动卡顿与失联主机批量重连

- **日期**：2026-12-31
- **级别**：P1
- **领域标签**：`mygo-ui` / `ssh-remote` / `daemon-core` / `git`
- **涉及文件**：`internal/app/workspace.go`、`local_cache.go`、`panels.go`、`gitworkbench.go`、`git_scan_limits.go`、`remote.go`、`internal/hostrouter`、`internal/rpc`

## 现象与影响

资源管理器和 Git 工作台首次进入阻塞窗口，扫描进度出现 7/1、58/1，SSH 主机失败后多个仓库反复报 probe remote architecture: exit status 255。实际日志显示两个有效主机同时连接失败，后续又恢复，不能将所有错误归因于已移除主机。既有 SSH master 检查成功，但一次低成本只读远端 uptime/进程汇总返回 255，没有取得 CPU/负载数据；不声称已证明远端服务器过载。

## 根因分析

1. 模式切换同步调用 workspace.save；UI 路径的 daemonCache.Get 在内存未命中时同步执行 cache.get，特别是恢复多个文件或展开目录、每帧读取 boot 缓存。
2. Git discovery 将一个 seed 展开几十个仓库，进度仍使用 seed 数量为 total。Explorer 和 Git 重复发现，跨仓库后台 RPC fanout，连接失败后 App 每个 worker 都清除 bootstrap flight，再使用显式 hosts.connect 重置 daemon 退避。
3. hostrouter 的 RPC 排队任务在客户端取消后仍可能获得锁并转发；旧请求无法把执行 deadline 传到远端 Git 子进程。多处进度条重复使用底栏。

## 正确修复

- 工作区保存快照深拷贝、单队列合并最新待保存状态；忽略旧 layout 响应，退出最多限时排空。不在点击/绘制线程等待 cache IPC，缓存后台加载，Explorer 根节点先显示；局部错误保留缓存并可明确重试。
- 每个已注册远端仅允许一个后台 Git RPC 同时执行，本机两个；相同 host + 目录 + 扫描规则的 discovery 合并。首次 host_unavailable 停止该 host 剩余扫描，按 host 聚合错误。已失联主机共享一个 bootstrap，后台请求不清除失败退避，显式重试才可重置；成功复位冷却。
- 通过可选 RPC timeout_ms 将剩余 deadline 传入远端 handler，Git runner 已按 context 取消进程组；已取消而尚未获取锁的请求不得发往远端。旧版远端忽略该字段，已运行旧版请求不能保证即时撤销；新版本在 deadline 后结束，不通过取消任务杀 daemon。
- 发现完成后以实际仓库数为分母，进度单调且不超过 total；失败/取消不每帧自动重复启动。工作台逐步展示已完成仓库，提交分页按总体 limit。底栏合并 SSH 和普通后台任务，只显示一项摘要与总任务数，明细/取消位于原弹层。

## 防回归措施

- `TestWorkspaceSaveColdRPCDoesNotBlockUIAndKeepsLatest`；`TestColdGitAndExplorerClickKeepsUIResponsive` 在缓存 IPC 刻意阻塞时验证两个实际入口、首帧和后续心跳。
- `TestFailedRemoteGitBatch58SharesOneBootstrap`、`TestAutomaticConnectFailureSharedBy58Callers`：58 次失败调用只产生 1 次 bootstrap/模拟 SSH probe；`TestRemoteBackgroundGitPeakOneAndCancelQueued`：每 host 峰值并发 1、取消后剩余请求不发送。
- `TestCanceledQueuedHostRPCDoesNotReachPeer`、`TestRPCEnvelopeDeadlineReachesHandler` 验证排队请求及服务端执行上限。
- `TestUnifiedFooterTaskIndicatorIncludesSSHAndKeepsStopInPanel`：两个任务加 SSH 统一为三个任务，7/58，取消与窄窗口；现有工作区和远程缓存回归同步更新为真实异步语义。
