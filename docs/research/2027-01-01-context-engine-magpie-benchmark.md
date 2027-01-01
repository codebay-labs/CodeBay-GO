# 内置上下文引擎：Magpie / DeepSeek 实测（2027-01-01）

## 测试边界

- 使用现有本地 Magpie 的 DeepSeek Flash 模型网关，经实际 HTTP 请求或 CodeBay 内置引擎实际 HTTP 代理入口。
- 所有测试消息、工具历史及待恢复标记均为合成数据；没有访问生产项目、频道历史、真实用户会话或运行中的配置。
- 实际模型配置窗口为 1,000,000 tokens。较长合成请求测试使用**人工限制** 4,000 tokens（并非真实模型容量），使小规模测试能够触发折叠。模型输入预算扣除输出预留、保护余量后为 2,976 tokens。
- 测试控制单次响应上限、请求次数与总 token 规模。测试耗时为本地请求到响应读完，非 UI 的 ACP 首字、非严格可比较的网络性能基准。初次基线开启模型默认思考；复测使用禁思考及更充足输出预算，不能据此直接比较速度。

## 实测结果

| 阶段 / 场景 | 模型输入 | 模型输出 | 耗时 | 引擎窗口 | 折叠 | 事实结果 |
| --- | ---: | ---: | ---: | ---: | ---: | --- |
| 基线，短请求直连 | 51 | 45 | 3.065 s | — | — | 未通过 |
| 基线，短请求内置 | 51 | 13 | 0.686 s | 128,000（错误） | 0 | 未通过 |
| 基线，长工具历史直连 | 8,088 | 160 | 1.533 s | — | — | 未通过，输出达到上限 |
| 基线，长工具历史内置 | 8,088 | 160 | 1.089 s | 128,000（错误） | 0 | 未通过，输出达到上限 |
| 修复后，短请求内置 | 26 | 8 | 0.419 s | 1,000,000 | 0 | 通过 |
| 修复后，长工具历史直连 | 8,062 | 15 | 0.401 s | — | — | 通过 |
| 修复后，长工具历史内置 | 4,597 | 45 | 0.620 s | 4,000（人工） | 2 | 通过 |
| 自主恢复，第 1 次 | 4,956 | 82 | 0.842 s | 4,000（人工） | 2 | 模型发出 context_read |
| 自主恢复，第 2 次 | 2,732 | 8 | 0.469 s | 4,000（人工） | 3 | 通过，返回隐藏原始事实 |

合计 **9 次成功的网关模型请求，36,651 输入 tokens、536 输出 tokens**，以上来自网关返回的实际使用量，不是本地估算。两次失败的 ACP 新会话启动没有取得模型用量快照，不包含在上述合计。

长历史同条件对照：实际输入 8,062 → 4,597，少 3,465 tokens（约 **43.0%**）；两边均准确返回所问合成事实、正常结束。内置引擎另有一次显式程序内 recovery 工具调用，证实折叠原文仍可恢复；这不等同于模型自主恢复。

## 模型自主恢复闭环

第一次实际代理转发前，由隔离测试传输检查确认：隐藏的合成事实不在请求正文内，原文引用确实存在。模型发出一个真实 `context_read` 工具调用；测试只允许并执行该引擎工具，将返回内容附加给模型。第二轮输出精确命中原始隐藏事实，无额外工具调用。

两轮合计 **7,688 输入、90 输出 tokens、约 1.32 秒**。这是实际模型自主工具请求及真实引擎恢复闭环，不是人工把答案注入模型。

## 补充：完整 DSH ACP 真实冷启动与暖轮

后续通过严格隔离的新 HOME、实际 DSH ACP 安装、普通 DeepSeek Flash 模型（Magpie）、相同关闭思考档及相同短合成提示，完成了实际 CodeBay `Service.StartOwnedChannel` → ACP initialize → session/new → prompt → 首个可见文字 → 结束。频道及上下文 MCP 使用真实 headless CodeBay 子进程；频道只返回隔离 fixture 能力，不连接真实频道。未调用其他业务工具。

计时说明：ready、total 从测试调用 StartOwnedChannel 开始；initialize / session-new 是服务 run() 起的累计时点；prepare 是新 prompt 开始至发送模型前；首字是 prompt 发出至首条非空可见 ACP 文本事件，**不包括客户端 UI 渲染与用户网络显示**。暖轮仅计算本轮 reply_ms，与新会话 startup 不混算。ON/OFF 按顺序交错，样本量小且非严格随机，不能把几百毫秒波动视为因果。

