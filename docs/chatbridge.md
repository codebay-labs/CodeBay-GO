# ChatBridge（Android 群聊桥接进程）

`cmd/chatbridge` 是桌面端的独立、可选桥接进程：它在本机回环 Unix socket 上调用 CodeBay Go 桌面 daemon 的 `channels.*` RPC，只把**已有群聊**的阅读与发言能力转换成固定 `/v1` JSON 接口，供 Android 客户端经 Tailscale 使用。Android 端默认使用 `chatbridge pair` 扫码配对；旧版 `chatbridge serve` 静态令牌方式仍保留兼容。

- 不改桌面 daemon 的默认监听，不新增全局配置，不允许多实例共用同一端口。
- 不运行第二个 daemon，不直接读写 `Store`/数据库；群聊派发、`@` 解析、话题归属和流式状态仍由桌面 daemon 负责。
- 仅支持群聊：私聊（`dm`）不会出现在群列表里，针对私聊的读写请求会被拒绝。
- 不提供私聊、终端、Git、项目管理、机器人配置或通用 RPC 代理。

## 安全边界

### 网络

- 监听地址必须位于 `100.64.0.0/10` 且必须是本机 Tailscale IPv4 字面量，例如 `100.100.1.2:8787`。`pair` 模式自动从本机 Tailscale 状态取首个 IPv4（默认端口 8787），也可用 `--listen` 显式指定；`serve` 模式必须显式指定 `--listen`。两种模式都拒绝 `0.0.0.0`、`::`、`127.0.0.1`、`localhost`、IPv6、非 Tailscale 地址和缺少端口的写法。
- 启动监听前会读取本机 `tailscale status --json`，确认 Tailscale 处于 `Running` 且指定监听地址确实是本机 Tailscale 节点的 IPv4 地址；CLI 缺失、未运行、状态超时、输出异常或地址不符都会直接退出，**不会降级为仅检查网段或监听通配地址**。
- 每个请求的远端来源必须同时在 `100.64.0.0/10` 内，并且能在同一份本机 Tailscale 状态中匹配为本机 Tailscale IPv4 或在线（`Online=true`）的对端节点 IPv4；同网段的非 Tailscale 地址、离线对端、查不到的对端一律返回 `403`，且不会访问桌面 IPC。不信任 `X-Forwarded-For` 等转发头，也不接受代理降级。
- Tailscale 状态读取默认超时 3 秒；读取失败或超时返回 `503`，不继续处理请求。错误响应和日志不包含 Tailscale 节点名、主机名、账号或完整状态内容。
- 拒绝代理形式的绝对请求 URI，所有响应都不做重定向。
- 手机端应直接连接 `http://<桌面 Tailscale IPv4>:<端口>`，禁用系统/环境代理并禁用 HTTP 重定向；桥接进程本身不终止 TLS，依赖 Tailscale 隧道的加密与身份隔离。

### 鉴权与令牌

- 所有 `/v1/*` 请求都必须携带 `Authorization: Bearer <credential>`（恰好一个请求头）；错误响应不会回显凭据、二维码内容、上游错误文本或节点身份；桥接进程日志只记录监听地址和 upstream socket 路径。
- **配对码**（仅 `chatbridge pair` 模式）：32 字节 `crypto/rand` 随机数经 `base64.RawURLEncoding` 无填充编码的 43 字符，只用于 `POST /v1/pair`，有效期 120 秒，一次核销即失效。配对码不能访问任何群聊路由。
- **会话令牌**（仅 `chatbridge pair` 模式）：配对成功后签发的 32 字节随机数小写十六进制文本（64 字符），只保存在桌面桥接进程和手机进程内存中，桥接重启即全部失效；默认最多保留 8 个已配对设备，超过上限时淘汰最早签发的会话；会话令牌不能用于 `/v1/pair` 换取新码。
- **旧版静态令牌**（`chatbridge serve` 模式）：从 `--token-file` 读取，要求至少 32 字节、至少 8 种不同字节、不能含空白；默认 `token generate` 生成 32 字节随机数的十六进制文本（64 字符）。令牌文件必须归当前用户所有、为普通文件（拒绝符号链接）、权限为 `0600`（平台差异见“平台支持边界”）。静态令牌只能访问群聊路由，不能调用 `/v1/pair`，也不能换取配对码。桥接进程只在启动时读取一次令牌；运行中覆盖令牌文件不会让进程内旧令牌立即失效。
- 配对码、二维码原文和二维码图片禁止进入 URL、日志、剪贴板、普通文件（除桥接本地运行必需的内存状态外）、仓库或交付回报；禁止在线生成二维码。手机端令牌和配对码只保存在进程内存中，不落盘。

