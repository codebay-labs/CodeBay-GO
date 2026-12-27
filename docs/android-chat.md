# CodeBay Chat Android 客户端

基于 MyGo（beta.17）的 Android 聊天客户端，覆盖群聊、群内话题与一对一私聊。桌面端
daemon 仍持有 Store、Hub 与执行状态；手机端不运行 daemon，也不做数据库同步，
所有请求经 Tailscale 加密隧道访问桌面端主 App 管理的本机后台服务（daemon）。

连接采用**扫码配对**：主 App 左侧栏的手机配对入口打开悬浮面板并展示一次性二维码，
手机扫码后自动完成配对并进入“消息”首页。手机端不提供地址、端口或令牌的输入/粘贴入口，
也没有手输后备。

## 范围

- 飞书式单栏界面，底部三栏为消息 / 通讯录 / 我的：
  - 消息：扫码配对、合并展示群聊与私聊会话及群内话题，支持全部/群聊/私聊/话题筛选；
    群聊进入话题列表，可切换/新建话题；私聊直接进入一对一对话；话题行可直达讨论。
  - 话题验收：话题列表展示机器验收徽章并支持全部/PASS/验收中/FAIL 筛选；对话顶部展示
    完成标准与验收结论，可打开“验收详情”底部面板查看脱敏后的结论、命令与时间。
  - 消息详情：展示发送者 `@handle` 与时间；工具调用摘要可折叠/展开查看工具名、类型、
    状态与耗时；消息锚定的话题显示“关联话题”入口，可直接进入对应话题。
  - 通讯录：列出群组（点击进入群聊）与成员（点击发起或打开私聊）；同一成员已有私聊时
    复用已有会话，不重复创建。
  - 我的：连接状态、会话说明、群聊/私聊/成员计数、刷新通讯录与断开连接。
  - 对话：消息阅读与向前分页、群聊 @成员快捷选择与文本发送、流式状态、错误提示与断线重连；
    私聊不显示成员 @ 快捷按钮。
- 不包含终端、Git、项目管理、机器人配置、群成员管理或远程通用 RPC。
- 手机端只使用 MyGo、Go 标准库与轻量 DTO（`internal/mobilechat`）。
- 会话令牌与一次性配对码仅保存在进程内存中；断开连接或进程退出即丢失，需要重扫。

## 代码结构

| 路径 | 说明 |
| --- | --- |
| `cmd/android/main.go` | Android 入口：创建隐藏窗口视图并注册前后台事件 |
| `cmd/android/app.go` | 扫码配对、会话、轮询生命周期、发送与翻页状态机（单 UI 线程） |
| `cmd/android/scan_camera.go` | 相机权限与 MyGo `plugins/camera` 预览会话封装 |
| `cmd/android/view.go` | 飞书式单栏界面：底部消息/通讯录/我的、扫码入口/扫码页、首页筛选列表、群聊话题（验收筛选）、新建话题、群聊/私聊对话（验收条、验收详情面板、工具摘要、关联话题）与消息气泡 |
| `cmd/android/mygo.json` | 独立 MyGo 应用配置（包名 `com.codebay.chat`，ABI `arm64`） |
| `cmd/android/android.mod` / `android.sum` | 独立的 Go 模块文件，固定 MyGo `v1.0.0-beta.17` |
| `internal/mobilechat` | 纯逻辑包：端点校验、配对二维码解析与兑换、HTTP 客户端、聊天状态合并、轮询退避 |
| `scripts/build-android.sh` | 构建 arm64 APK，并检查本机 Android 工具链 |

桌面端配套改动位于主 App 的 `internal/app/pairing_ui.go`（侧栏入口、悬浮面板与
本地 daemon RPC 调用）与 `internal/settings/schema.go`（非敏感端口配置）。

## 桌面端配对入口（主 App）

1. 在 CodeBay Go 主窗口左侧活动栏点击手机图标（“手机配对”），打开与“后台服务”
   同款的侧栏悬浮面板。
2. 打开面板即通过本机 daemon 启动配对服务：自动发现并校验本机 Tailscale IPv4，
   默认监听端口 `8787`，立即生成并显示一次性二维码；无需在终端启动独立程序，
   也无需手动生成或输入令牌、地址或 URL。
3. 面板展示当前状态（启动中/等待扫码/已过期/已配对/未启动/不可用）、剩余有效期
   （120 秒倒计时）、监听地址与已配对设备数；点击“刷新二维码”会立即废止旧码并
   生成新码。
