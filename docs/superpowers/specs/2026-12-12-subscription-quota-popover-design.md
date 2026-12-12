# 主流订阅与自定义额度消耗查看功能设计规格

日期：2026-12-12

## 1. 目标与范围

在 Activity Rail 底部（外观切换与设置按钮上方）提供一键查看主流 AI 订阅消耗与自定义中转站额度的左下角精致浮层卡片：

- **内置 4 大订阅/消耗渠道**：Claude（Claude Code 订阅）、Codex（OpenAI ChatGPT/Codex 订阅）、Antigravity（`agy`）、OpenCode（本地 SQLite 消耗统计 + 可选云端凭据）。
- **自定义中转站（New-API / One-API 等）**：支持添加、编辑、删除、测试连接多个自定义站点；内置「New-API 系统令牌（`/api/user/self`）」与「API Key 余额（`/api/usage/token` 回退 `/v1/dashboard/billing/*`）」两种接入模式，支持自定义换算倍率与货币符号。
- **本地 + SSH 远程双作用域**：同一份纯 Go 核心包 `internal/quota`，本地项目由客户端直调（macOS Keychain 授权最自然），远程项目经已有 SSH daemon 隧道调用 `quota.snapshot` / `quota.test` RPC，在远端服务器直接读取远端凭据、`opencode.db`、执行 `agy usage --json` 或访问内网 New-API。

---

## 2. 核心架构（`internal/quota`）

### 2.1 统一数据模型（`internal/quota/types.go`）

- `Status`：`ok`、`not_configured`、`rate_limited`、`error`
- `QuotaWindow`：名称（如 `5h` / `7d` / 模型组名）、`UsedPercent`（0–100）、`ResetAt`（Unix 秒，可选）、`ResetText`（格式化倒计时）
- `BalanceInfo`：`Remaining`、`Used`、`Total`、`Currency`（`$` / `¥`）、`Unlimited`、`RequestCount`、`Group`
- `TokenSummary`：`Period`（`today` / `7d` / `30d`）、`InputTokens`、`OutputTokens`、`CacheReadTokens`、`TotalCostUSD`、`TopModels []ModelUsage`
- `ProviderSnapshot`：`ID`、`Kind`（`claude` / `codex` / `agy` / `opencode` / `newapi` / `apikey`）、`Name`、`Plan`、`Status`、`Error`、`Stale`（429/网络降级时沿用缓存）、`UpdatedAt`、`Windows []QuotaWindow`、`Balance *BalanceInfo`、`Tokens map[string]TokenSummary`、`LoginHint`、`CustomID`、`Host`
- `CustomSource`：`ID`、`Name`、`Protocol`（`newapi_user` | `api_key`）、`BaseURL`、`UserID`、`QuotaPerUnit`（默认 `500000`）、`Currency`（默认 `$`）、`RemoteHost`（空为本机，非空为经由该 SSH 主机查询）

### 2.2 凭据与持久化安全（`internal/quota/store.go`）
- 元数据存 `paths.DataDir()/quota-sources.json`；
- 敏感令牌（System Access Token / API Key）单独存 `0600` 权限的 `paths.DataDir()/quota-secrets.json`（与 `internal/ai/keystore.go` 同模式，绝不写入 `settings.json`）。

### 2.3 五大渠道抓取策略
1. **Claude (`claude.go`)**：
   - 优先 macOS Keychain `security find-generic-password -s "Claude Code-credentials" -w`，其次 `~/.claude/.credentials.json`；
   - `GET https://api.anthropic.com/api/oauth/usage`（Header：`Authorization: Bearer <accessToken>`、`anthropic-beta: oauth-2025-04-20`）；
   - 解析 `five_hour`、`seven_day`（以及 `seven_day_opus` / `seven_day_sonnet` 如存在）、`extra_usage`；
   - 识别 HTTP 429 并标记 `StatusRateLimited`（上层保留上次成功快照）。