### 扫码配对（A2）

- 桌面端显式执行 `chatbridge pair`。启动时自动读取本机 `tailscale status --json`，取本机运行节点的首个 Tailscale IPv4，默认监听 `100.64.0.0/10` 内该地址的 `8787` 端口；无需手动生成令牌、输入地址端口或粘贴任何参数即可启动服务并显示本机桌面窗口二维码。
- 配对窗口优先使用 MyGo 本地原生窗口，在**内存**中用 `go-qrcode` 生成二维码图片；不会额外开启 Web 监听，也不会在终端打印二维码、配对码或会话令牌。
- 窗口文案跟随系统语言（可用 `CODEBAY_LANG=zh-Hans` 或 `CODEBAY_LANG=en` 固定），同一界面只显示中文或英文，不混排双语。
- 窗口显示当前二维码、过期倒计时、过期/已配对/已撤销状态，并提供“刷新二维码”。刷新会立即废止旧码；码过期或被刷新后，手机重新扫码即可。关闭窗口会停止桥接服务并撤销尚未使用的二维码。
- 二维码内容是 UTF-8 纯 JSON（最长 512 字节），格式固定为：

```json
{"type":"codebay.chat.pair","v":1,"endpoint":"100.64.0.1:8787","code":"<43 字符一次性码>"}
```

- `endpoint` 必须是 `100.64.0.0/10` 内的 Tailscale IPv4 与端口；`type`、`v`、字段、长度和 `code` 编码均严格校验。手机端扫描后只向该地址 `POST /v1/pair`，不自动重试写入；失败时由桌面端刷新二维码后重新扫码。
- 配对成功后，手机进入原有群列表会话；同一会话内断线自动重连继续使用该会话令牌；退出连接或桥接重启后需要重新扫码。旧版 `serve` 不提供 `/v1/pair`，只保留静态令牌供兼容使用。

### 平台支持边界

- 首版在 macOS 上开发与构建（`darwin-arm64`），真实 Tailscale 网络仍需集成验收。macOS/Linux 使用 Unix 所有者与权限位校验：令牌文件必须是当前用户所有的普通文件且权限为 `0600`。
- Linux 复用相同 Unix 校验逻辑，但首版未做实机验证；需要按本说明重新核验 Tailscale CLI、Unix socket 和权限行为。
- Windows 版本不校验令牌文件所有者，且跳过 `0600` 权限位检查；首版**不支持**将 Windows 作为桥接端，不应在 Windows 上部署。
- 本机必须安装可用的 Tailscale CLI（默认从 `PATH` 查找 `tailscale`，也可用 `--tailscale-bin` 指定路径），且 `tailscale status --json` 能正常返回运行中节点；桥接进程不会自动启动 Tailscale，也不提供关闭节点/对端核验的选项。

### 本地 IPC

- 默认连接与桌面相同的 `daemon.sock`（受 `CODEBAY_DATA_DIR` 影响），也可以通过 `--socket` 显式指定。
- 只调用以下白名单 RPC，并只发送白名单参数：
  - `channels.list`：无参数
  - `channels.get`：`{"id":"<group_id>"}`
  - `channels.topic.create`：`{"channel_id":"<group_id>","title":"<title>"}`
  - `channels.messages.page`：`{"topic_id":"<topic_id>","anchor":<before-1 或 int64 最大值>,"forward":false,"limit":50}`
  - `channels.send`：`{"channel_id":"<group_id>","topic_id":"<topic_id>","text":"<text>"}`
- 写入只调用一次，不自动重试；失败时由手机端保留草稿并提示用户。

### 数据过滤

桥接端独立解码桌面 RPC 结果，只保留固定 DTO 字段，不透传 `work_dir`、`session_id`、`model`、`persona`、`policies`、`context`、`tools`、`images`、`error` 等任何内部或敏感字段。

