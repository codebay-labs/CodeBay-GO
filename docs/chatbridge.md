# 手机扫码配对与 ChatBridge（daemon 内置）

手机扫码配对已经并入 CodeBay Go 主 App 与本机后台 daemon。`internal/chatbridge` 作为 daemon 内部库运行，在本机回环 Unix socket 上调用 CodeBay Go daemon 的 `channels.*` RPC，把**已有群聊、群内话题与一对一私聊**的阅读与发言能力转换成固定 `/v1` JSON 接口，供 Android（Kotlin）客户端经局域网、Tailscale 或中继使用。仓库不再构建或分发独立的 `chatbridge` 可执行程序，也不提供独立配对窗口、静态令牌或手动输入地址、令牌的入口。

## 使用方式（主 App）

- 在左侧栏点击手机配对图标，打开与“后台服务”同款的侧栏浮动面板。选择 Tailscale、中继或局域网。面板按选择生成二维码和配对链接，远程模式也保留局域网候选。切换模式不重置有效期。
- 面板按设置中的监听端口（默认 `8787`，范围 `1–65535`）通过本地 IPC 调用 `chat.pair.start`。daemon 优先使用本机 `tailscale status --json` 校验得到的 Tailscale IPv4；未安装、未运行或暂时不可用时，只要已配置并连接中继或已开启局域网，仍可启动配对服务并生成包含可用线路的二维码（`endpoint` 为空）；无需输入地址、端口或令牌。
- 面板只在内存中展示 daemon 返回的二维码载荷、剩余有效期、服务状态、过期/已配对状态和已配对设备数。刷新调用 `chat.pair.refresh`，立即废止旧码并生成新码；没有可用线路时刷新失败并提示。一键配对码与已签发设备授权由三条线路共享。
- 关闭面板时撤销未使用的二维码，已有配对设备时保留监听。退出桌面应用才会停止已有设备的监听。
- 本机后台服务启动或窗口重新连接时，按已保存的地址和端口恢复监听，不生成配对码；已配对的中继或局域网独立设备会在原地址或线路重连后恢复，不自动签发新二维码。Tailscale 暂未就绪时每 15 秒重试。
- 仅本机 App 管理的本机 daemon 可以提供配对服务。远端 SSH daemon、stdio daemon 和独立 headless `codebay daemon` 不启动 Tailscale HTTP listener；对这些 daemon 调用控制 RPC 会返回错误或空快照。
- 即使本机 daemon 启用了可选的本地回环 TCP（`CODEBAY_RPC_ADDR`）或 WebSocket（`CODEBAY_WS_ADDR`）监听，它们也不能调用配对 RPC 或读取二维码载荷；即使已通过普通 IPC 认证，服务端也会在分派前拒绝。其他 RPC 与 Unix 本地 IPC 不受影响。
- 扫码后手机进入“消息”首页，合并展示群聊、私聊、话题与最近消息预览；同一会话内断线自动重连继续使用会话令牌；手机端以 Android Keystore AES-GCM 加密保存会话，应用重开后自动恢复并重连，取消配对、退出连接或更换监听地址后需要重新扫码。

## 安全边界

### 网络

- Tailscale 监听地址必须是本机 Tailscale IPv4 字面量与端口的组合，位于 `100.64.0.0/10` 内，例如 `100.100.1.2:8787`。daemon 拒绝 `0.0.0.0`、`::`、`127.0.0.1`、`localhost`、IPv6、非 Tailscale 地址和缺少端口的写法。无 Tailscale 的独立模式只开启局域网 TLS 与/或中继隧道，不监听 Tailscale 地址，首次在桌面打开配对面板时默认开启局域网 TLS 并保留后续手动关闭的选择，不会自动安装或启动 Tailscale 或中继服务器；Tailscale 来源请求在未启用 Tailscale 时返回 `403`。
- 启动监听前会读取本机 `tailscale status --json`，确认 Tailscale 处于 `Running` 且目标地址确实是本机 Tailscale 节点的 IPv4 地址；CLI 缺失、未运行、状态超时、输出异常或地址不符时启动失败，**不会降级为仅检查网段或监听通配地址**。
- 每个请求的远端来源必须同时在 `100.64.0.0/10` 内，并且能在同一份本机 Tailscale 状态中匹配为本机 Tailscale IPv4 或在线（`Online=true`）的对端节点 IPv4；同网段的非 Tailscale 地址、离线对端、查不到的对端一律返回 `403`，且不会访问桌面 IPC。不信任 `X-Forwarded-For` 等转发头，也不接受代理降级。
- Tailscale 状态读取默认超时 3 秒；读取失败或超时返回 `503`，不继续处理请求。错误响应和日志不包含 Tailscale 节点名、主机名、账号或完整状态内容。
- 拒绝代理形式的绝对请求 URI，所有响应都不做重定向。
- 手机端直接连接 `http://<桌面 Tailscale IPv4>:<端口>`，禁用系统/环境代理并禁用 HTTP 重定向；daemon 不终止 TLS，依赖 Tailscale 隧道的加密与身份隔离。
- 局域网连接由手机固定校验桌面端自签证书的 SPKI SHA-256 指纹（TLS 1.2+）；中继连接外层为 HTTPS/WSS（系统证书校验），内层在手机与桌面 daemon 之间直接运行标准 TLS 1.3 并由手机固定校验同一桌面证书指纹。中继只能转发双向不透明加密字节流，无法读取 `/v1` 路径、请求头、鉴权令牌、配对码、消息或附件；旧版明文 `/r/<target>/v1/...` 路径与旧协议注册会被拒绝（`426` / `upgrade_required`），客户端不得回退到明文或旧 HTTP 旁路。直连与局域网路径不回退到中继明文。

