# AGY 原生 ACP：Gemini Neon Low 原始频道上下文实测

日期：2027-01-01；本机 AGY 1.6.7。与前一轮 Magpie DeepSeek 的 Google 接口不兼容问题区分。本轮不使用 Magpie gateway、API key、自定义 provider，也不切换现有原生账号。原生 `agy models` 真实 catalog 返回 Gemini Neon (Low)；通过 ACP model 与 thought_level 分别确认 `gemini-4-neon` / `low`。选择低档推理，不推断具体价格。

使用真实 CodeBay 生产 Hub 构造合成频道、角色、任务、只读策略与验收原话。原生 AGY 实际 ACP + 实际 CodeBay headless MCP，通过新建 session 执行原始冷 prompt；不读取用户业务会话或提示词。AGY 正常登录凭据通过现有原生 auth 环境使用（未读取或复制 token），`--gemini-dir` 目录明确重定向到独立临时目录，且检查实际生成的 AGY data dir；XDG、工作目录、CodeBay data/engine 独立，禁原生默认自定义、自动更新。仅继承网络代理环境，不复制其他密钥或设置。

最初尝试隔离 HOME 中仅使用原生 credential namespace marker（复制17字节非密钥命名空间、另加环境变量）均返回 session/new auth -32000；未发送模型提示词。改为现有账号正常认证 HOME + 隔离 Gemini 数据目录后，真实 ACP setup 成功。setup-only OFF 2,721ms（初始未显式继承 proxy）；ON 3,179ms（继承 proxy）。正式配对必须都继承一致网络配置，不能把这两个单独 setup 样本做严格对照。

## 真实冷会话数据

用户授权原生模型开关各一条合成任务，不主动触发额外模型回合，AGY 自身可能另做摘要/标题请求；没有声称一条 ACP prompt 精确对应一个 HTTP 请求。首个 ACP 事件与首个非空可见正文分别测量，均非桌面渲染。

| 模式 | session ready | prompt准备/发送 | 首ACP事件 | 首可见文本 | 完整回复 | 启动→完整回复 | 验收码 | ACP上下文 | 内置代理计量 |
|---|---:|---:|---:|---:|---:|---:|---|---|---|
| OFF | 2,993ms | 21ms | 2,051ms | 4,353ms | 4,807ms | 7,801ms | 精确通过 | 14,442 / 1,048,576 | 不适用 |
| ON（原生封套修复前） | 2,958ms | 18ms | 2,092ms | 4,152ms | 4,679ms | 7,638ms | 精确通过 | 14,476 / 1,048,576 | 实测 14,339 入 + 137 出 |

真实 OFF/ON 各一条已结束，原生百万窗口为 ACP 实际报告，并非 Magpie 测试的32K。开启引擎的网络请求实际成功，上游 response headers/first byte 均 4,124ms；本次辅助 ACP 事件约2.1秒、正文约4.2秒。两组时间相近，仅各一个样本，不能声称开启一定更快。原生 ON 代理实测 14,339+137=14,476，与 ACP used 一致，但内置 health=observe、reason=unsupported_request、实际 engine window=0、fold0。原生窗口不等于已完成折叠；这里发现的是真实协议适配缺失。未添加长业务历史、未继续真实模型请求。

## 原生协议根因和离线修复

另启动真实 AGY ACP，对其配置仅 localhost Cloud Code 模拟服务，所有外部代理请求拒绝，使用合成 catalog/project 和完全合成测试文本，不记录任何 auth、路径值或正文。实际捕获的 native HTTP 路径为 `/v1internal:streamGenerateContent`，Content-Encoding 为 identity。顶层 JSON 字段名为 project、requestId、request、model、userAgent、requestType；内层 request 含 contents、systemInstruction、tools、labels、generationConfig、sessionId。两条同 wire model 的 HTTP 中，辅助标题/检查点 requestType=checkpoint（无 tools），主请求 requestType=agent（有 tools）。原 parser 只查根 contents，解释真实 ON 的 unsupported_request 和预算0，非网络或模型错误。

修复精确 native v1internal endpoint 解包，内层 contents 和 generationConfig 进入折叠、预算和 scope 逻辑；仅明确 requestType=agent 且模型有效时作为主请求，不受 model 名包含 worker 的启发式误判。同模型 checkpoint 和无法明确分类的 wrapper 不污染 main meter；原样 observe。回写在内层，保留所有外层以及 inner metadata 未识别字段，模型侧签名、顺序与最近/结构化批次不变；拒绝 duplicate keys、顶层 contents 同时存在、内层重复 model 等模糊结构。不改变公共 Gemini API 时代的平面 JSON 解析。

独立本地代理端到端 fixture 验证旧 Google 签名并行批次在人工 4K 预算内折叠 all-or-none，完整保留外层/内层 metadata、签名和受保护 sibling；嵌套 response.usageMetadata 正确实测 300输入/25输出；同模型 checkpoint 19入/8出不覆盖 main meter。另验证未知显式 tool id 不回退 name、id/name冲突阻断批次、response-side thoughtSignature 保护整个批次，无ID按 name 顺序及混合显式ID已答项仍正确匹配；不将受保护 unit 交给 finalize。修复后尚未再次调用真实模型，协议级 mock 验证并非真实模型性能或折叠验证。


## 修复后真实 AGY ACP + 本地 Cloud Code mock

当前主工作区有用户并行进行的频道提示词修改，故修复后测试使用独立 git archive 源码快照（v2.6.61 原始 Hub 模板 + 本轮已核验 contextengine / ACP / 生产 Hub fixture 改动；未复制并发频道模板修改）。AGY 安装 binary、真实 MCP、CodeBay 测试入口均正常；最新 fold.go、Google Cloud Code 测试及 native AGY 用例与主工作区文件一致。没有再次发送真实模型任务；合成原生 catalog 与 Google native response envelope 均由 localhost mock 返回，所有外部代理流量阻断（实际拒绝1条外部 CONNECT），无外部模型请求。

| 模式/上游 | ready | prompt准备 | 首ACP事件/首可见文本 | 完整回复 | 总耗时 | ACP上下文 | 内置实际窗口 | 代理测量 |
|---|---:|---:|---:|---:|---:|---|---:|---|
| ON / 本地 mock | 561ms | 17ms | 17ms / 17ms | 47ms | 608ms | 47 / 1,048,576 | 1,048,576 | 实测42入+5出（模拟上游用量） |

实际 native ACP 生成一个 main agent 和一个 checkpoint 请求，生产 Hub 原始 prompt 在 Google nested contents 中逐字一致，回复验收码精准通过。修后 engine health=ok、reason为空、fold0（低占用本来无需折叠），checkpoint 的模拟独立计量未覆盖主回合。上述时间只代表本机 mock，不能与真实 Neon 推理耗时比较。真实修前该协议 window0 / unsupported_request；本机原生 ACP mock 修后 window1,048,576 / health ok，加上独立内置引擎 4K 历史折叠测试形成协议修复闭环；修后真实长会话和真实上游仍未再次验证。

对应 opt-in 测试：`internal/acpservice/live_native_agy_acp_test.go`（默认离线跳过；只有明确真实发送 flag 才会发送实际原生任务，本地 mock flag 始终使用本地模拟服务）。历史命名的 CODEBAY_MAGPIE_MCP_EXE 仅指定真实 CodeBay headless 二进制路径，并非 Magpie provider 或鉴权。原生 parser 离线回归：`internal/contextengine/google_cloudcode_test.go`。相关 contextengine 全包离线测试通过，Google/SystemScope race、go vet 和 git diff --check 均通过。
