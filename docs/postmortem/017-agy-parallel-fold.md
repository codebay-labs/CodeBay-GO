# 017 - agy 折叠并行工具调用后持续返回 HTTP 400

- **日期** 2026-12-28
- **级别** P1
- **领域标签** `acp-lifecycle`、`bilicontext`
- **涉及文件** `internal/bilicontext/manager.go`、`google_fold.go`、`google_fold.mjs`

## 现象与影响

agy 使用托管代理时，部分长会话在首次大范围折叠后收到 Gemini 的 `Function call is missing a thought_signature`。重试同一段历史仍失败。扩大模型窗口只能推迟触发时间。

## 根因分析

`billion-context` 0.1.219 可以分别保护每次调用和对应结果，但同一条 Google 模型消息内的并行调用可能只有首项带签名。折叠边界在并行批次中间时，前两次调用和结果被折走，受保护的后两次调用和结果留下。重建的消息以无签名调用开头。上游跟踪见 [#6887](https://github.com/ranxianglei/billion-context/issues/6887) 和 [#6888](https://github.com/ranxianglei/billion-context/pull/6888)。

## 修复

在托管代理启动时为已确认的 0.1.219 模块加载进程内兼容代码。并行调用含签名时，复用内核已有的整轮撤回逻辑，避免局部折叠。整批离开保护区后仍能正常压缩。历史残缺时，只有当前请求仍提供完整原始批次、缺失前缀确属活跃折叠、调用和结果逐个匹配，才在首次请求视图与压缩回环刷新视图中补回缺失部分。签名使用原值，不改写 npm 安装文件或历史数据库。

## 防回归措施

- `TestGoogleFoldLoaderScope` 检查版本和模块边界。
- `TestGoogleFoldIntegrity` 检查历史恢复、无签名批次、正常整批折叠和局部折叠。设置 `CODEBAY_TEST_BILI_ROOT` 为已安装包的根目录后，同时对原始内核与兼容后的内核运行同一组样例。
- `TestGoogleFoldProxySmoke` 使用临时目录、真实代理及本地假上游验证调用顺序和签名位置。
- 升级代理时必须先复验。未识别版本不应用该补丁。