### 鉴权与令牌

- 所有 `/v1/*` 请求都必须携带 `Authorization: Bearer <credential>`（恰好一个请求头）；错误响应不会回显凭据、二维码内容、上游错误文本或节点身份；daemon 日志不记录配对载荷、配对码或会话令牌。
- **配对码**：32 字节 `crypto/rand` 随机数经 `base64.RawURLEncoding` 无填充编码的 43 字符，只用于 `POST /v1/pair`，有效期 120 秒，一次核销即失效。配对码不能访问任何群聊路由。
- **会话令牌**：配对成功后签发的 32 字节随机数小写十六进制文本（64 字符），本机后台在应用数据目录的 `phone-pairing.json` 中只保存令牌的 SHA-256 摘要、监听端点和设备信息，手机侧以 Android Keystore AES-GCM 加密后保存在应用私有存储，明文只存在于进程内存；后台重启后可恢复授权；默认最多保留 8 个已配对设备，超过上限时淘汰最早签发的会话；会话令牌不能用于 `/v1/pair` 换取新码。重新配对轮换期间，服务端可同时保留旧会话令牌（active）与新签发的待定令牌（pending），持久化文件只保存两者的 SHA-256 摘要；待定令牌首次通过鉴权或作为重配凭证时原子提交替换旧令牌并删除旧摘要，提交持久化失败返回 `500` 且保留旧令牌与待定状态，旧令牌不会在签发响应阶段被提前撤销。
- 主 App 不提供静态令牌配置或管理命令；内部库保留的静态令牌认证路径不通过 App 暴露，且静态令牌和会话令牌都不能兑换配对码。
- 用户主动点击“复制配对链接”时，桌面将当前二维码 JSON 用无填充 Base64URL 编码，放在 `codebay://pair#` 后写入剪贴板。链接等同一次性配对凭据，禁止写入日志、普通文件、仓库或交付回报；禁止在线生成二维码。daemon 只通过本地 IPC 把当前有效二维码载荷返回给主 App 内存展示；手机端一次性配对码只保存在进程内存中，不落盘，会话令牌仅以 Android Keystore AES-GCM 密文保存在应用私有存储。

### 扫码配对契约（A2）

- 手机端扫描的二维码内容是 UTF-8 纯 JSON（最长 512 字节）。只有 Tailscale 一条可用线路时使用 `v:1`（固定四个字段）；只有中继一条线路时使用 `v:2`；仅局域网或多条线路使用 `v:3`，严格包含 `type`、`v`、`code`、`fingerprint`、`routes` 五个字段，`routes` 仅允许 `t`（Tailscale）、`r`（中继）、`l`（局域网地址数组，最多 8 个、去重排序）：

```json
{"type":"codebay.chat.pair","v":3,"code":"<43 字符一次性码>","fingerprint":"<64 位小写 hex>","routes":{"t":"100.64.0.1:8787","r":"https://relay.example.com/r/<电脑编号>","l":["192.168.1.20:9443"]}}
```

  Tailscale 直连使用 `v:1`，固定四个字段：

```json
{"type":"codebay.chat.pair","v":1,"endpoint":"100.64.0.1:8787","code":"<43 字符一次性码>"}
```

  中继连接使用 `v:2`，固定五个字段，`endpoint` 为 `https://<relay-host>/r/<电脑编号>`，`fingerprint` 为桌面证书 64 位小写十六进制 SPKI SHA-256 指纹：

