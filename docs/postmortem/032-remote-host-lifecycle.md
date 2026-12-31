# 032 - 已移除 SSH 主机被历史档案重新注册，停用项目仍可执行

- **日期**：2026-12-31
- **级别**：P1
- **领域标签**：`ssh-remote` / `acp-lifecycle` / `daemon-core`
- **涉及文件**：`internal/hostrouter`、`internal/daemoncmd`、`internal/app`、`internal/acpservice`

## 现象与影响

项目机器已经移除，但后台仍在重连并计入桥接状态；停用机器的项目/标签仍参与普通选择和后台扫描。真实只读检查发现已删除的机器无项目/机器设置记录，仍有一个成员档案引用该机器，一个启用的成员继承档案，由此触发后台预连接。历史策略不得因此删除。

## 根因分析

旧代码将项目、频道成员、已连接状态全部混为注册清单。成员的有效 Remote 由档案覆盖；预热绕过注册校验，删除机器仅关闭当时的 UI/连接而未撤销 daemon 运行权限，重启后重新注册。停用仅禁止连接，普通项目/标签列表仍遍历全部记录。

## 正确修复

- 注册状态以显式机器清单为准（无该设置的老安装仅兼容项目记录），成员档案不是注册来源。显式空清单不能退回历史记录；显式添加/项目换机才登记新主机。
- 移除、停用同步取消 flight/认证/隧道/桥接，推进 attempt，阻断旧回调、自动重试和普通 RPC；已停用项目/标签在普通执行入口过滤，但保留历史与管理页的启用入口。
- 当前窗口控制的明确 Agent/PTY 通过已有连接结束，不主动连接离线主机。远端频道会话仅对宣告能力的新 daemon 使用原子 attempt/归属校验关闭，旧版不确认关闭。共享远端 daemon 缺少排他 owner 机制，不能以非原子空闲检查或进程名推断所有权并杀全局 daemon，状态明确标为远端退出未确认。

## 防回归措施

- `TestHostsRPCDeletedProfileReferenceDoesNotPrewarm`：真实 SQLite 档案继承、daemon RPC 调用、重加/删除与保留记录。
- `TestRegisteredHostLifecycleRejectsHistoricalReferences`、`TestExplicitEmptyHostInventoryDoesNotReviveReferences`、`TestDisableClosesOnlyOwnedAttemptOnCapableLivePeer`、`TestExpectedChannelAttemptCloseIsAtomicAndPreservesOtherOwner`。
- `TestMachineLifecycleRetainsHistoryButFiltersActiveProjects`、`TestDisableStopsOnlyExistingOwnedDesktopTabs`：实际本机 UI 运行入口和假远端 RPC/PTY。