| 桌面字段 | `/v1` 输出 |
|---|---|
| `sender_type` | `kind`：`user`、`member` 保持；`external` 及其他值映射为 `system` |
| `status` | `streaming`→`running`；`error`→`failed`；`cancelled`→`canceled`；`done`/空/未知→`done` |
| `sender_name` / `sender_handle` | `sender`：取非空 `sender_name`，否则退回 `sender_handle` |

当前状态映射用于手机端展示：`running` 可在前台轮询时更新为最终状态，`failed`/`canceled` 为终态。

## 构建

在仓库根目录执行（不覆盖桌面端 MyGo 适配）：

```sh
GOTOOLCHAIN=auto go build -trimpath -o build/darwin-arm64/chatbridge ./cmd/chatbridge
```

如需其他平台/架构，替换输出路径中的 `darwin-arm64`，例如 `linux-amd64`。`make build` 构建的是桌面应用，并且会清空 `build/darwin-arm64/` 下的旧产物；因此若刚执行过 `make build`，必须在最后重新执行上面的 `go build` 命令生成桥接程序。桥接程序按需单独构建和分发。

## 扫码配对启动与停止

先确认桌面 daemon 和本机 Tailscale 正在运行，然后显式启动配对模式：

```sh
./build/darwin-arm64/chatbridge pair
```

默认会自动发现本机 Tailscale IPv4 并监听其 `8787` 端口，然后弹出本机 MyGo 配对窗口显示二维码。可选参数：

```sh
--listen <本机 Tailscale IPv4>:<端口>  # 可选；显式指定监听地址，必须属于本机 Tailscale 节点
--port 8787                           # 可选；自动发现地址时使用的端口，默认 8787
--socket <daemon.sock 路径>           # 默认使用当前数据目录下的 runtime/daemon.sock
--tailscale-bin <Tailscale CLI 路径>   # 默认从 PATH 查找 tailscale
--upstream-timeout 10s                 # 单次 IPC 调用超时，默认 10s
```

`pair` 不接受令牌文件、配对码、地址端口输入或其他手动连接凭据参数。启动前会校验 Tailscale 节点状态、监听地址和上游参数；失败时直接退出且不监听端口。日志只输出监听地址和 upstream socket 路径，不输出二维码内容、配对码或会话令牌。

停止：关闭配对窗口，或在终端按 `Ctrl+C`。关闭窗口会停止 HTTP 服务并撤销尚未使用的二维码；所有内存会话随进程退出失效。不要在未确认用途的情况下用 `kill -9`；不要将桥接进程加入登录项或设置为默认常驻，首版为显式启动。

## 旧版静态令牌模式（兼容）

旧版 `chatbridge serve` 继续可用，但手机端 A2 已不再使用手动输入地址/端口/令牌。仅在需要兼容旧客户端或排查问题时使用。

默认令牌文件位于当前用户的 CodeBay Go 数据目录（macOS 为 `~/Library/Application Support/CodeBay Go/chatbridge.token`；设置 `CODEBAY_DATA_DIR` 时位于该目录下）。

```sh
# 生成新令牌文件（已存在时拒绝覆盖；文件权限 0600）
./build/darwin-arm64/chatbridge token generate

# 指定路径并覆盖旧令牌文件（仅改磁盘文件，不会使运行中进程的旧令牌立即失效）
./build/darwin-arm64/chatbridge token generate --token-file <路径> --force

# 查看现有令牌（仅在本地终端显示，勿粘贴到聊天、日志、工单或仓库）
./build/darwin-arm64/chatbridge token show
```

`token generate` 只打印令牌文件路径；`token show` 是唯一会输出令牌内容的命令。

```sh
./build/darwin-arm64/chatbridge serve \
  --listen <本机 Tailscale IPv4>:8787 \
  --token-file <令牌文件路径>
```