```json
{"type":"codebay.chat.pair","v":2,"endpoint":"https://relay.example.com/r/<电脑编号>","code":"<43 字符一次性码>","fingerprint":"<64 位小写 hex>"}
```

- `v:1` 的 `endpoint` 必须是 `100.64.0.0/10` 内的 Tailscale IPv4 与端口且不得携带指纹；`v:2` 的 `endpoint` 必须是中继地址且必须携带指纹；`v:3` 的 `t` 必须是 Tailscale 地址、`r` 必须是合法中继地址、`l` 仅接受私有/链路本地 IPv4 与端口（排除 `100.64.0.0/10`、回环、公网和 IPv6），且必须携带 64 位小写十六进制证书指纹；`type`、`v`、字段集合、长度、`code` 编码与指纹格式均严格校验。粘贴链接后按相同规则校验，指纹随链接传递。
- 手机扫码或粘贴后优先探测局域网，再尝试所选远程线路：先用不带鉴权、不消耗配对码的只读请求（如 `/v1/direct`）确认可达，再向选中的线路发送一次配对请求。探测或配对遇到连接拒绝/不可达会尝试下一条候选；配对请求发出后若连接中断、结果不明，不会在其他线路重放，由手机提示结果未确认并保留旧授权，用户可在桌面刷新后重试。链接与局域网密码配对同样先只读探测，写入不自动重试。旧版保存的中继配对缺少或损坏指纹时禁止连接并要求重新配对。三条线路共享同一一次性码和同一设备授权记录，手机切换线路或重新扫码不会产生重复设备；`v:1`/`v:2` 旧二维码继续有效。
- 配对成功后，手机进入“消息”首页（群聊/私聊/话题）；同一会话内断线自动重连继续使用该会话令牌；应用重开会从加密存储恢复并自动重连，退出连接、取消配对或更换监听地址后需要重新扫码。手机加密保存新令牌后发起第一次鉴权请求或再次出示该令牌时会提交服务端轮换；保存失败或配对响应丢失时手机保留旧令牌，可重试或继续使用旧授权，服务端重启后仍可完成待定令牌的提交。

### 平台支持边界

- 首版在 macOS 上开发与构建（`darwin-arm64`），真实 Tailscale 网络仍需集成验收。
- Linux 复用相同 Unix 逻辑，但首版未做实机验证；需要按本说明重新核验 Tailscale CLI、Unix socket 和权限行为。
- 首版**不支持**将 Windows 作为配对服务端，不应在 Windows 上启用。
- 本机必须安装可用的 Tailscale CLI（从 `PATH` 查找 `tailscale`），且 `tailscale status --json` 能正常返回运行中节点；daemon 不会自动启动 Tailscale，也不提供关闭节点/对端核验的选项。

### 本地 IPC

- daemon 与主 App 使用同一份数据目录下的 `daemon.sock`；配对服务不额外监听 Web 端口。
- 群聊桥接只调用以下白名单 RPC，并只发送白名单参数：
  - `channels.list`：`{"mobile":true}`
  - `channels.previews`：`{}`（仅 `/v1/inbox` 使用）
  - `channels.get`：`{"id":"<group_id 或 dm_id>"}`
  - `channels.topic.create`：`{"channel_id":"<group_id>","title":"<title>"}`（仅群聊，私聊返回 `403`）
  - `channels.messages.page`：`{"topic_id":"<topic_id>","anchor":<before-1 或 int64 最大值>,"mobile":true,"forward":false,"limit":50}`；续传文本片段时发送 `{"topic_id":"<topic_id>","mobile":true,"part":"<part>"}`
  - `channels.open_dm`：`{"group_id":"<group_id>","member_id":"<member_id>"}`（仅 `/v1/dm` 使用）
  - `channels.send`：`{"channel_id":"<group_id 或 dm_id>","topic_id":"<topic_id>","text":"<text>"}`；带引用/图片时另附白名单字段 `reply_to` 与 `images`（`mimeType`/`data`）
- 写入（发送消息、新建话题、打开私聊）只调用一次，不自动重试；失败时由手机端保留草稿并提示用户。
- 私聊只能由桌面端按群组与成员 ID 解析已启用成员并复用或创建，手机不能提交工作目录、模型、策略或提示词。

### 数据过滤