4. 面板底部可配置**监听端口**（默认 `8787`，范围 `1–65535`）；点击“应用”后只把
   端口写入普通设置项 `pairing.port`，并重新启动配对服务。非法端口在本地拦截，
   不发送 RPC。
5. 面板提供“刷新二维码”与“关闭”；点击关闭按钮、点击面板外、按 `Esc`、切换到
   “后台服务”或配额浮层、或退出 App 时，都会立即停止配对服务并撤销尚未使用的
   二维码。App 退出时会等待本机 daemon 完成 stop（正常立即返回，极端等待上限约 4 秒）。
6. 关闭配对面板只停止配对监听并撤销未用码，已配对会话令牌保留在 daemon 内存中，
   手机可继续连接；daemon 重启后令牌清空，手机需重新扫码。
7. 仅主 App 管理的本机 daemon 支持启动配对服务；远端 SSH、独立 daemon 或非本机
   模式的方法会返回 `invalid_request`，面板显示本地化错误提示而不回显 daemon 原始
   文本。面板只按错误码本地化，不展示 daemon message。

本地 IPC 契约（与 daemon 端一致）：

| 方法 | 参数 | 说明 |
| --- | --- | --- |
| `chat.pair.start` | `{"port":8787}` | 启动监听并生成一次性码；同端口运行中幂等，换端口先停旧再启新 |
| `chat.pair.snapshot` | `{}` | 读取当前状态与剩余时间 |
| `chat.pair.refresh` | `{}` | 废止旧码并生成新码，仅运行中有效 |
| `chat.pair.stop` | `{}` | 撤销未用码并关闭监听，幂等 |

成功结果均为同一快照结构：`state`（`empty`/`active`/`expired`/`paired`）、
`running`、`endpoint`、`paired_devices`，仅 `active` 时附带 `payload`、
`expires_at`、`remaining_ms`。`payload` 只在 UI 内存中用于生成二维码位图，随后即
从快照清除，不写入日志、剪贴板、设置、文件或 URL。

## 扫码配对流程

1. 在 CodeBay Go 主 App 左侧栏点击“手机配对”，等待悬浮面板显示一次性二维码。
2. 手机与电脑端加入同一 Tailscale 网络；打开 CodeBay Chat，点击“扫码配对”。
3. 首次进入扫码页会请求相机权限；授权后显示取景预览。
4. 将电脑端二维码放入取景框。识别成功后立即关闭相机并展示“正在配对…”，
   自动向二维码中的 Tailscale 地址兑换会话令牌，成功即直接进入群列表。
5. 若二维码无效、过期或已被使用，配对失败并提示重新扫码；电脑端可刷新二维码，
   手机点“重新扫码”再扫。写入类请求（配对、发送消息）均不会自动重试。
6. 扫码页可随时“取消扫码”返回；取消、拒权、切到后台或离开页面都会及时释放相机。

失效与重扫规则：

- 一次性码默认有效期 120 秒；电脑端刷新二维码或关闭配对面板会使旧码失效。
- 已配对会话内网络中断/桥接暂时不可达（如 HTTP 403）时继续退避轮询并自动重连，
  **不需要重新扫码**，草稿和已加载消息保留。
- 已配对会话收到 HTTP 401（令牌失效，例如后台服务重启；会话令牌只存 daemon
  内存）时停止轮询并提示重新连接，点击后断开并清除内存令牌，回到根页重新扫码。
- 用户主动“退出连接”或手机进程结束后，内存令牌丢失，需要重新扫码配对。

## 界面与交互

- 根页面只有“扫码配对”入口与说明，无地址/端口/令牌输入框或粘贴入口。
- 配对成功后默认进入“消息”首页（`/groups`）：可一键刷新群聊、私聊、通讯录与话题；顶部
  筛选 chips 为全部/群聊/私聊/话题；会话卡片采用圆角头像 + 标题/副标题/标签。底部导航
  切换消息、通讯录、我的，切换标签会重置到该栏根页面。
- 通讯录页（`/contacts`）分为群组与成员两段；点击成员调用 `POST /v1/dms`，在途期间忽略
  重复点击并显示“正在打开私聊…”，失败保留在当前页并展示脱敏错误，不自动重试；已有私聊
  直接打开缓存会话。