`serve` 可选参数与 `pair` 相同（`--socket`、`--tailscale-bin`、`--upstream-timeout`）。前置检查会在监听前执行：地址不是合法 Tailscale IPv4 监听、令牌文件缺失/权限不对/强度不足、本机 Tailscale 未运行或指定地址不是本机 Tailscale 节点 IPv4、`tailscale status --json` 超时/失败、或无法监听时，进程直接退出且不对外开端口。每个请求在进入认证路由和桌面 IPC 前还会核验对端是否为该状态中的在线 Tailscale 节点；核验失败返回 `403`/`503`。停止方式为 `Ctrl+C` 或 `SIGTERM`。旧版 `serve` 不提供 `/v1/pair`。

## HTTP 契约

所有路径统一前缀 `/v1`，请求和响应均为 UTF-8 JSON，响应带 `Cache-Control: no-store` 与 `X-Content-Type-Options: nosniff`。

### `POST /v1/pair`

仅 `pair` 模式提供。用于一次性扫码配对，必须通过原有的本机/对端 Tailscale 节点核验；**只接受有效配对码**，静态令牌和会话令牌均返回 `401`。手机端扫描二维码后只发这一个请求，不自动重试。

请求：

```http
POST /v1/pair HTTP/1.1
Authorization: Bearer <43 字符一次性码>
Content-Type: application/json

{}
```

- 只允许 `POST`，不接受查询参数或其他字段；必须携带 `Content-Type: application/json`（允许标准 `charset` 参数和空白），正文必须严格为 JSON 对象 `{}`（允许空白，拒绝 `null`、数组或其他字段），并受全局请求体 64 KiB 上限约束。缺少或非法 `Content-Type` 返回 `415`，非对象正文返回 `400`；拒绝的请求不会消耗配对码。
- 原子核销，单次成功；并发请求同一配对码最多一个成功。过期、已使用、被刷新/撤销、格式错误或伪造码统一返回 `401 {"error":"unauthorized"}`。
- 成功返回 `200`，响应头 `Cache-Control: no-store`，正文只包含会话令牌：

```json
{"token":"<64 字符小写十六进制会话令牌>"}
```

- 配对码有效期 120 秒；桌面刷新二维码会废止旧码，关闭窗口会撤销未使用码。成功核销后旧码立即失效；已签发会话继续可用于群聊路由，直到桥接重启或进程退出。
- 该路由不调用桌面 IPC；失败请求不消耗配对码，敏感错误不返回给手机。

### `GET /v1/groups`

返回：

```json
{"groups":[{"id":"g","name":"Group","members":[{"handle":"dev","name":"Dev"}]}]}
```

- 过滤掉 `dm` 频道。
- 没有成员时 `members` 为 `[]` 而不是 `null`。

### `GET /v1/topics?group_id=g`

返回：

```json
{"topics":[{"id":"t","title":"Topic"}]}
```

- `group_id` 缺失、重复或为空返回 `400`。
- 私聊或跨群请求返回 `403`/`404`（私聊 `403`，未知群 `404`）。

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
- 会在创建前确认群存在、不是私聊。

### `GET /v1/messages?group_id=g&topic_id=t&before=123`

返回：

```json
{"messages":[{"id":122,"sender":"Dev","kind":"member","text":"hello","status":"done"}],"has_more":false}
```

- `before` 可省略；存在时必须为正整数，表示严格小于该 ID（对应桌面分页 `anchor=before-1`）。
- 返回按 ID 升序排列的最近 50 条；`has_more=true` 表示还有更早消息可用相同的 `before` 继续向前分页。
- 话题必须属于该群，否则 `404`；私聊 `403`。
- `kind` 只会是 `user`、`member`、`system`；`status` 只会是 `running`、`done`、`failed`、`canceled`。
- 没有消息时 `messages` 为 `[]` 而不是 `null`。

### `POST /v1/messages`

请求：

```json
{"group_id":"g","topic_id":"t","text":"@dev hello"}
```

成功返回 `200`：

```json
{"ok":true}
```

- `text` 去除首尾空白后不能为空，最长 16 KiB；`@` 解析和成员派发沿用桌面 daemon 语义。
- 只转发上述三个字段；出现 `members`、`images`、`immediate`、`reply_to` 等额外字段会被 `400` 拒绝。
- 写入不会自动重试；超时或上游失败时手机端应保留草稿，由用户决定是否重发。

### 错误

所有非 2xx 响应：

```json
{"error":"简短安全说明"}
```

