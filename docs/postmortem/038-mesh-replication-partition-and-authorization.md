# Mesh 分区、重复执行及撤销风险

## 现象与影响

在多节点独立写入时，复制事件的到达顺序可以不同。初始实现存在以下风险：话题删除与离线消息创建交错时留下孤儿消息；同名附件的唯一索引冲突导致整页无法继续复制；重复来源序号未核对内容；重启时旧默认话题迁移可能重建已删除记录。副本如果直接调用执行操作，可能重复启动 Agent 或破坏原节点运行状态。节点移除若只依赖 SSH 通知，离线机器会保留旧目录。

这些是代码审查和隔离测试发现的潜在数据一致性及权限风险，不代表真实工作空间已发生数据丢失。

## 根因

- 业务事务、子记录清理和事件日志边界不统一。
- 业务唯一键没有考虑多写入来源的并发版本。
- 运行态动作没有全部检查实际所属会话的执行 owner。
- 目录缺少签名、版本及节点间传播；SSH 连通被误认为服务器间独立可达。
- 手机可能在无可用副本时把未发送请求与结果未知请求混为一谈；目录和读取水位可能回退。

## 防护

- 原子记录事件、按来源分页推进，删除优先且级联清理；同名附件保存独立版本，拒绝不一致的重复事件。
- 执行 owner 必须由创建节点确定，Mesh 新建频道 ID 必须由服务端在节点命名空间内生成（拒绝调用方指定 ID），避免两节点分区时形成同 ID 的双 owner；副本可读历史和更新安全元数据，不允许重复执行。远端删除或禁用到达后，仅取消所属本地 runtime，不根据复制事件启动任务。
- 受管成员目录由入网身份签名，版本单调；双向 TLS 绑定确切证书，直连失败尝试现有 Relay。已退役身份仅能拿到撤销证明，不能读取新历史。
- 手机以已认证节点和单调目录版本为基础自动选路；读取使用版本下限，未发送文本用加密持久化队列，结果未知不自动重放。
- 只有独立路径实际成功、常驻服务确认时才反馈相应就绪状态。

## 回归验证

- `TestMeshPartitionTopicDeleteAndArchive`、`TestMeshPartitionArtifactBranches`、`TestMeshRestartPartialPageAndDivergentReplay`、`TestMeshConcurrentOfflineWritesAndExecutionOwner`、`TestMeshProfileDeletionCannotRestoreLink`。
- `TestMeshReplicaDisablesOwnerRuntime`、`TestMeshExecutionRPCsRejectReplica`、`TestMeshRejectsCallerChosenOwnerIdentity`。
- `TestMeshThreeNodesDesktopOffline`、`TestMeshSignedRetirementProofAndDataIsolation`、`TestMeshGrantRotationRetirementFingerprint`。
- Android `MeshRouterTest` 和 `PairingLifecycleTest` 覆盖自动选路、防回退、授权撤销及未确认请求不重发。
- `scripts/test-mesh-e2e.py` 用真实独立三节点 daemon 与 Relay 验证创建节点离线、第三节点转发、分区并发写与恢复、重启收敛及去重。

网络完全隔离时不承诺即时撤销；已复制的数据不可能通过远程撤销自动擦除。没有共识的执行 owner 不应自动抢占。
