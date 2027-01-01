# AGY（Antigravity）ACP 与内置上下文引擎实测

日期：2027-01-01，本机 AGY 1.6.7 / Magpie 0.1.7888。使用独立 HOME、工作目录、会话、内置引擎数据库和实际 CodeBay headless 的 channel/context MCP；未访问或修改用户现有会话与配置。模型固定为 Magpie 的 DeepSeek V4.1 Flash，未回退原生 Gemini。测试提示词与回答均为合成标记。

## 1. ACP 入口和路由

Magpie 原生 AGY CLI 配置写入 customModelsConfig，并配置 GOOGLE_GEMINI_BASE_URL 和 Gemini API key。然而 AGY ACP 1.6.7 在隔离 HOME 中不识别该 custom model；启动虽然成功却返回默认 Gemini 模型，故禁止发送提示词。启用 AGY 原生 gateway 环境（AGY_LLM_GATEWAY_URL、AGY_LLM_GATEWAY_API_KEY、AGY_LLM_GATEWAY_MODELS）后，ACP 返回唯一的指定 DeepSeek wire model，已确认 channel MCP 能力读取。该模式不展示 thought_level 配置。

两个独立 localhost mock origin 证明实际模型请求使用 GOOGLE_GEMINI_BASE_URL，而非 AGY_LLM_GATEWAY_URL；请求为 Google streamGenerateContent。原有 CodeBay Antigravity 启动只包裹 CLOUD_CODE_URL，因此该请求可绕过内置引擎。修复为仅额外绑定明确配置的 GOOGLE_GEMINI_BASE_URL（Google 协议）及 AGY_LLM_GATEWAY_URL（auto，按请求路径识别），保留原有 CLOUD_CODE_URL、认证和授权边界。

## 2. 实际 AGY ACP + 双 MCP + 本地 mock

固定同模型、同合成提示、新会话分别开关引擎。模拟上游真实 Google SSE 格式和固定 usageMetadata 42 输入 + 5 输出。每轮均实际发生 2 个 Google 请求，gateway mock 0 次；未请求真实外网模型。首字为服务端首次非空可见 ACP 文本，非桌面渲染。

| 模式 | session ready | prompt→首字 | prompt→完整回复 | 启动→完整回复 | 回答标记 | ACP上下文 | 内置代理计量 |
| --- | ---: | ---: | ---: | ---: | --- | --- | --- |
| OFF | 139ms | 9ms | 36ms | 176ms | 正确 | 47 / 32,768 | 无 |
| ON | 141ms | 10ms | 36ms | 178ms | 正确 | 47 / 32,768 | 实测42 + 5，窗口32,768 |

ON 内置实际模型窗口和 ACP 一致为 32,768；Magpie 普通 CLI 所生成的 customModelsConfig 声称 1M，但 ACP 的 gateway 模式报告 32,768，不能把 1M 当已证实的 ACP 容量。没有真实长历史/实际模型折叠效果验证。mock 不代表真实模型延时，样本各一也不能做统计推广。

## 3. 真实 Magpie 网关（引擎关闭）

2027-01-01 08:59:29–09:00:03 本地时区：新会话 ready 139ms，prompt准备/发送 16ms，首次可见 **错误** 33,843ms，完整回合 33,871ms，总耗时 34,010ms，期望合成标记未出现、ACP used=0。Magpie 现有 gateway 计量显示指定 DeepSeek Google streamGenerateContent 同一时间段 18 条失败/取消记录：16 条 HTTP500、2 条499取消，upstream_status 全500、计量 in/out 全0，错误类别 new_api_error，其中脱敏短语为“not implemented”。这18条不是18次成功模型调用，更不是内置引擎耗时；可见错误时间不是模型首字。按失败即停止的测试原则，未继续真实 ON。

尝试 AGY 原生 gateway wire protocol=openai，真实 ACP + mock 仍发 Google streamGenerateContent（2次），未发 OpenAI gateway 请求。移除 Gemini API key 后认证阶段失败，无 HTTP 请求。隔离 initialize 分别以 gateway auth flag 1/true 验证，ACP 仅列出 Google OAuth、Gemini API key、Vertex 认证，并不提供自定义 gateway 认证方法。当前安装版本没有验证成功的同模型 OpenAI ACP 路径。没有运行转译服务或使用其它模型。真实 Magpie API 路由未支持的阻塞仍在，不能宣称真实 AGY 开关性能比较已通过。

## 4. 可重复验证

`internal/contextlaunch/agy_gateway_test.go`：3个独立 route binding 和认证保持。
`internal/acpservice/live_magpie_agy_acp_test.go`：默认跳过；opt-in 时依赖真实本机 AGY 和独立编译的 headless CodeBay。mock 测试不需要真实网关或凭据。示例（设置 MCP_EXE 为独立 headless binary 路径）：