- 我的页（`/me`）显示连接状态与统计，提供刷新通讯录与断开连接。
- 相机权限：未决定时请求；被拒绝时展示“打开系统设置”“重试”；
  系统受限时提示无法扫码并提供“重试”；相机启动失败或权限查询不可用时展示通用
  错误与“重试”。所有失败状态均有明确文案，不展示二维码原文或凭据。
- 单栏路由栈（`ui.Router` + `SystemStack`）：扫码页 → 消息/通讯录/我的 → 话题 → 对话，
  或通讯录 → 私聊对话；系统返回键/手势逐层返回。在非系统栈环境（如桌面测试）下显示自绘
  返回按钮。
- 话题列表：标题行显示机器验收徽章（PASS/FAIL/验收中，无结论时不显示），下方按
      全部/PASS/验收中/FAIL 显示计数并支持筛选；筛选无结果时给出空态与“查看全部”，会话切换、
      断开或重新配对会重置筛选与面板状态。验收徽章与计数来自桥接白名单摘要，不包含原始日志。
- 对话页：顶部状态条（离线/重试、暂停刷新、令牌失效、刷新中），话题有完成标准/验收
  信息时显示验收条（完成标准去重前缀、验收徽章与“验收详情”按钮）；验收详情面板只展示
  脱敏结论、完成标准、机器验收命令与时间，底部固定“返回话题讨论”“关闭”按钮，
  面板内滚动绑定持久化 `ScrollState`。消息气泡区带圆角头像与
  气泡（`user` 靠右、`member` 靠左、`system` 居中），非用户消息显示 `@handle` 与本地时间；
  工具调用显示“已调用 N 项工具 · 耗时”折叠按钮，展开后只列出工具名、类型、状态与耗时，
  不展示命令、输出、调用 ID 或日志；消息锚定的话题显示“关联话题：<标题>”按钮可直接跳转。
  流式状态徽标（`running` 显示“回复中…/Replying…”，`failed`、`canceled` 各有提示）。
  群聊/私聊复用同一对话页，标题分别显示“群名 · 话题”或“成员名 · 私聊”。
- 输入区：群聊显示成员快捷 `@handle` 按钮，点击在草稿末尾追加 `@handle `，多行输入框
  高亮已输入的 `@handle`；私聊不显示成员快捷按钮，但发送流程与防重复提交一致；发送按钮在
  请求进行中禁用并显示“发送中…/Sending…”。
- 翻页：消息按 ID 升序展示最近 50 条；`has_more` 为真时顶部显示“加载更早消息”，
  加载后保持当前视口位置。
- 断档补齐：每次刷新除取最近一页外，若新页最早 ID 仍高于本地已知最新 ID（例如后台
  期间新增超过 50 条），会用 `before` 向前逐页补拉到已知边界，再按 ID 去重合并；
  已向前翻页的底部边界状态保持不变。任一分页失败或请求被取消则整批丢弃，下次轮询
  从头重试，不留下部分缺口，也不改变已知边界。后续最新窗口不会因自身的
  `has_more=true` 重新打开已确认到底的底部边界。
- 排序与防串话：消息按 ID 合并；每个话题单独的状态视图模型，旧请求/旧话题/旧扫码
  回调通过会话代次、轮询序号与扫码代次丢弃，不会串到当前对话或新会话。
- 发送保护：写入不自动重试；同一时间只允许一个发送请求在途；失败时保留草稿并
  显示错误，再次点击发送即重试同一文本；成功后仅当草稿未被改动才清空。
- 错误区分：配对接口 401 统一提示配对码无效/过期/已用并重新扫码；已配对会话内
  仅 HTTP 401 视为令牌失效并停止轮询，HTTP 403（例如桥接暂时查不到对端 Tailscale
  节点）属于可恢复错误，继续按退避轮询、显示连接中断与“重试”，不清空草稿。
- 刷新：前台约 2 秒轮询（`DefaultPollInterval`），失败按 1x/2x/4x… 退避至 16 秒
  （`DefaultMaxBackoff`），恢复成功后重置；后台（`Power.OnSuspend`）停止轮询并
  释放相机、显示“已暂停刷新”，回到前台（`Power.OnResume`）立即补拉一次。
- 布局：单栏布局，窗口自动避让状态栏、挖孔与软键盘（Android `adjustResize`）；
  所有滚动区绑定持久化 `ScrollState`，切换页面后保留滚动位置；颜色取自
  `style.Palette`，跟随系统深浅色。

## 配对契约与安全边界

