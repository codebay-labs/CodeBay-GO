# Claude Code / Magpie ACP 上下文实测（2027-01-01）

## 测试边界

- 实际使用已缓存 Claude ACP 0.113.0（Claude Agent SDK 0.3.331）。Claude picker 选择 `provider/deepseek-model[1m]`、low effort；CLI 实际 Anthropic Messages wire model 是 `provider/deepseek-model`，没有 `[1m]`。同一授权本地 Magpie（此前 DSH 所用网关），不改用户活跃配置、会话或业务文件，不调用原生 Claude 模型，不安装软件。
- 临时 HOME、配置目录、项目、CodeBay 数据库及真实 headless MCP helper。原始频道上下文测试从真实 Hub 生成合成频道/成员角色、只读政策、验收任务、记录员历史、冷/暖轮。真实频道工具授权经 Hub；正文没有用户私聊或业务资料。
- 隔离 loopback guard 验证 wire model、短合成验收码、最大输出、频道工具，并限制每个真实会话只有一条模型主请求。配置输出上限 512；拒绝无频道工具的辅助请求（其 system 有 title 字样）和外部请求。这一点与未经限制的日常 Claude CLI 不同；不将被拦截请求计为真实模型用量。HTTP 返回用量从 Anthropic SSE 独立读取，ON 与内置代理计量一致。
- 5 条真正转发到本地 Magpie 的主请求：前两条 HTTP 403，无成功模型用量；之后 3 条成功。守卫后续移除了测试专用反代自动追加的 X-Forwarded-For，真实请求成功；没有前两次原始响应错误详情，不能确定因果，也不归因用户的真实 Claude 配置异常。
- setup-only 和 wire-only 分别禁止生成、禁止任何模型请求转发；local mock 不访问网关、返回合成 usage 23+10。未改真实频道、实际服务器、用户设置或发布。

## 实际冷启动（一个配对样本）

| 样本 | Ready | Prompt prepare | 发出→首个可见 ACP 文本 | 发出→完成 | 新建→完成 | ACP Used / Size | 实际输入 + 输出 |
| --- | ---: | ---: | ---: | ---: | ---: | --- | --- |
| 短提示 ON，修复前 | 700 ms | 66 ms | 848 ms | 977 ms | 1754 ms | 23095 / 1000000 | 23085 + 10 |
| 短提示 OFF | 581 ms | 60 ms | 535 ms | 559 ms | 1211 ms | 22514 / 1000000 | 22504 + 10 |
| 原始 Hub cold ON，修复后 | 537 ms | 60 ms | 788 ms | 861 ms | 1474 ms | 24886 / 1000000 | 24875 + 11 |

三个成功样本都准确命中合成验收码。配对短提示 ON 比 OFF 多 581 个实测输入 tokens（频道与恢复工具一起注册，37 vs 33 tools），新建到完成多 543 ms、发出到首字多 313 ms；每组只有一次，不能作严格因果或吞吐推断。两个短提示样本的 first-visible 是服务首个非空 agent message event，未单独计时 marker；原始 cold 使用 ACP 事件独立确认完整 marker，prompt 开始至 marker 903 ms，含 60 ms prompt prepare。原始 cold 有完整生产 prompt（未改动），38 tools 含频道及恢复；内部代理 measured、health ok、0 folds。全部三个成功模型调用合计 **70,464 输入 tokens、31 输出 tokens**（含缓存口径，以网关返回为准）。前两条 403 未取得成功模型用量，不纳入合计。

## 明确修复：Claude [1m] 首次预算

测试从实际 ACP 观察到声明的窗口 1,000,000，CLI wire 则去掉终结 `[1m]`；修复前代理把该精确模型回退成通用 DeepSeek 128,000，即使实际首轮成功且 ACP size=1M，代理的首次预算读取仍为 128,000。零转发 wire-only 也复现了该预算错误。

修复仅对实际 Claude ACP 当前 picker 明确、有精确 wire ID 的 `[1m]` 选择写入 1,000,000 客户端声明预算；保留包含 suffix 的 route model 选择身份，仅 Claude 的预算匹配剥去合法终结后缀。切换同模型无后缀、另一 provider 或另一选择时清除旧 generation 窗口；迟到 usage 不归到新选择。这没有将其他未知模型、别名或其它代理的模型后缀猜成 1M，也不声称模型服务真正支持百万长请求。

回归：严格 selector 解析、相同 wire 档位切换、跨 provider、非 Claude 隔离、迟到 usage 都有离线用例；真实 Claude ACP + Hub cold 本地 mock 读取初始 **1,000,000**，最后追加的一条真实原始 cold ON 再次验证初始 engine window=1,000,000、实际 24,875+11 usage 和验收码通过。

## 原始频道上下文暖轮（本地 mock，不消费真实模型）

ON、OFF 分别通过真实 ACP 同一 session 的 Hub cold 原始 prompt 和 warm delta 两轮；频道工具均在 wire，只有 ON 声明恢复工具（38 vs 34）。Claude SDK 暖轮会去掉原始 prompt 的首尾空白，早期逐字段完整字符串校验错判；ON/OFF 都呈现该行为，排除了内置引擎篡改原文。现在只允许外层 whitespace 被移除或有序 text/cache block 拆分；内部字句、顺序与验收码完整保留，且两个样本的冷/暖精确 marker 都通过。mock 的 23+10 usage 是合成，不作为费用或真实性能数据；ON cold/warm 实际 engine 窗口都为 1,000,000。

## 可复现

默认普通 Go 测试不发网关请求。用已安装 Claude ACP entry 与临时编译的 headless helper，不需要安装或复制用户真实会话。敏感 gateway key 只经环境注入，勿写入命令历史、报告或日志。

```sh
# 请指向现有实际 ACP entry、临时 headless helper
export CODEBAY_CLAUDE_ACP_ENTRY='<cached Claude ACP dist/index.js>'
export CODEBAY_MAGPIE_MCP_EXE='<isolated headless CodeBay executable>'
CODEBAY_LIVE_CLAUDE_MAGPIE_ACP=1 CODEBAY_CLAUDE_MAGPIE_ORIGINAL=1 \
  CODEBAY_CLAUDE_MAGPIE_LOCAL_MOCK=1 CODEBAY_CLAUDE_MAGPIE_WARM_MOCK=1 \
  go test ./internal/acpservice -run '^TestLiveClaudeMagpieACP$' -count=1 -v
# 可加 CODEBAY_CLAUDE_MAGPIE_DIRECT=1 做关闭引擎的本地对照。
# 实际短请求：事先安全设置 CODEBAY_MAGPIE_KEY / CODEBAY_MAGPIE_MODEL，
# 仅当明确授权并理解它会消耗用量时运行；不设 LOCAL_MOCK / WARM_MOCK。
# CODEBAY_CLAUDE_MAGPIE_SETUP_ONLY=1 仅 ACP 初始化；
# CODEBAY_CLAUDE_MAGPIE_WIRE_ONLY=1 则发送 ACP 合成提示但强制阻止网关生成。
```

尚未测真实百万 token 历史折叠、真实生产 warm 模型性能、未经 guard 的辅助模型消耗或桌面 UI 绘制延迟。不要将这些短合成测试当作所有实际开发会话的结论。