桥接端独立解码桌面 RPC 结果，只保留固定 DTO 字段，不透传 `work_dir`、`session_id`、`persona`、`policies`、原始 `context`/`tools`/`images` 对象、`error` 等任何内部或敏感字段。手机端展示所需的工具摘要、图片缩略图、上下文用量、耗时、提及、引用和派发状态经过重新投影与体积裁剪后再输出。

| 桌面字段 | `/v1` 输出 |
|---|---|
| 频道 | `avatar`、`id`、`kind`（`dm` 或 `group`）、`pinned`、`name`、`members`、`topics`（仅话题接口） |
| 成员 | `profile_id`、`avatar`、`id`、`handle`、`name`、`remote`、`agent_kind`、`model`（递归去掉 JSON 引号/数组包装，多个模型用 ` / ` 连接） |
| 话题 | `id`、`title`、`kind`（`general`/`feature`/`bug`/`investigate`）、`status`（`open`/`resolved`）、`is_main`、`parent_msg_id`、`done_means`、`verify_state`（仅白名单 `running`/`pass`/`fail`/`error`）；不透传 `verify` 详情、命令、输出、远程主机或工作目录 |
| 头像 | 仅内置键 `portrait:1..16`、`group:1..16`、`text:solid:0..6`、`text:ring:0..6`，或 `photo:` 前缀的 160×160 JPEG（解码后不超过 128 KiB）；其他值丢弃为空字符串 |
| `sender_type` | `kind`：`user`、`member` 保持；`external` 及其他值映射为 `system` |
| `status` | `streaming`/`running`→`running`；`error`/`failed`→`failed`；`cancelled`/`canceled`→`canceled`；`done`/空/未知→`done` |
| `sender_name` / `sender_handle` / `sender_id` / `sender_remote` | `sender` 取非空 `sender_name` 否则 `sender_handle`；另输出 `sender_id`、`sender_remote` |
| 消息元数据 | `id`、`text`、`created_at`（桌面时间转 Unix 毫秒，零值省略）；另输出 `tool_names` 与 `tools`（最多 20 个：`name`、`kind`、`status`、`detail`、`command`、`output`、`phase_idx`、`phase`、`started_ms`、`ended_ms`、`saved_tokens`，命令/详情/输出分别裁剪到 4/2/8 KiB）、`images`（最多 4 张，`mime_type`+`data`，移动端投影压到 1024 长边 JPEG 并限制总预算）、`mentions`、`trigger_id`、`duration_ms`、`work_action`、`dispatch_mode`、`hop`、`context`（仅数值用量字段：`used`、`size`、`proxy_input`、`proxy_output`、`compact`、`after_used`、`after_size`、`managed`） |
| 最新预览 | `/v1/inbox` 的 `previews[topic_id]` 仅含 `id`、`text`（桌面数据库截取最新可见消息前 120 字符）、`created_at` |

当前状态映射用于手机端展示：`running` 可在前台轮询时更新为最终状态，`failed`/`canceled` 为终态。

## daemon 配对 RPC

最小控制接口注册在本机 daemon 的本地 IPC 上，供主 App 面板调用：

| 方法 | 参数 | 行为 |
|---|---|---|
| `chat.pair.resume` | `{}` | 异步恢复已有设备的监听，不生成二维码，返回空对象 |
| `chat.pair.start` | `{"port":8787}`（可省略，默认 8787；显式端口必须是 1–65535 整数） | 启动或确认当前配对服务，返回快照。同一端口运行中幂等；同端口已过期/已配对会生成新码；切换端口会停止旧服务并用新端口重启（旧会话令牌失效）；Tailscale 校验或监听失败不留下活动状态与旧码。 |
| `chat.pair.snapshot` | `{}` | 返回当前快照；未启动或非本机 daemon 返回空快照；不产生错误。 |
| `chat.pair.refresh` | `{}` | 仅在服务运行中可用，废止旧码并生成新码，返回活动快照。 |
| `chat.pair.stop` | `{}` | 撤销未使用码并关闭 HTTP listener，保持幂等；返回停止快照。 |
| `chat.pair.scopes.get` | `{"device_id":"<已配对设备 ID>"}` | 返回设备的当前 Scope 与 `scope_rev`；设备不存在返回 `not_found`。 |
| `chat.pair.scopes.set` | `{"device_id":"<已配对设备 ID>","scopes":["chat:read",...]}` | 规范化排序去重并原子递增 `scope_rev` 后持久化；成功后断开该设备存量连接并广播 `auth.scope_revoked`。拒绝 `local-admin` 与未知 Scope（`invalid_params`）。 |

除恢复请求外，成功结果直接是快照对象：