| 模式 / 样本 | initialize 累计 | ready | prompt prepare | 发出→首字 | reply | 新建→完整回复 | 上下文用量 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| ON 冷1 | 392 ms | 488 ms | 16 ms | 864 ms | 894 ms | 1,383 ms | ACP 7,232；实测 7,223+9 |
| OFF 冷1 | 391 ms | 447 ms | 16 ms | 600 ms | 632 ms | 1,080 ms | ACP 6,645；无代理 |
| ON 冷2 | 397 ms | 495 ms | 15 ms | 541 ms | 572 ms | 1,068 ms | ACP 7,230；实测 7,221+9 |
| OFF 冷2 | 388 ms | 446 ms | 15 ms | 449 ms | 481 ms | 928 ms | ACP 6,645；无代理 |
| ON 暖（冷1后） | — | — | 38 ms | 426 ms | 483 ms | — | ACP 7,262；实测 7,253+9 |
| OFF 暖（冷1后） | — | — | 21 ms | 514 ms | 555 ms | — | ACP 6,675；无代理 |

冷启动每组 n=2：

- 启动到 ready：ON 488–495 ms，中位 491.5；OFF 446–447 ms，中位 446.5，差约 45 ms（含恢复工具注册及代理准备）。
- StartOwnedChannel → 首个可见 daemon 文本约 ON 1,051–1,368 ms、中位 1,209.5；OFF 910–1,063 ms、中位 986.5。
- 新建至完整回复：ON 1,068–1,383 ms、中位 1,225.5；OFF 928–1,080 ms、中位 1,004。暖轮各一次，ON 483 ms、OFF 555 ms。
- ACP 同字段冷 ON 7,230–7,232 vs OFF 6,645，差约 585–587 tokens（额外恢复工具及系统上下文可能贡献，未严格分离）。OFF 不读取代理用量、无法取得相同计费口径的精确数值，不能把客户端历史当作代理计量。
- 6 次实际 ACP 回复均准确、全部完成，ON 代理三轮均实测、0 折叠（低历史场景）。首次真实 HTTP 首字 779/462 ms、暖轮 396 ms。没有复现此前 10–50 秒延迟。
- 观测到 DSH 在完整用量已收到后关闭代理流，因此日志原来的 cancelled 容易误导；改为 closed_after_usage（不宣称全部上游已结束），保留未计量取消及其它流错误。

隔离装配也得到明确诊断：旧最小 profile 的模型目录未正确解析；补齐与实际普通 Flash 一致的目录能力后无 MCP 初始化 460 ms。完整 MCP 的 60 s 超时源于测试 Broker 缺少生产 Hub 提供的能力直连回执，而 DSH 在 session/new 前等待 tools/list；安装合成受限处理器后全量 MCP setup-only 500 ms 成功。另从实际 DSH ACP 源码确认该协议的 STDIO 声明使用无 type 字段，已在 DeepSeek 适配层窄兼容，不改变其它适配器/HTTP/SSE 声明。

### 真实首次预算红绿回归（另两次独立冷会话）

在配对冷/暖样本之外，增加首模型请求的实际引擎 Window 断言，以区分 ACP 客户端 Size 与代理真正采用的预算。

| 独立样本 | Ready | 发出→首字 | 新建→完整 | ACP 窗口 | 实际首次引擎窗口 | 代理实测 |
| --- | ---: | ---: | ---: | ---: | ---: | --- |
| 修复前（事实答对，预算断言失败） | 495ms | 949ms | 1,476ms | 1,000,000 | **128,000** | 7,223+9 |
| 修复后（事实和预算断言均通过） | 496ms | 609ms | 1,136ms | 1,000,000 | **1,000,000** | 7,223+9 |

问题：DSH 在首次 request 前，客户端尚未提供 usage_update，旧实现将非 Codex 路由初始窗口置零，虽能规范化 Magpie picker，仍回退通用 DeepSeek 128K 估算。修复：从与实际 loopback overlay 相同的最后 DSH provider catalog 选择精确匹配的结构化 picker、完整 provider/model ID 与显式正整数窗口/输出上限；遇到未知、歧义、非法值不猜测，保留运行时 ACP 更新。修复后的实际 engine setup 仅 1ms。

本节 ACP 共实际完成 8 次短提示（6 个配对样本、2 次预算红绿）；其中 5 次 ON 的代理实测合计 36,143 输入、45 输出 tokens，OFF 3 次只能取得 ACP 客户端记录，不当作精确模型计费。连同代理层实测 9 次，合计 17 次实际完成的模型提示；可精确计量的 14 次累计 72,794 输入、581 输出 tokens。纯 setup-only 不发送模型提示。

## 发现与改进