- 配对服务由本机主 App 的 daemon 提供，只监听校验通过的 Tailscale IPv4:端口；
  二维码原文只存在于主 App UI 内存与 daemon pairing 内存，不进入日志、剪贴板、
  设置、文件或 URL。
- 二维码内容为 UTF-8 纯 JSON，最长 512 字节：

  ```json
  {"type":"codebay.chat.pair","v":1,"endpoint":"100.64.0.1:8787","code":"<43 字符一次性码>"}
  ```

  手机端严格校验：单对象、恰好四个字段、无重复/未知字段/尾随数据；`type` 精确为
  `codebay.chat.pair`；`v` 必须为整数 `1`；`endpoint` 只接受 Tailscale IPv4
  （`100.64.0.0/10`）+ 端口；`code` 为 `crypto/rand` 32 字节的无填充
  base64url 编码（恰好 43 字符）。任何不符合的二维码都按无效处理，错误不包含原文。
- 扫码后只向该地址发送一次 `POST /v1/pair`：`Authorization: Bearer <一次性码>`、
  `Content-Type: application/json`、正文 `{}`；不自动重试、不改用其他地址。
- 成功响应必须为 HTTP 200、`Cache-Control` 含 `no-store`（大小写不敏感），
  响应体为仅含 `token` 字段的 JSON 对象，且 `token` 为 64 字符小写十六进制
  （独立随机 32 字节会话令牌）。其他状态码、缺失 `no-store`、多余/重复字段、
  非 64 位小写 hex 均拒绝。
- 配对码/会话令牌/二维码原文均不进入 URL、日志、剪贴板、文件、仓库或错误提示；
  错误信息会脱敏当前会话令牌、显式传入的配对码、`Bearer` 凭据及 64 位 hex / 43 字符
  token 形态串，并限制长度。
- 地址只接受 `ip:port` 形式的 Tailscale IPv4（`100.64.0.0/10`）加端口；拒绝域名、
  路径、查询串、IPv6、端口 0 或越界。
- 禁用系统代理（`Proxy: nil`），不跟随重定向（3xx 直接作为错误返回）。
- 聊天请求使用会话令牌作为 `Authorization: Bearer <token>`，令牌只接受 32–512 位
  可打印 ASCII 字符；配对接口只接受一次性码，二者不能互换使用。
- 响应体大小、错误文本长度均有限制（见 `internal/mobilechat/dto.go`）。
- 相机权限由 MyGo `plugins/camera` 插件声明并合并到 Android Manifest；应用只在扫码页
  前台持有相机，识别成功、取消、离开扫码页、后台挂起或应用关闭时调用 `Destroy()`
  释放。扫码回调带代次校验，多帧重复识别只提交一次。

## Android 权限说明（以当前构建实测为准）

对最新构建的 `codebay-chat-0.1.0.apk` 执行 `aapt2 dump permissions` 实测声明（与上一版
权限集合一致）：

| 权限 | 来源/用途 |
| --- | --- |
| `INTERNET` | 通过 Tailscale 访问本机 daemon 的配对/聊天 HTTP 接口 |
| `ACCESS_NETWORK_STATE` | MyGo 运行时网络状态 |
| `POST_NOTIFICATIONS` | MyGo 运行时声明 |
| `CAMERA` | MyGo `plugins/camera` 扫码预览与识别（仅扫码页使用，运行时请求授权） |
| `FOREGROUND_SERVICE` | MyGo 相机插件/AndroidX Camera 依赖声明 |
| `com.codebay.chat.DYNAMIC_RECEIVER_NOT_EXPORTED_PERMISSION` | AndroidX 自动生成的签名级内部权限（非运行时授权） |

未声明存储、位置、通讯录、麦克风等额外权限；通知/相机拒绝不影响其他权限说明，
但拒绝相机权限将无法扫码配对。

## 构建

### 工具链要求

- Go 1.27.3+（`GOTOOLCHAIN=auto` 可自动切换工具链）。
- 已验证的 MyGo `v1.0.0-beta.17`（已写入 `cmd/android/android.mod`，不修改桌面
  端 `go.mod`）。
- Android SDK（Platform 36、Build-Tools 35.0.0）、Android NDK r28c
  （`28.2.13676358`，含 LLVM/clang 19.0.1）、JDK 17。
  可用 `ANDROID_HOME` / `ANDROID_NDK_HOME` / `JAVA_HOME` 指定位置，默认查找
  `$HOME/Library/Android/sdk` 下的 `platforms` 与 `ndk/*`。

### 构建命令