```json
{"state":"active","running":true,"endpoint":"100.64.0.1:8787","payload":"<二维码 JSON>","expires_at":"2026-01-01T00:00:00Z","remaining_ms":119000,"paired_devices":0}
```

- `state` 为 `empty`、`active`、`expired` 或 `paired`。
- 仅在 `running=true` 时返回 `endpoint`；仅 `state=active` 时返回 `payload`、`expires_at`、`remaining_ms`。
- 已停止时仍可显示已配对设备。未配对且未启动或非本机 daemon 的快照只包含 `{"state":"empty","running":false,"endpoint":"","paired_devices":0}`，省略活动字段。
- `paired_devices` 是 当前有效会话的数量。`stop` 只关闭 listener 并撤销未使用码，不注销已配对会话；在同一端点重新启动后已有手机会话可继续重连；后台重启后保留授权。
- 非本机 daemon（远端 SSH、stdio、独立 headless `codebay daemon`）的 `start`/`refresh`/`stop` 返回 `invalid_request`，`snapshot` 返回空快照；错误信息经过脱敏，不包含配对码、载荷、令牌或节点身份。
- 只有 Unix 本地 IPC 可以控制配对或读取二维码。可选的回环 TCP 和 WebSocket 监听复用同一 handler 时，会在分派前明确拒绝 `chat.pair.resume`、`chat.pair.unpair`、`chat.pair.start`、`chat.pair.snapshot`、`chat.pair.refresh`、`chat.pair.stop`，统一返回 `invalid_request`，不启动/停止 listener、不返回载荷，也不改变已有配对状态；即使这些连接已通过普通认证也一样。其他 RPC 保持原行为。
- HTTP 监听异常退出（`Serve` 返回错误）时，daemon 按该监听实例撤销未使用配对码、关闭 listener 并清除运行状态；随后快照为 `empty`、`running=false`，`refresh` 返回 `invalid_request`，旧码不能再核销。清理只作用于对应实例，迟到的旧实例清理不会撤销新启动实例的码或状态，且 `stop`/重启不会与已退出或运行中的 `Serve` 互相等待死锁。已配对设备记录保留。
- 参数错误返回 `invalid_params`；Tailscale 不可用、监听失败或内部错误返回 `internal`；服务未运行或当前 daemon 不可用返回 `invalid_request`。错误详情只用于服务端日志，且日志不含敏感内容。

## 跨端协议 `/v2` 与设备级 Scope

- **`/v2/rpc` 与 `/v2/blob`**：`/v2/rpc` 为 WebSocket JSON-RPC（与桌面同一套 `internal/rpc` 注册表与中间件），`/v2/blob` 提供二进制附件流；方法、参数、结果与 `x-meta` 以 `docs/openrpc.json` 为准，Android SDK 由 `GeneratedRpc.kt` 生成。`/v2` 只接受 `CallerPairedDevice`，设备令牌在握手后绑定存活设备与 `scope_rev`；`/v1/*` REST 投影保留兼容并逐步退出。
- **Scope 分配**：默认移动端 Scope 为 `chat:read`、`chat:send`、`runtime:read`、`members:read`、`profiles:read`、`workspace:read`、`quota:read` 7 项；可按设备单独授予 `runtime:control`、`members:write`、`profiles:write`、`files:read`、`files:write`、`git:read`、`git:write`、`terminal:use`。`local-admin` 永不可授予；未知或不可分配 Scope 在 `chat.pair.scopes.set` 返回 `invalid_params`。
- **即时撤销**：`chat.pair.scopes.set` 原子递增 `scope_rev` 并持久化（失败回滚），成功后立即断开该设备存量连接并广播 `auth.scope_revoked`（`{"device_id","scope_rev"}`）；旧 `scope_rev` 的请求与事件订阅一律 `forbidden_scope`，客户端须重新拉取设备快照/重新鉴权。设备解绑同样断开连接并广播事件。
- **聊天触发执行继承调用方约束**：受限设备经 `channels.send` 等写入触发的 Agent 回合会压制 `AutoApprove` 并按缺失 Scope 叠加 `TurnPolicies`（缺 `files:write` 禁写文件、缺 `terminal:use` 禁终端/构建/安装、缺 `git:write` 禁 Git 写操作）；MCP 写操作（`member_manage` 需 `members:write`/`profiles:write`，`cron_manage` 需 `runtime:control`）未授权返回 `forbidden_scope` 并记录结构化审计；`member_dispatch`/`topic_manage(assign)` 自动接力向下游继承同一调用方约束，防止 A 派单给 B 绕过权限。
- **事件可见性**：`events.subscribe`/`events.poll` 对已配对设备开放（Public），但逐事件按 Scope 过滤：`channel.*` 需 `chat:read`，`agent.*`/`session.*`/`cron.*` 需 `runtime:read`，`quota.changed` 需 `quota:read`，`auth.scope_revoked` 为设备级，其余本机事件（`settings.*`/`host.*`/`lsp.*`/`auth.*` 管理类等）不可见。仅持单项 Scope 的设备也能成功订阅并只收到授权范围内的事件。

