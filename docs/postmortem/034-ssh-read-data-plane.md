# 034 - SSH 文件/Git 读路径被远端 Daemon 部署阻塞

- **日期**：2026-12-31
- **级别**：P1
- **领域标签**：`ssh-remote`、`git`、`mygo-ui`
- **涉及文件**：`internal/hostrouter/data_plane.go`、`data_git.go`、`transport.go`、`internal/files/remote.go`、`internal/gitapi/remote.go`、`internal/gitread/remote.go`、`internal/app/panels.go`、`git_gateway.go`

## 现象与影响

SSH 主机架构探测、远端组件部署或 stdio 握手失败时，即使 SSH 本身正常，文件浏览、预览和 Git 读查询也一并不可用。长时间失败可由多个仓库重复触发部署探测并放大负载。上一轮 033 已修复重试风暴和主窗口同步等待，本轮解除基础读数据对远端部署的强依赖。

## 根因分析

桌面读路径先调用 `ensureRemoteBackend`，HostRouter 原先只提供完整 daemon link 的 ready 状态；底层 SSH master 正常并不代表远端 daemon 可用。独立读取不需要此生命周期。真实 SSH fixture 还发现长别名和带端口地址的临时 ControlPath 会因 OpenSSH 的额外路径后缀超出 Unix Socket 长度限制。

## 错误模式 vs 正确修复

- 错误：所有文件和 Git 请求都先拉起远端 daemon；每个仓库独立尝试连接；直接用本机路径兜底。
- 正确：保持本机 daemon 为唯一授权/路由入口，授权后以封闭白名单分流；基础文件读取使用独立 SFTP channel，类型化 Git 读取看实际命令/文件系统需求，复用解析器；故障冷却与并发上限共享，断开/停用/删除取消精确租约，不影响其他主机与 master。复杂写入及运行态仍由拥有数据的 daemon 协调。
- SFTP 不可用与 Git 执行能力不可用分别冷却；真实 SSH transport 失败才共享熔断。SFTP v3 静态 canonical/symlink 边界检查不构成针对远端恶意并发重命名的原子沙箱；单层列表有结果上限和请求截止时间，但库仍缓冲一层返回。递归文件搜索不迁移。
- Git 只读命令禁用交互、可选锁、外部 diff/textconv/fsmonitor、网络协议；限制 argv、输出和远端时限；依赖 GNU timeout 拥有命令组，stdin EOF watchdog 结束本次命令，不能杀共享 master。没有该能力时明确拒绝而非无界执行。远端账户自身和其信任的 Git 配置仍是信任边界。

## 防回归措施

- `TestSSHDataRealMasterSFTPWithoutDaemon`：隔离真实 OpenSSH master + SFTP/Git，既不用远端 daemon，又验证取消后 Git PID 退出且 master 仍可读。Mac 缺 GNU timeout 时仅测试夹具提供同语义进程组监督器；真实服务器未被测试。
- `TestSSHData58FailuresShareOneChannelAttempt`、`TestSSHDataRevocationCancelsOnlyOwnLease`、`TestSSHDataRPCAuthAndDaemonIndependence`：58 路失败一次尝试、精确撤销及 RPC scope 门禁。
- `TestRemoteReadMethodsAgainstRealGitFixture`、`TestRemoteDiscovery58ReposOneListingPerDirectory`、`TestRemoteSFTP...`：17 方法真实 Git/协议夹具、58 仓库发现上限、越界和取消。`TestRemoteGitReadsDoNotBootstrapDaemon` 与 `TestColdGitAndExplorerClickKeepsUIResponsive` 覆盖 UI 入口。