```bash
JAVA_HOME=<JDK 17 目录> \
ANDROID_HOME=<Android SDK 目录> \
ANDROID_NDK_HOME=<Android NDK r28c 目录> \
./scripts/build-android.sh
```

脚本等价于在 `cmd/android` 目录执行：

```bash
GOTOOLCHAIN=auto GOFLAGS=-modfile=$PWD/android.mod go tool mygo build -platform android/arm64
```

产物位于 `cmd/android/dist/android/codebay-chat-0.1.0.apk`（同目录还会生成 `.aab`）；
`.mygo/` 与 `dist/` 均为本地产物，不提交到仓库。未配置签名 keystore 时 MyGo 使用
调试密钥签名（当前核验为 APK Signature Scheme v2 调试签名）。

脚本缺少 SDK 或 NDK 时会退出。首次构建时，Gradle 可能下载依赖，并根据已有许可向共享 SDK 补装 Build-Tools 35.0.0。

用 MyGo `plugins/camera` 后根模块（beta.14）与 Android 独立模块（beta.17）的
`permissionflow.Status` 常量存在差异；`cmd/android/scan_camera.go` 通过状态的
字符串表示做兼容映射，使两个模块都能编译。

### 测试

```bash
GOTOOLCHAIN=auto GOFLAGS=-modfile=$PWD/cmd/android/android.mod \
  go test ./internal/mobilechat \
  -run 'TestParsePairQR|TestValidatePairCode|TestPair|TestNewClient|TestGroupsRequest|TestApplyLatest|TestOlderPaging|TestDMs|TestContacts|TestOpenDM|TestManageDMs' \
  -count=3

GOTOOLCHAIN=auto GOFLAGS=-modfile=$PWD/cmd/android/android.mod \
  go test ./cmd/android \
  -run 'TestPairing|TestCamera|TestSuspendCancels|TestChatFlow|TestOlderPaging|TestSendFailure|TestSessionUnauthorized|TestOfflineReconnect|TestSuspendResume|TestSwitchTopics|TestNewTopicFlow|TestDisconnect|TestEnglish|TestMention|TestFetchLatest|TestResumeCatchUp|TestForbidden|TestHomeAggregates|TestContactsOpens|TestOpenDM|TestMeTab|TestHomeRefresh|TestDMHelper|TestTopicsFilterVerifySheetToolsAndThreads' \
  -count=3
```

- `internal/mobilechat`：端点校验、配对二维码严格解析与非法输入拒绝、配对请求
  鉴权头/正文/不跟随重定向/`Cache-Control: no-store`/会话令牌格式/错误脱敏、
  HTTP 客户端分页参数、状态合并与底部边界、轮询退避；`dm_test.go` 覆盖
  `GET /v1/dms`、`GET /v1/contacts`、`POST /v1/dms`（handle 不进入 URL、校验先于网络、
  失败不重试、非法响应拒绝）与 Manager 的 DM/联系人副本隔离。
- `cmd/android`：`ui.Tester` + 假 `chatAPI`/假配对驱动/假相机/假权限，覆盖扫码入口
  无手输控件、相机权限拒绝/受限/授权/启动失败、有效二维码自动配对进入群列表、
  无效二维码需重扫、配对失败不自动重试且可重扫、多帧重复与旧扫码回调丢弃、
  非法会话令牌拒绝、错误脱敏、配对后群列表 401 清理会话、相机在取消/返回/后台
  及时释放、挂起取消在途配对；以及原有群聊回归：群聊/话题切换、消息阅读、流式
  状态更新、@选择与发送、向前分页、失败保稿与防重复提交、会话内 401 提示重连、
  403 可恢复与保稿、离线自动重连与手动重试、前后台暂停/恢复补拉（含超过一页的
  断档补齐与非连续 ID、失败重试、取消）、跨话题防串话、新建话题、断开清除令牌、
  英文语言与深色主题、@高亮范围；本次新增 `feishu_test.go` 覆盖首页聚合与四类筛选、
  通讯录打开私聊并发送（复用已有 DM 不再 POST）、在途重复点击只写一次、私聊入口失败
  脱敏且不自动重试、我的页统计与断开、断开时丢弃在途 OpenDM 响应、目录刷新失败保留会话；
  `TestTopicsFilterVerifySheetToolsAndThreads` 覆盖话题验收筛选、完成标准去重、`@handle`/时间、
  工具摘要折叠展开、验收详情面板与关联话题跳转。

## 安装与使用

