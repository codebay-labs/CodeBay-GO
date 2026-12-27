# ChatBridge（Android 群聊桥接进程）

`cmd/chatbridge` 是桌面端的独立、可选桥接进程：它在本机回环 Unix socket 上调用 CodeBay Go 桌面 daemon 的 `channels.*` RPC，只把**已有群聊**的阅读与发言能力转换成固定 `/v1` JSON 接口，供 Android 客户端经 Tailscale 使用。

- 不改桌面 daemon 的默认监听，不新增全局配置，不允许多实例共用同一端口。
- 不运行第二个 daemon，不直接读写 `Store`/数据库；群聊派发、`@` 解析、话题归属和流式状态仍由桌面 daemon 负责。
- 仅支持群聊：私聊（`dm`）不会出现在群列表里，针对私聊的读写请求会被拒绝。
- 不提供私聊、终端、Git、项目管理、机器人配置或通用 RPC 代理。

## 安全边界

### 网络

- 监听地址**必须显式指定**为本机 Tailscale IPv4 字面量，且位于 `100.64.0.0/10`，例如 `--listen 100.100.1.2:8787`。
  拒绝 `0.0.0.0`、`::`、`127.0.0.1`、`localhost`、IPv6、非 Tailscale 地址和缺少端口的写法。
- 启动监听前会读取本机 `tailscale status --json`，确认 Tailscale 处于 `Running` 且指定监听地址确实是本机 Tailscale 节点的 IPv4 地址；CLI 缺失、未运行、状态超时、输出异常或地址不符都会直接退出，**不会降级为仅检查网段或监听通配地址**。
- 每个请求的远端来源必须同时在 `100.64.0.0/10` 内，并且能在同一份本机 Tailscale 状态中匹配为本机 Tailscale IPv4 或在线（`Online=true`）的对端节点 IPv4；同网段的非 Tailscale 地址、离线对端、查不到的对端一律返回 `403`，且不会访问桌面 IPC。不信任 `X-Forwarded-For` 等转发头，也不接受代理降级。
- Tailscale 状态读取默认超时 3 秒；读取失败或超时返回 `503`，不继续处理请求。错误响应和日志不包含 Tailscale 节点名、主机名、账号或完整状态内容。
- 拒绝代理形式的绝对请求 URI，所有响应都不做重定向。
- 手机端应直接连接 `http://<桌面 Tailscale IPv4>:<端口>`，禁用系统/环境代理并禁用 HTTP 重定向；桥接进程本身不终止 TLS，依赖 Tailscale 隧道的加密与身份隔离。

### 令牌

- 每次请求都必须携带 `Authorization: Bearer <token>`；令牌只从 `--token-file` 读取，不放在命令行参数、URL、日志或仓库里。
- 令牌要求至少 32 字节、至少 8 种不同字节、不能含空白；默认 `token generate` 生成 32 字节随机数的十六进制文本（64 字符）。
- 令牌文件必须归当前用户所有、为普通文件（拒绝符号链接）、权限为 `0600`。启动和读取时会校验权限与强度（平台差异见下文“平台支持边界”）。
- 错误响应不会回显令牌或上游错误文本；桥接进程日志只记录监听地址和 upstream socket 路径。
- 首版手机端令牌仅保存在进程内存中，不落盘。桥接进程只在**启动时**读取一次令牌；运行中覆盖令牌文件不会让进程内旧令牌立即失效。轮换时必须先停止桥接进程，再生成新令牌并重新启动，最后在手机端重新输入新令牌。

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

## 生成与查看令牌

默认令牌文件位于当前用户的 CodeBay Go 数据目录（macOS 为 `~/Library/Application Support/CodeBay Go/chatbridge.token`；设置 `CODEBAY_DATA_DIR` 时位于该目录下）。

```sh
# 生成新令牌文件（已存在时拒绝覆盖；文件权限 0600）
./build/darwin-arm64/chatbridge token generate

# 指定路径并覆盖旧令牌文件（仅改磁盘文件，不会使运行中进程的旧令牌立即失效）
# 轮换前先停止 chatbridge；生成后再重启 chatbridge 并在手机端重新输入
./build/darwin-arm64/chatbridge token generate --token-file <路径> --force

# 查看现有令牌（仅在本地终端显示，勿粘贴到聊天、日志、工单或仓库）
./build/darwin-arm64/chatbridge token show
```

`token generate` 只打印令牌文件路径；`token show` 是唯一会输出令牌内容的命令。示例中的 `<路径>`、`<token>` 均为脱敏占位符，不要写入真实凭据。

## 启动与停止