常见状态码：`400` 请求/查询无效，`401` 认证失败（`/v1/pair` 的无效/过期/已用/已撤销配对码也统一为 `401`），`403` 私聊、来源不在 Tailscale 网段或对端不是本机/在线 Tailscale 节点，`404` 未知路径/群/话题，`405` 方法不允许，`413` 请求体过大，`415` 内容类型不是 JSON，`502` 上游错误，`503` Tailscale 状态不可用或上游离线/不可用，`504` 上游超时。错误文本不包含上游原始错误、Tailscale 节点身份、令牌、配对码或内部路径。

## 尺寸与超时限制

- 请求体最大 64 KiB；文本最大 16 KiB；标题最大 512 字节；各类 ID 最长 200 字节，不能含控制字符或首尾空白。
- JSON 请求必须为单个对象，拒绝未知字段；`Content-Type` 如提供必须为 `application/json`。
- 查询参数拒绝未知键、重复键和非法转义。
- 单次上游 IPC 调用默认 10s 超时；每个请求内的多次 IPC 调用各自计超时。HTTP 服务设置读头 5s、读 15s、写 `upstream-timeout + 10s`、空闲 60s，请求头最大 16 KiB。
- 本地 Tailscale 状态查询默认 3s 超时（启动前核验一次，每个请求核验一次）；必须使用成功且结构有效的状态，任何错误或超时都不降级放行。

## 测试

定向测试覆盖扫码配对协议与二维码契约、配对码有效期/刷新/撤销、并发只成功一次、鉴权隔离（配对码不能访问群聊、静态/会话令牌不能换码）、重启后会话与码失效、非 Tailscale 来源、同网段非 Tailscale 节点、离线对端、Tailscale 未运行/失联/超时、监听前本机节点核验、通配/非法监听地址、配对模式自动发现与窗口状态、越权私聊与跨群话题、分页、新建话题、发送消息、上游离线/超时、写入不重试、敏感字段过滤、错误脱敏和令牌文件权限：

```sh
GOTOOLCHAIN=auto go test ./internal/chatbridge/ -count=1 -run 'Test(CLITailscaleStatusParsingAndErrors|ValidateLocalTailscale|NewServerRequiresTailscaleClient|TailscalePeerVerification|AuthorizationAndPeerChecks|ListenAndRemoteValidation|GroupsThroughFakeIPC|TopicsAndCreateThroughFakeIPC|MessagesPaginationThroughFakeIPC|SendMessageThroughFakeIPC|UpstreamOfflineReturns503|UpstreamTimeoutReturns504Once|IPCBackendMapsWhitelistedCalls|IPCBackendErrorMappingAndNoRetry|IPCBackendOfflineAndTimeout|IPCBackendRejectsMissingSocket|TokenValidation|WriteAndLoadTokenFile|LoadTokenFileRejectsUnsafeFiles|GenerateTokenDistinct|NewServerRejectsWeakToken|PairingCodeAndPayloadContract|PairingRefreshExpiryAndRevoke|PairingConsumeIsAtomicAndSingleUse|PairingSessionLimitAndRestartInvalidation|LocalTailscaleIPv4Discovery|PairRouteAuthIsolationAndErrors|PairRouteConcurrentSingleSuccess|PairRouteExpiryRevokeRestartAndSessionAuth|NewServerPairingRequirements|PairRouteTailscaleChecksAndErrorSanitization|PairRouteRequiresJSONObjectAndContentType)'
GOTOOLCHAIN=auto go test ./cmd/chatbridge/ -count=1 -run 'Test(TokenGenerateAndShow|ServeRejectsUnsafeConfigurationBeforeListening|ServeVerifiesLocalTailscaleBeforeListening|PairRejectsUnsafeConfigurationBeforePreparing|PairAutoDiscoversLocalAddressAndShowsQRWindow|PairExplicitAddressAndPairedState|PairListenFailureRevokesPreparedCode|PairWindowTextsSingleLanguage|PairLanguageFromEnvOverride)'
```

不运行全量测试和 `make render`。集成时另需在真实 Tailscale 网络和手机端验证群聊收发、`@` 回复、断线重连与向前分页；未做真机或真实网络验证时，应在交付说明中明确标注为未验。