## HTTP 契约

所有路径统一前缀 `/v1`，请求和响应均为 UTF-8 JSON，响应带 `Cache-Control: no-store` 与 `X-Content-Type-Options: nosniff`。

### `POST /v1/pair`

用于一次性扫码配对，必须通过原有的本机/对端 Tailscale 节点核验；**只接受有效配对码**，静态令牌和会话令牌均返回 `401`。手机端扫描二维码后只发这一个请求，不自动重试。

请求：

```http
POST /v1/pair HTTP/1.1
Authorization: Bearer <43 字符一次性码>
Content-Type: application/json

{"previous_token":"<可选：手机已持有的 64 字符旧会话令牌>"}
```

- 只允许 `POST`，不接受查询参数或其他字段；必须携带 `Content-Type: application/json`（允许标准 `charset` 参数和空白），正文必须严格为 JSON 对象：空对象 `{}` 或仅含可选字段 `previous_token`（64 字符小写十六进制），拒绝 `null`、数组、未知字段或格式错误的 `previous_token`，并受全局请求体 64 KiB 上限约束。缺少或非法 `Content-Type` 返回 `415`，非对象或非法字段正文返回 `400`；拒绝的请求不会消耗配对码。
- 同一台手机重新配对时携带 `previous_token` 证明身份：若该令牌仍有效（active 或尚未提交的 pending），桌面端为该设备签发新的待定令牌（pending），原地更新原设备记录（保留设备 ID、首次配对时间，更新来源地址，不额外占用设备名额），并保留手机出示的令牌作为有效授权。若出示的是待定令牌，服务端在同一次写入中将它转为有效授权并撤销更早的令牌；其他设备授权不受影响。新的待定令牌在第一次通过鉴权的请求中原子提交：升为 active 并撤销旧 active 令牌；若这次提交的持久化失败，返回 `500` 且整体回滚，旧 active 与待定令牌都保持原状，客户端可重试而不会被当成 `401` 清理凭据。响应丢失、手机本地保存失败或超时时旧 active 令牌继续有效，重试仍按同设备轮换；`previous_token` 匹配待定令牌同样按同设备处理。未知或已失效的 `previous_token` 按全新设备处理；`previous_token` 缺失时保持旧客户端行为，新建一条设备记录。待定令牌与 active 令牌共用一个设备名额，撤销设备或按令牌取消配对会同时清理待定令牌；重启后 active 与 pending 摘要都会恢复。旧版桌面端会因未知字段返回 `400`，新版手机收到 `400` 后可去掉该字段按新配对重试。
- 原子核销，单次成功；并发请求同一配对码最多一个成功。过期、已使用、被刷新/撤销、格式错误或伪造码统一返回 `401 {"error":"unauthorized"}`。
- 成功返回 `200`，响应头 `Cache-Control: no-store`，正文只包含会话令牌：

```json
{"token":"<64 字符小写十六进制会话令牌>"}
```

- 配对码有效期 120 秒；刷新二维码会废止旧码，停止配对服务会撤销未使用码。成功核销后旧码立即失效；已签发会话继续可用于群聊路由，直到被撤销、淘汰或被明确解除。仅切换 Tailscale 与无 Tailscale 独立模式、或线路集合变化时会保留已有设备授权；更换 Tailscale 监听地址仍会丢弃旧设备。
- 该路由不调用桌面 IPC；失败请求不消耗配对码，敏感错误不返回给手机。

### `GET /v1/groups`

返回全部可见频道（含 `kind:"dm"` 的私聊，不含 `topics`）：

```json
{"groups":[{"id":"g","kind":"group","name":"Group","avatar":"group:2","pinned":true,"members":[{"handle":"dev","name":"Dev","profile_id":"p1","avatar":"portrait:3","remote":"devbox","agent_kind":"claude-code","model":"claude-sonnet"}]}]}
```

- 成员保留 `profile_id`、`avatar`、`id`、`handle`、`name`、`remote`、`agent_kind`、`model`，不透传工作目录、会话 ID、策略等字段。
- 没有成员时 `members` 为 `[]` 而不是 `null`。