1. **模型选择器导致窗口错误。** DSH 传递结构化 Magpie picker `["magpie","provider/model"]`，线上 OpenAI 请求则使用完整的 `provider/model`。之前只规范化 JSON 字符串，导致窗口匹配失败回退到通用 128,000。修复后保留 provider/model 限定，实际使用 1,000,000；独立人工 4,000 窗口亦真实生效，避免同名模型跨 provider 错配。完整 ACP 首次路由另有显式 DSH catalog 预算解析的红绿验证，见上节。
2. **单纯估算会低估实际 token。** 人工 4,000 窗口下，首次折叠后本地估算输入 2,694，实际代理计量 4,597；之前错误显示健康。现以同轮实测超过输入预算触发预算告警，保留实际数值及估算的区别。后续按真实计量校准，不强行剪掉保护中的关键消息。自主恢复第二轮实际 2,732，已低于人工输入预算。真实生产百万窗口尚未达到折叠阈值，不能声称已经用真实 100 万 token 长历史验证。
3. **早期 ACP 装配诊断（后来已解决）。** 使用隔离新 HOME、最小 profile 和 CodeBay 数据目录：完整频道 smoke 的 ACP initialize 在约 792 ms 完成，但 session/new 在 60 s 超时；第二次最小、不挂频道 MCP 的隔离 smoke 在约 445 ms 返回失败（未检测到 timeout/MCP 错误文本标记）。独立追加的纯初始化（Prompt 为空，不请求模型）在约 448 ms 再次明确停在 session/new，未匹配超时、MCP、模块、权限、配置等安全错误类别；之后只初始化诊断捕获 JSON-RPC -32603（internal error），脱敏类别为 provider/model，通过只读配置对照补齐隔离 profile 的显式模型插件声明后，session/new 仍以同一错误失败（501 ms）。具体临时环境缺失原因不明，不能归因生产 CodeBay 缺陷。当时尚未取得成功 prompt 或 ACP 使用量；后续修复和实际测量见上节。完整桌面 UI 渲染未测试。

4. **系统指令隔离。** 补全 Chat Completions、Responses、Google 请求的 system/developer 作用域，保留同会话相同原文/角色的计划复用，但不同指令作用域不会读取旧计划、引用或旧合成摘要。对相同历史、不同系统指令进行了独立回归验证。
5. **迟到计量和会话生命周期。** 将请求安排时的 provider / generation 与代理计量绑定；provider 切换后旧响应不得误计到新 provider，也不得覆盖新请求校准。清理 session 后迟到响应不得复活已删除的数据；关闭存储与写入串行化。对应独立回归覆盖迟到旧 owner、清除 session、其他 session 不受影响和存储关闭并发。

合并版本全仓 `go test ./...`、contextengine、contextlaunch、ACP 和 acpservice 的 Race 回归、关键模块 `go vet`、桌面及 headless `go build`、`git diff --check` 均通过；默认真实网关、ACP smoke 用例均为 opt-in，不读取真实配置、不发送模型请求。

## 可复现方式

默认 Go 测试完全离线，真实网关用例仅在明确设置环境变量时启用。应使用授权的本地 Magpie HTTP gateway 和已配置的合法模型；密钥仅从环境传入，不写入源码、命令示例、报告或输出。

```sh
# 先通过安全方式将授权网关密钥设置到 CODEBAY_MAGPIE_KEY
export CODEBAY_MAGPIE_MODEL='<provider/model>'
export CODEBAY_LIVE_MAGPIE=1
CODEBAY_MAGPIE_SCENARIO=recheck go test ./internal/contextengine -run '^TestLiveMagpieContext$' -count=1 -v
CODEBAY_MAGPIE_SCENARIO=recovery go test ./internal/contextengine -run '^TestLiveMagpieRecoveryLoop$' -count=1 -v
# ACP smoke 是单独的 opt-in，有 70 秒上限，只创建临时隔离 profile
# 先独立编译真实 MCP helper；不启动 daemon 或安装应用
mcp_dir=$(mktemp -d)
go build -tags codebay_headless -o "$mcp_dir/codebay" ./cmd/codebay
export CODEBAY_MAGPIE_MCP_EXE="$mcp_dir/codebay"
# ACP 请选择配置中的普通 DeepSeek Flash（包含其真实 reasoningEfforts）
CODEBAY_LIVE_MAGPIE_ACP=1 go test ./internal/acpservice -run '^TestLiveMagpieACP$' -count=1 -v
# 同一新会话再跑一条暖轮，以及无引擎对照
CODEBAY_LIVE_MAGPIE_ACP=1 CODEBAY_MAGPIE_ACP_WARM=1 go test ./internal/acpservice -run '^TestLiveMagpieACP$' -count=1 -v
CODEBAY_LIVE_MAGPIE_ACP=1 CODEBAY_MAGPIE_ACP_DIRECT=1 CODEBAY_MAGPIE_ACP_WARM=1 go test ./internal/acpservice -run '^TestLiveMagpieACP$' -count=1 -v
# 纯初始化排查，不发送任何模型提示
CODEBAY_LIVE_MAGPIE_ACP=1 CODEBAY_MAGPIE_ACP_MINIMAL=1 CODEBAY_MAGPIE_ACP_SETUP_ONLY=1 go test ./internal/acpservice -run '^TestLiveMagpieACP$' -count=1 -v
```

真正生产长会话验证应选择业务无关合成数据，逐步扩大规模并监测实际上下文、折叠、恢复成功率、代理计量与 ACP 启动分段，而不是直接发送百万 token 测试请求。