2. **Codex (`codex.go`)**：
   - 读取 `~/.codex/auth.json` 中的 `tokens.access_token` 与 `tokens.account_id`；
   - `GET https://chatgpt.com/backend-api/wham/usage`（携带 `Authorization: Bearer` 与 `ChatGPT-Account-Id`）；
   - 解析 `plan_type`、`rate_limit.primary_window`、`rate_limit.secondary_window`、`credits`。
3. **Antigravity (`agy.go`)**：
   - 使用 `launch.Machine{}.Resolver().Resolve("agy")` 查找二进制，执行 `agy usage --json`（8 秒超时）；
   - 容错解析 JSON 输出（兼容顶层对象/数组/models/buckets/quotas 等常见结构与 ANSI 过滤）；若未安装或未登录，返回 `StatusNotConfigured` + `agy login` 提示。
4. **OpenCode (`opencode.go`)**：
   - 复用 `internal/agentsqlite.OpenReadOnly` 读取 `~/.local/share/opencode/opencode.db`（尊重 `XDG_DATA_HOME`）；
   - 同时兼容 v2（`session_message`）与 v1（`message`）表结构，按 `today`（近 24h）、`7d`、`30d` 聚合输入/输出/缓存 Token、总费用与 Top 模型分布。
5. **自定义 New-API / API Key (`newapi.go`)**：
   - `newapi_user`：`GET <base>/api/user/self`（`Authorization: Bearer <token>` + `New-Api-User: <userID>`），按 `QuotaPerUnit` 换算剩余/已用/总额，并展示 `request_count` 与 `group`。
   - `api_key`：优先 `GET <base>/api/usage/token`，若非 200 或无有效数据则自动回退 `GET <base>/v1/dashboard/billing/subscription` + `GET <base>/v1/dashboard/billing/usage?start_date=...&end_date=...`。

### 2.4 并发调度与缓存（`service.go`）
- 单渠道独立 `8s` 超时并发执行，互不阻塞；
- 默认 3 分钟缓存 TTL + 5 秒手动刷新防抖；
- 429 / 临时失败时若存在历史成功快照，保留旧数据并标记 `Stale: true` + 轻提示。

---

## 3. Daemon RPC 扩展（支持 SSH 远程主机）

- `internal/protocol/methods.go` 新增：
  - `MethodQuotaSnapshot = "quota.snapshot"`
  - `MethodQuotaTest = "quota.test"`
- `internal/daemoncmd/run.go` 注册对应 handler，复用 `internal/quota.Service`：
  - 接收客户端传来的该主机关联自定义来源（含临时令牌用于本次请求，远端不落盘客户端密钥）；
  - 返回该远端主机上的内置 4 渠道 + 自定义源快照。
- `remoteRequiredMethods` / `localRequiredMethods` 同步纳入 `quota.snapshot`，确保旧远端 daemon 自动升级。

---

## 4. UI 与交互设计（`internal/app/quota_ui.go`）

- **Activity Rail 入口**：位于底部「外观切换」上方，使用新增极简线性 `assets/uiicons/gauge.svg`（`36×36`）；任意已连接订阅窗口利用率 ≥ 85% 亮 `6×6` 琥珀点，≥ 95% 亮珊瑚红点。
- **左下角浮层卡片**：`Left: activityRailWidth + 10`, `Bottom: 14`，宽 `420`，最大高 `560`，圆角 `16px`，点外部或 `Esc` 关闭。
- **单浮层双视图**：
  - **总览视图**：顶栏（标题 + 更新时间 + 仅当有远程项目时显示的 `本机 | <远端>` 作用域胶囊 + 刷新 + `+ 添加`）→ 内置订阅卡片（品牌色图标、套餐胶囊、双窗口语义色进度条 + 重置倒计时、OpenCode `今日/7天/30天` 切换）→ 自定义 New-API 卡片（大号剩余余额 + 进度条 + 悬停编辑/删除）→ 底部未登录/未配置渠道紧凑降噪芯片。
  - **添加/编辑自定义源视图**：名称、协议切换（`New-API 系统令牌` / `API Key 余额`）、Base URL、令牌（密码框）、User ID、换算倍率、货币符号、`经由远端主机` 选择（有远程项目时显示）、「测试连接」即时回显 + 「保存」。