### `GET /v1/inbox`

一次返回首页所需的频道、话题与预览：

```json
{"self_avatar":"portrait:1","groups":[...],"topics":{"g":[{"id":"t","title":"Topic","verify_state":"pass"}]},"previews":{"t":{"id":122,"text":"latest text","created_at":1767225600000}}}
```

- `groups` 与 `/v1/groups` 相同；`topics` 按频道 ID 分组；`previews` 只包含当前可见话题的最新消息预览（正文最多 120 字符）。
- `self_avatar` 可能省略；无预览时 `previews` 为空对象，无话题时对应值为 `[]`。
- 手机端在旧服务返回 `404` 时回退到分开的 `/v1/groups` 与 `/v1/topics` 请求。

### `GET /v1/topics?group_id=g`

返回：

```json
{"topics":[{"id":"t","title":"Topic","is_main":false,"parent_msg_id":0,"done_means":"tests pass","verify_state":"pass"}]}
```

- `group_id` 缺失、重复或为空返回 `400`。
- 群或私聊频道必须存在且 ID 一致：未知频道 `404`，跨频道请求 `403`。
- 话题字段 `is_main`、`parent_msg_id`、`done_means`、`verify_state` 均可能省略。

### `POST /v1/topics`

请求：

```json
{"group_id":"g","title":"Topic"}
```

成功返回 `200`：

```json
{"id":"t","title":"Topic"}
```

- `title` 去除首尾空白后不能为空，最长 512 字节。
- 会在创建前确认群存在、不是私聊（私聊 `403`）。

### `GET /v1/messages?group_id=g&topic_id=t&before=123`

返回：

```json
{"messages":[{"id":122,"sender":"Dev","sender_id":"m1","sender_remote":"devbox","kind":"member","text":"hello","status":"done","created_at":1767225600000,"tool_names":["Read"]}],"has_more":false}
```

- `before` 可省略；存在时必须为正整数，表示严格小于该 ID（对应桌面分页 `anchor=before-1`）。
- 返回按 ID 升序排列的最近 50 条；`has_more=true` 表示还有更早消息可用相同的 `before` 继续向前分页。
- 大消息分页会返回 `split:true` 与 `next_part`；使用同一路径加 `part=<next_part>`（不能同时带 `before`）取回后续片段 `{"id":122,"text":"...","next_part":"..."}`。
- 话题必须属于该频道，否则 `404`；`group_id` 必须与频道 ID 一致，否则 `403`。
- `kind` 只会是 `user`、`member`、`system`；`status` 只会是 `running`、`done`、`failed`、`canceled`。
- 没有消息时 `messages` 为 `[]` 而不是 `null`。

### `POST /v1/dm`

请求：

```json
{"group_id":"g","member_id":"m"}
```

成功返回 `200`：

```json
{"id":"d"}
```

- 只接受 `group_id` 与 `member_id` 两个字段，拒绝未知字段、查询参数和非法 ID。
- 桌面端按该群成员解析已启用成员并复用或创建一对一私聊；不存在的群/成员映射为 `400`/`404`，上游错误沿用 `502`/`503`/`504`。
- 写入不自动重试。

### `POST /v1/unpair`

请求头携带当前会话令牌，正文为 `{}`：

```json
{}
```

成功返回 `200`：

```json
{"ok":true}
```

- 只撤销当前会话令牌对应的已配对设备，不影响其他已配对设备；未知或已撤销令牌返回 `401`。
- 会话撤销后该令牌立即失效，后续请求返回 `401`；静态令牌不能通过该路由撤销会话。
- 该路由不调用桌面 IPC，不自动重试。

### `POST /v1/messages`

请求：

```json
{"group_id":"g","topic_id":"t","text":"@dev hello","reply_to":12,"images":[{"mime_type":"image/jpeg","data":"<base64>"}]}
```

成功返回 `200`：

```json
{"ok":true}
```

- `text` 最长 16 KiB；去掉首尾空白后为空时只允许与 `images` 一起发送；`@` 解析和成员派发沿用桌面 daemon 语义。
- `reply_to` 为正整数时引用该话题内可见消息，否则省略；`images` 最多 4 张，每张 MIME 仅允许 `image/png`、`image/jpeg`、`image/webp`、`image/gif`，标准 base64，解码后总大小不超过 2 MiB。
- 只转发 `group_id`、`topic_id`、`text`、`reply_to`、`images`（转为桌面 `mimeType`/`data`）；出现 `members`、`immediate` 等额外字段会被 `400` 拒绝。
- 写入不会自动重试；超时或上游失败时手机端应保留草稿、图片和引用，由用户决定是否重发。