```sh
CODEBAY_LIVE_MAGPIE_AGY_ACP=1 CODEBAY_MAGPIE_AGY_LOCAL_MOCK=1 \
 CODEBAY_MAGPIE_MCP_EXE="$MCP_EXE" \
 go test ./internal/acpservice -run '^TestLiveMagpieAGYACP$' -v -count=1
```

添加 CODEBAY_MAGPIE_AGY_DIRECT=1 对照关闭引擎；CODEBAY_MAGPIE_AGY_NATIVE_CONFIG=1 只核验原生 AGY CLI custom model 未被 ACP 识别（不发提示）。真实模式需明确设置经授权的网关密钥、模型；由于供方已返回未实现，当前不应重复真实失败试验。

## 5. 生产原始频道上下文（用户追加的回归重点）

另用 `internal/testfixture/channelcontext` 真正的生产 Hub/Driver 构造冷/暖 `TurnRequest.Prompt`：合成角色、同事发言、任务、只读权限和验收原话，不修改生产模板、不替换为短 prompt。cold 给 AGY 的完整原始文本约 3,162 字符，warm 差量约 625 字符；实际冷回显写回 Hub 完成真实任务，再由 Hub 生成 warm prompt，使用相同 ACP session。Hub 的 MCP handler 接真实 tool discovery 与频道合成数据，read-only hard/turn policies 与生产 driver 一致。独立 AGY ACP + 本地 Google SSE mock，无实际模型费用。

| 模式 | 新会话 ready | 冷轮 ACP 首字 / 完整回复 | 暖轮 ACP 首字 / 完整回复 | 原始 prompt / 回显 | 最大 HTTP body |
| --- | ---: | ---: | ---: | --- | ---: |
| OFF | 143ms | 12ms / 41ms | 10ms / 38ms | 冷暖精确 | 53,196B |
| ON | 139ms | 12ms / 39ms | 10ms / 34ms | 冷暖精确 | 53,286B |

通过解析实际 Google wire contents 验证整段原始 Hub 冷/暖 prompt 都在实际请求中逐字保留，而不是仅检查短 marker。冷暖响应的合成验收码均完全正确且不同，暖轮保留历史（最大3条 contents），每组3个 Gemini mock 请求、custom gateway mock 0 次。两组实际 ACP model 始终为指定 DeepSeek，ACP model window 都为 32,768；ON 两轮 proxy 42输入+5输出实测（mock固定用量），内置实际 window=32,768，折叠0。AGY 实际 schema 表现为通用 `call_mcp_tool` 加 systemInstruction 中的 server/tool catalog，而非逐个直接 function declaration；OFF 频道 schema 正常、恢复 schema 不存在；ON 频道和 context recovery schema 均确实被模型请求携带。最大 body 差90B是这次实际 mock 请求字节差，不是 token 计费差或长期资源成本结论。

另一个独立的 signed tool 协议回归（不是上述原始 prompt，以免违背其不调用工具约束）：实际 AGY ACP 的 mock 上游发出带合成 base64 thoughtSignature 的 Google functionCall，使用 AGY 通用 MCP dispatcher（ServerName、ToolName、Arguments）调用一次合成只读 member_list；实际下一次请求完整保留签名与工具结果，最终合成验收码正确。ON ready139ms、first ACP event11ms、first visible16ms、完整回复43ms、代理计量42+5、实际 engine 32K。Google 原始请求级的 `TestGoogleSignedBatchAllOrNoneEndToEnd` 和 `TestGoogleParserSignedStructuredAndOrder` 另验证结构化兄弟项不可部分折叠、签名和顺序必须保留、可折叠旧文本批次按同一规则完整折叠、计量正常。真实 AGY 长 MCP 历史尝试中六批调用均到达，但长结果标记没有出现在最终 wire、最大 body 48KiB、fold0，尚未证明原因和实际 ACP 长历史恢复；目前长折叠和恢复仅有内置引擎协议层 fixture 的验证，不能冒充真实 AGY 长历史成功。

可重复的 production-prompt mock 和 signed tool mock：

```sh
CODEBAY_LIVE_MAGPIE_AGY_ACP=1 CODEBAY_MAGPIE_AGY_LOCAL_MOCK=1 \
 CODEBAY_MAGPIE_AGY_ORIGINAL=1 CODEBAY_MAGPIE_MCP_EXE="$MCP_EXE" \
 go test ./internal/acpservice -run '^TestLiveMagpieAGYOriginalContextACP$' -v -count=1
CODEBAY_LIVE_MAGPIE_AGY_ACP=1 CODEBAY_MAGPIE_AGY_LOCAL_MOCK=1 \
 CODEBAY_MAGPIE_AGY_SIGNED=1 CODEBAY_MAGPIE_MCP_EXE="$MCP_EXE" \
 go test ./internal/acpservice -run '^TestLiveMagpieAGYSignedToolACP$' -v -count=1
```

添加 CODEBAY_MAGPIE_AGY_DIRECT=1 做 OFF mock 对照。所有真实 AGY gateway 请求的失败/取消均已结束，没有追加重试。
