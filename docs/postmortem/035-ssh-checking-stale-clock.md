# 035 - SSH checking 耗时不增长及控制通道失败

- **日期**：2026-12-31
- **级别**：P1
- **领域标签**：`ssh-remote`、`mygo-ui`
- **涉及文件**：`internal/hostrouter/transport.go`、`connect.go`、`router.go`、`internal/app/remote_events.go`、`remote.go`、`bg_tasks.go`

## 现象与影响

远端 SSH 运行面连接停在 30% checking，任务面板总显示 0s。现场 SSH master 存活但实际 session channel 被拒绝，另一路主机连接成功；本机 daemon 实例更换时 UI 可能还持有旧 attempt 编号。

## 根因分析

1. SSH 伪任务每次构建都赋 `StartedAt=time.Now()`，导致耗时恒归零，而且响应式 key 没包含耗时。
2. UI 镜像用 attempt 过滤迟到事件，但 attempt 仅在一个 daemon 实例内有效；新实例从低序号开始时可能被旧镜像拒绝。成功/失败终态也可能被迟到的同 attempt 进度复活。
3. `ssh -O check` 只能证明本地 mux master 存活；不能证明上游 SSH channel 可打开。架构 probe 遇到退出255会重复尝试，且未保留 stderr。

## 错误模式 vs 正确修复

由 daemon 在 attempt 创建时记录真实起始时间，所有进度保留时间，UI 不重新计时。daemon instance_changed 后重置 host mirror 与旧 UI client，epoch 拒绝旧异步结果；终态拦截同 attempt 迟到 checking。明确 architecture、binary、install 等阶段，架构探测只执行一次，使用配置的 SSH 连接超时，SSH channel 退出255立即结束该批探测，保留有限 stderr；控制面与数据面均仅使用已建立的 SSH master，禁止静默直连重认证。

现场第三方 SSH 代理连接生命周期异常属于另一项缺陷；本修复不能保证远端 sshd 或跳板容量恢复，不重启共享系统，也不把 SSH master 存活伪装成连接完成。

## 防回归措施

- `TestSSHProgressElapsedAndTerminalAreStable`：真实 UI fixture显示37s、39s；失败/成功后旧进度不复活。
- `TestSSHMirrorDaemonInstanceResetAllowsNewAttemptAndRejectsOldRPC`：实例更换后接受新 attempt 并拒绝旧 RPC。
- `TestArchitectureRefusalDoesNotRetryOrDeploy`：模拟 mux session 拒绝，单次探测，无部署，stderr保留。
- `TestHostConnectionProgressRetainsAttemptStart`：开始时间在 architecture/binary 步骤间稳定，旧 attempt progress 被拒绝。

## 首次通道超时修正

代理可能先完成本地 SSH 认证，再按需登录上游。双通道冷启动实测约 14 秒，固定 8 秒会使首次架构探测提前失败。首次命令沿用 SSH 连接超时，默认 60 秒，父级取消仍立即生效。通道明确拒绝时仍然直接返回。回归测试 `TestArchitectureUsesSSHConnectionBudget` 覆盖慢通道和较短的自定义预算。