先确认桌面 daemon 正在运行，并获取本机 Tailscale IPv4（例如 `tailscale ip -4`，取 `100.64.0.0/10` 内的地址）：

```sh
./build/darwin-arm64/chatbridge serve \
  --listen <本机 Tailscale IPv4>:8787 \
  --token-file <令牌文件路径>
```

可选参数：

```sh
--socket <daemon.sock 路径>   # 默认使用当前数据目录下的 runtime/daemon.sock
--tailscale-bin <Tailscale CLI 路径>  # 默认从 PATH 查找 tailscale
--upstream-timeout 10s        # 单次 IPC 调用超时，默认 10s
```

前置检查会在监听前执行：地址不是合法 Tailscale IPv4 监听、令牌文件缺失/权限不对/强度不足、本机 Tailscale 未运行或指定地址不是本机 Tailscale 节点 IPv4、`tailscale status --json` 超时/失败、或无法监听时，进程直接退出且不对外开端口。每个请求在进入认证路由和桌面 IPC 前还会核验对端是否为该状态中的在线 Tailscale 节点；核验失败返回 `403`/`503`。启动成功后日志只包含监听地址和 upstream socket 路径。

停止：在终端按 `Ctrl+C` 或向前台进程发送 `SIGTERM`，进程会优雅关闭 HTTP 监听后退出。不要在未确认用途的情况下用 `kill -9`；不要将桥接进程加入登录项或设置为默认常驻，首版为显式启动。

## HTTP 契约

所有路径统一前缀 `/v1`，请求和响应均为 UTF-8 JSON，响应带 `Cache-Control: no-store` 与 `X-Content-Type-Options: nosniff`。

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

常见状态码：`400` 请求/查询无效，`401` 认证失败，`403` 私聊、来源不在 Tailscale 网段或对端不是本机/在线 Tailscale 节点，`404` 未知路径/群/话题，`405` 方法不允许，`413` 请求体过大，`415` 内容类型不是 JSON，`502` 上游错误，`503` Tailscale 状态不可用或上游离线/不可用，`504` 上游超时。错误文本不包含上游原始错误、Tailscale 节点身份、令牌或内部路径。

## 尺寸与超时限制

- 请求体最大 64 KiB；文本最大 16 KiB；标题最大 512 字节；各类 ID 最长 200 字节，不能含控制字符或首尾空白。
- JSON 请求必须为单个对象，拒绝未知字段；`Content-Type` 如提供必须为 `application/json`。
- 查询参数拒绝未知键、重复键和非法转义。
- 单次上游 IPC 调用默认 10s 超时；每个请求内的多次 IPC 调用各自计超时。HTTP 服务设置读头 5s、读 15s、写 `upstream-timeout + 10s`、空闲 60s，请求头最大 16 KiB。
- 本地 Tailscale 状态查询默认 3s 超时（启动前核验一次，每个请求核验一次）；必须使用成功且结构有效的状态，任何错误或超时都不降级放行。

## 测试

定向测试覆盖授权失败、非 Tailscale 来源、同网段非 Tailscale 节点、离线对端、Tailscale 未运行/失联/超时、监听前本机节点核验、通配/非法监听地址、越权私聊与跨群话题、分页、新建话题、发送消息、上游离线/超时、写入不重试、敏感字段过滤和令牌文件权限：

```sh
GOTOOLCHAIN=auto go test ./internal/chatbridge/ -count=1 -run 'Test(CLITailscaleStatusParsingAndErrors|ValidateLocalTailscale|NewServerRequiresTailscaleClient|TailscalePeerVerification|AuthorizationAndPeerChecks|ListenAndRemoteValidation|GroupsThroughFakeIPC|TopicsAndCreateThroughFakeIPC|MessagesPaginationThroughFakeIPC|SendMessageThroughFakeIPC|UpstreamOfflineReturns503|UpstreamTimeoutReturns504Once|IPCBackendMapsWhitelistedCalls|IPCBackendErrorMappingAndNoRetry|IPCBackendOfflineAndTimeout|IPCBackendRejectsMissingSocket|TokenValidation|WriteAndLoadTokenFile|LoadTokenFileRejectsUnsafeFiles|GenerateTokenDistinct|NewServerRejectsWeakToken)'
GOTOOLCHAIN=auto go test ./cmd/chatbridge/ -count=1 -run 'Test(TokenGenerateAndShow|ServeRejectsUnsafeConfigurationBeforeListening|ServeVerifiesLocalTailscaleBeforeListening)'
```

不运行全量测试和 `make render`。集成时另需在真实 Tailscale 网络和手机端验证群聊收发、`@` 回复、断线重连与向前分页；未做真机或真实网络验证时，应在交付说明中明确标注为未验。