### 错误

所有非 2xx 响应：

```json
{"error":"简短安全说明"}
```

常见状态码：`400` 请求/查询无效，`401` 认证失败（`/v1/pair` 的无效/过期/已用/已撤销配对码也统一为 `401`），`403` 跨频道请求、来源不在 Tailscale 网段或对端不是本机/在线 Tailscale 节点，`404` 未知路径/群/话题，`405` 方法不允许，`413` 请求体过大，`415` 内容类型不是 JSON，`502` 上游错误，`503` Tailscale 状态不可用或上游离线/不可用，`504` 上游超时。错误文本不包含上游原始错误、Tailscale 节点身份、令牌、配对码或内部路径。

## 尺寸与超时限制

- 配对与其他请求体最大 64 KiB；发送消息（可带图片）请求体最大 4 MiB；文本最大 16 KiB；标题最大 512 字节；各类 ID 最长 200 字节，不能含控制字符或首尾空白。
- JSON 请求必须为单个对象，拒绝未知字段；`Content-Type` 如提供必须为 `application/json`。
- 查询参数拒绝未知键、重复键和非法转义。
- 单次上游 IPC 调用默认 10s 超时；每个请求内的多次 IPC 调用各自计超时。HTTP 服务设置读头 5s、读 15s、写 `upstream-timeout + 10s`、空闲 60s，请求头最大 16 KiB。
- 本地 Tailscale 状态查询默认 3s 超时（启动前核验一次，每个请求核验一次）；必须使用成功且结构有效的状态，任何错误或超时都不降级放行。

## 验证

定向测试覆盖扫码配对协议与二维码契约、配对码有效期/刷新/撤销、并发只成功一次、鉴权隔离、重启后已配对会话恢复且旧码失效、非 Tailscale 来源、离线对端、Tailscale 未运行/失联/超时、监听前本机节点核验、非法监听地址、越权跨群话题、分页与文本续传、发送消息、打开私聊、首页 inbox 聚合预览、会话级取消配对、上游离线/超时、写入不重试、头像白名单、敏感字段过滤和错误脱敏；daemon 侧另有配对生命周期、`Serve` 异常退出清理、可选 TCP/WebSocket 内存帧拒绝与 Connector 保持的 RPC 定向测试：

```sh
GOTOOLCHAIN=auto go test ./internal/chatbridge/ -count=1 -run 'Test(CLITailscaleStatusParsingAndErrors|ValidateLocalTailscale|NewServerRequiresTailscaleClient|TailscalePeerVerification|AuthorizationAndPeerChecks|ListenAndRemoteValidation|GroupsThroughFakeIPC|TopicsAndCreateThroughFakeIPC|MessagesPaginationThroughFakeIPC|SendMessageThroughFakeIPC|UpstreamOfflineReturns503|UpstreamTimeoutReturns504Once|IPCBackendMapsWhitelistedCalls|IPCBackendErrorMappingAndNoRetry|IPCBackendOfflineAndTimeout|IPCBackendRejectsMissingSocket|TokenValidation|WriteAndLoadTokenFile|LoadTokenFileRejectsUnsafeFiles|GenerateTokenDistinct|NewServerRejectsWeakToken|PairingCodeAndPayloadContract|PairingRefreshExpiryAndRevoke|PairingConsumeIsAtomicAndSingleUse|PairingSessionLimitAndRestartInvalidation|LocalTailscaleIPv4Discovery|PairRouteAuthIsolationAndErrors|PairRouteConcurrentSingleSuccess|PairRouteExpiryRevokeRestartAndSessionAuth|NewServerPairingRequirements|PairRouteTailscaleChecksAndErrorSanitization|PairRouteRequiresJSONObjectAndContentType)'
GOTOOLCHAIN=auto go test ./internal/chatbridge/ -count=1 -run 'TestMobile(OpenDM|Inbox|MessageContinuation)|TestMobileAvatarAllowlist'
GOTOOLCHAIN=auto go test ./internal/daemoncmd/ -count=1 -run 'TestPairing(Controller|RPC|UnpairRPC)'
```

不运行全量测试和 `make render`。集成时另需在真实 Tailscale 网络和真机验证扫码配对、群聊/私聊/话题收发、`@` 回复、断线重连、向前分页与取消配对；未做真机或真实网络验证时，应在交付说明中明确标注为未验。