1. 打开 CodeBay Go 主 App，点击左侧活动栏的“手机配对”图标，悬浮面板会启动本机
   daemon 配对服务并显示一次性二维码（无需在终端启动独立桥接程序，也无需手动生成
   或输入令牌）。可在面板中配置端口（默认 8787）。
2. 手机与电脑端加入同一 Tailscale 网络。
3. 安装 APK（例如 `adb install cmd/android/dist/android/codebay-chat-0.1.0.apk`），
   打开 CodeBay Chat。
4. 点击“扫码配对”，首次使用时允许相机权限，扫描电脑端主 App 面板中的二维码。
5. 配对成功后自动进入“消息”首页：选择群聊 → 选择或新建话题 → 阅读消息、点成员按钮
   插入 `@handle`、输入内容后点击“发送”；或点底部“通讯录” → 点击成员发起私聊 →
   输入内容发送。点“我的”可查看连接状态、统计并断开连接。
6. 电脑端二维码过期可在面板点击“刷新二维码”后重新扫码；关闭面板会停止配对并
   撤销未用码。断网时对话页顶部显示连接中断，恢复后自动重连，也可点击“重试”。
   **不要在电脑端或手机端打印、截图或转发二维码/令牌。**

## 验证状态与已知限制

- 上一轮群聊版本已验证（本地定向测试，假服务/假设备）：`internal/mobilechat` 与
  `cmd/android` 原用例连续三轮全部通过；`gofmt` 无差异；Android 独立模块与根模块
  `go build` / `go vet` 通过；`make build` 通过。
- 话题验收、工具摘要与关联话题改造已通过（本地定向）：`internal/chatbridge` 新增
  `TestSanitizeTopicAndMessageWhitelist` 并更新话题/消息白名单用例；`internal/mobilechat`
  新增 `TestTopicsAndMessagesDecodeMetadata` 与 `TestEqualMessagesIncludesMetadata`；
  `cmd/android` 新增 `TestTopicsFilterVerifySheetToolsAndThreads`；三者对应定向用例均
  `-count=3` 通过，根模块 `go build ./...` / `go vet ./...` / `make build` 通过，
  `gofmt -l` 无输出；APK 用 NDK r28c + JDK 17 + MyGo beta.17 重新构建成功并核对权限/签名
  （见下）。
- 上一轮群聊+话题+私聊改造已通过（本地定向，单轮）：`go test ./cmd/android -count=1`
  （原有 29 项 + 新增 7 项）、`go test ./internal/mobilechat -count=1`（含新增 6 项 DM/联系人
  用例）、`go test ./internal/chatbridge -count=1`；`gofmt` 无差异；APK 用 NDK r28c + JDK 17
  + MyGo beta.17 重新构建成功（见下）。
- 桌面端主 App 配对入口（本地定向测试，假 daemon/假时钟）：`internal/app` 的
  `TestPairing*` 覆盖 RPC 包装与参数、端口默认/边界与持久化、打开即按配置端口启动、
  二维码/倒计时/状态/设备数展示、刷新替换与旧回调代次丢弃、轮询状态转换、端口校验
  与应用、刷新回退启动、错误脱敏、按钮/点外部/Escape/互斥浮层/退出停止并撤销；
  `internal/settings` 覆盖 `pairing.port` 默认 8787、写入与类型校验；上述用例均以
  `-count=3` 通过，`go build` / `go vet` / `make build` 通过。
- 已构建并核验 APK（本地 NDK r28c + JDK 17 + MyGo beta.17）：
  - 文件：`cmd/android/dist/android/codebay-chat-0.1.0.apk`（约 16.8 MB，未提交）
  - 包名 `com.codebay.chat`，版本 0.1.0（versionCode 1），minSdk 26
  - ABI：`arm64-v8a`（`libmygoapp.so`、AndroidX 相机 JNI 库）
  - 权限：见上方“Android 权限说明”
  - 签名：APK Signature Scheme v2，Android Debug 证书
- 已通过 USB 覆盖安装扫码调试包并核对安装包摘要。
- 尚未验证（需真机/模拟器与真实网络）：相机扫码权限流程、真实 Tailscale
  跨设备连接、主 App 面板 + daemon pairing listener 与手机的真实扫码联调、群聊与私聊
  收发/@回复/重连/分页的真机验收、通讯录/发起私聊的真机验收、真实二维码失效/刷新/撤销场景、进程退出后重扫、
  真实原生窗口交互。