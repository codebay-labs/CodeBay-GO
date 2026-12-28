# CodeBay Android 客户端

Android 主构建入口为 `scripts/build-android.sh`。应用名与桌面端一致为 `CodeBay`，启动图标使用桌面端 `resources/icon.png` 的品牌图形作为自适应图标前景（去除桌面图标的白色圆角底与描边，按安全区居中缩放），背景为纯白，避免启动器上出现“图标内嵌图标”的二次白边。客户端为原生 Kotlin + Jetpack Compose 实现：CameraX 扫码、配对校验、HTTP 请求、页面、Markdown、头像与主题均由 Kotlin 原生绘制，APK 不再包含 WebView、HTML/CSS/JS 或 markdown-it。设计取自 `designs/codebay-mobile-prototype.html`，状态栏、导航栏和相机画面由设备提供。

## 代码结构

| 路径 | 说明 |
| --- | --- |
| `android/src/main/java/com/codebay/chat/MainActivity.kt` | 原生 Compose 入口与窗口配置 |
| `android/src/main/java/com/codebay/chat/Bridge.kt` | 配对校验、会话恢复校验与受限 HTTP 客户端 |
| `android/src/main/java/com/codebay/chat/KeystoreSessionStore.kt` | Android Keystore AES-GCM 加密保存会话凭据 |
| `android/src/main/java/com/codebay/chat/PinnedTls.kt` | 私网直连证书 SPKI SHA-256 校验与单连接 TLS SocketFactory |
| `android/src/main/java/com/codebay/chat/core/` | JSON 严格解析、模型、聊天仓库、状态机与 ViewModel |
| `android/src/main/java/com/codebay/chat/core/CacheStore.kt` | 应用私有目录的会话列表与消息页本地缓存（按端点分文件，上限 8 MiB） |
| `android/src/main/java/com/codebay/chat/core/LanDiscovery.kt` | 通过 Android NSD 发现局域网 `_codebay-chat._tcp.` 广告 |
| `android/src/main/java/com/codebay/chat/core/Routing.kt` | 传输抽象、线路状态、直连能力信息与自动直连匹配规则 |
| `android/src/main/java/com/codebay/chat/core/UpdateProxy.kt` | 应用更新代理来源、内置镜像顺序与 GitHub URL 重写规则 |
| `android/src/main/java/com/codebay/chat/core/UpdateService.kt` | 更新清单解析、镜像回退、摘要/签名/版本校验与 APK 下载 |
| `android/src/main/java/com/codebay/chat/core/AndroidApkInspector.kt` | 读取 APK 与已安装应用的包名、版本和签名摘要 |
| `android/src/main/java/com/codebay/chat/ui/` | Compose 页面、组件、主题、SVG 渲染、头像与相机预览 |
| `android/src/androidTest/` | 模拟 HTTP 响应的设备端 Compose 交互测试 |
| `android/src/test/` | 纯 JVM 单元测试（JSON、二维码、Markdown、头像规则） |
| `internal/chatbridge/` | 桌面端配对和聊天接口（含 Tailscale、局域网密码配对与中继可信转发） |
| `internal/lanmdns/` | 无第三方依赖的局域网 mDNS 广告与应答 |
| `internal/relay/`、`cmd/codebay-relay/` | 中继服务与桌面端出站隧道客户端 |

## 构建与安装

准备 JDK 17 或 21、Android SDK Platform 36 和对应的构建工具。可使用 Android Studio 自带的 JDK。首次构建需下载 Gradle 及 Compose 依赖。最低支持 Android 8.0。

```bash
scripts/build-android.sh
adb install -r build/android/CodeBay.apk
```

默认产物为本地调试签名 APK，包名 `com.codebay.chat`。旧版签名不同时 Android 会拒绝覆盖安装。桌面端执行 `make build` 后，使用新构建的应用和后台服务。已有后台服务若仍运行旧版本，需在电脑端重启该服务才能使用新接口。

### CI 打包与固定发布签名

`.github/workflows/android.yml` 在推送 `v*` Tag 或手动触发时打包 Android 客户端：运行 JVM 单元测试、构建 release 签名 APK、校验包名与 `versionName`、校验签名及固定证书指纹并上传工作流产物。同时生成固定清单 `android-update.json`（版本、版本码、APK 资产名、SHA-256 与更新说明），与 APK 一并上传。Tag 触发时会把 `CodeBay-<version>-android.apk`、其 `.sha256` 与 `android-update.json` 附加到对应的 GitHub Release；手动触发时若对应的 `v<version>` Release 已存在，也会自动附加，不存在则跳过并给出提示。

CI 使用固定的 release 签名证书，证书与口令保存在仓库 Actions Secrets 中：

`ANDROID_KEYSTORE_BASE64`（PKCS12 keystore 的 Base64）、`ANDROID_KEYSTORE_PASSWORD`、`ANDROID_KEY_ALIAS`、`ANDROID_KEY_PASSWORD`。密钥材料不得提交到仓库；请妥善备份，丢失后已安装的 release 版将无法覆盖升级。

工作流会校验 APK 签名证书的 SHA-256 指纹为 `26d1b908279404333246ec3aa7e958e38024c72a40dd291f8433577e458ab360`，避免误用其他证书。

本地构建 release 签名 APK 时，将 keystore 文件放在仓库外，并设置环境变量：

```bash
ANDROID_KEYSTORE_FILE=/secure/keystore.p12 \
ANDROID_KEYSTORE_PASSWORD=... \
ANDROID_KEY_ALIAS=... \
ANDROID_KEY_PASSWORD=... \
scripts/build-android.sh --release
```

产物仍为 `build/android/CodeBay.apk`。release 与 debug 签名不同，从旧调试包切换到 release 包时需要先卸载旧版；后续 release 包可覆盖升级。

## 定向验证

在单台专用模拟器或测试机执行。测试会启动应用，替换当前进程的网络响应。

```bash
scripts/build-android.sh assembleDebugAndroidTest
adb install -r build/android/CodeBay.apk
adb install -r android/build/outputs/apk/androidTest/debug/*apk
adb shell am instrument -w -e class com.codebay.chat.ChatCheck com.codebay.chat.test/androidx.test.runner.AndroidJUnitRunner
```

通过时输出 `OK (1 test)`。测试从程序生成的二维码图像开始，使用假 HTTP 响应驱动配对、群聊、话题、私聊、发送失败保留草稿、取消配对与 401，不验证真实相机对焦或跨设备 Tailscale 网络。纯逻辑回归可运行 `cd android && ./gradlew testDebugUnitTest`。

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
5. 关闭面板或切换浮层时撤销未使用的二维码。如果已有配对设备，桌面端继续监听同一端口，手机可正常收发消息。没有已配对设备时关闭监听。
6. 退出桌面应用时停止监听。重新打开桌面应用或重启本机后台后，已有设备自动恢复连接。旧版未保存的配对需在新版后台启动后重新扫码一次。
7. 仅主 App 管理的本机 daemon 支持启动配对服务；远端 SSH、独立 daemon 或非本机
   模式的方法会返回 `invalid_request`，面板显示本地化错误提示而不回显 daemon 原始
   文本。面板只按错误码本地化，不展示 daemon message。
8. 面板「网络连接」卡片可启用局域网配对（默认监听 `0.0.0.0:<端口+1>`，需设置
   8–128 位密码；密码只以 PBKDF2-SHA256 校验值保存在应用私有文件，不写设置项）
   并配置中继地址与共享密钥。启用局域网后 daemon 生成并持久化自签设备证书，以
   TLS 1.2 监听局域网端口，同时广播 `_codebay-chat._tcp.`（TXT 含设备编号、协议
   版本与证书公钥指纹）。手机在同一 Wi-Fi 下无需扫码即可在连接页选择电脑并输入
   密码配对；已通过中继配对的手机发现同一电脑后可自动切换到局域网直连。
9. 中继配置保存后桌面端主动向中继建立 WSS 出站隧道，无需公网端口映射或 VPN。
   中继地址可填 `https://<relay-host>`（共享密钥与中继端一致），二维码中的端点会
   变为 `https://<relay-host>/r/<电脑编号>`；中继断开时自动回退为 Tailscale 地址。
   配对弹窗提供复制完整中继地址与一次性配对码的操作，手机无需扫码也可手动填写。
10. 中继端可独立部署：`go build -o codebay-relay ./cmd/codebay-relay`，然后
    `CODEBAY_RELAY_KEY=<共享密钥> ./codebay-relay -listen :8787`（建议放在 HTTPS
    反向代理后，或通过 `-tls-cert`/`-tls-key` 直接启用 TLS）。中继只转发到电脑
    出站连接上的 `/v1/` 请求，不保存消息；传输在客户端与中继之间由 TLS 保护，
    中继进程本身可见明文请求体，因此共享密钥与中继主机需自行可信。

本地 IPC 契约（与 daemon 端一致）：

| 方法 | 参数 | 说明 |
| --- | --- | --- |
| `chat.pair.resume` | `{}` | 异步恢复已有设备的监听，不生成二维码，返回空对象 |
| `chat.pair.start` | `{"port":8787}` | 启动监听并生成一次性码；同端口运行中幂等，换端口先停旧再启新 |
| `chat.pair.snapshot` | `{}` | 读取当前状态与剩余时间 |
| `chat.pair.refresh` | `{}` | 废止旧码并生成新码，仅运行中有效 |
| `chat.pair.unpair` | `{"id":"device-id"}` | 仅通过本机 IPC 撤销指定设备的会话 |
| `chat.pair.stop` | `{}` | 默认撤销未用码并关闭监听。关面板传 `keep_paired=true`，保留已有设备的聊天连接 |

除恢复请求外，成功结果均为同一快照结构：`state`（`empty`/`active`/`expired`/`paired`）、
`running`、`endpoint`、`paired_devices`、`devices`，仅 `active` 时附带 `payload`、
`expires_at`、`remaining_ms`。`payload` 只在 UI 内存中用于生成二维码位图，随后即
从快照清除，不写入日志、剪贴板、设置、文件或 URL。

桌面端对已认证请求提供 `GET /v1/direct`，返回 `{"v":1,"id":"<设备编号>","direct":true,"tls_port":<端口>,"tls_fingerprint":"<64 位小写 hex>"}`；未启用局域网服务时 `direct` 为 `false`。旧桌面端没有此接口，手机保持使用中继/Tailscale。

## 查看与取消配对

- 手机「我的」显示当前电脑地址、配对和连接状态。短时断网时等待自动重连即可。配对成功后手机会用 Android Keystore AES-GCM 加密保存会话端点、令牌以及局域网 TLS 证书指纹，应用进程重新打开时自动恢复并尝试重连，无需重新扫码；局域网记录缺少或损坏指纹、或存储数据无法解密时禁止任何明文回退，清除失效凭据并在连接页提示重新配对（Tailscale 与中继配对保持兼容）；更换监听端点、撤销凭据或取消配对后需重新扫码。
- 电脑「手机配对」按授权记录列出手机地址、配对时间和最近访问时间。记录代表后台仍接受该会话，不能证明手机当前在线。每次扫码有独立的管理编号。同一手机重扫后可以按配对时间清理旧记录。
- 电脑可逐条点击「取消配对」并确认。手机「我的 → 取消配对」通过 `POST /v1/unpair` 仅撤销本机当前会话。电脑不可达时，选择「仅清除此手机」会丢弃本地凭据，仍需在电脑上撤销原记录。

## 扫码配对流程

1. 在 CodeBay Go 主 App 左侧栏点击“手机配对”，等待悬浮面板显示一次性二维码。
2. 手机与电脑端加入同一 Tailscale 网络并扫码，或同处一个局域网使用密码配对，
   或通过中继二维码扫码配对（二维码端点可以是 Tailscale IPv4:端口或中继 URL）。
   打开 CodeBay 后，连接页会自动发现局域网电脑；选择电脑并输入局域网密码即可
    免扫码配对，也可点击“扫码配对”。连接页还提供“手动配置中继”入口：可粘贴
    完整中继地址（`https://<host>/r/<设备编号>`），或分别填写服务器地址、设备
    编号与桌面上显示的 43 字符一次性配对码，无需相机或扫码。
3. 首次进入扫码页会请求相机权限；授权后显示取景预览。
4. 将电脑端二维码放入取景框。识别成功后立即关闭相机并展示“正在配对…”，
   自动向二维码中的端点兑换会话令牌，成功即直接进入群列表。
5. 若二维码无效、过期或已被使用，配对失败并提示重新扫码；电脑端可刷新二维码，
   手机点“重新扫码”再扫。写入类请求（配对、发送消息）均不会自动重试。
6. 扫码页可随时“取消扫码”返回；取消、拒权、切到后台或离开页面都会及时释放相机。

## 线路切换与手动配置中继

- 配对成功后，聊天仓库持有逻辑配对并决定每次请求的实际线路：局域网直连优先，
  其次中继或 Tailscale。通过中继/Tailscale 连接时，前台会读取 `/v1/direct` 并
  在局域网发现结果中只接受设备编号、协议版本、TLS 端口和证书指纹都匹配的电脑；
  设备名只用于显示，不用于认证。连接前先以该指纹校验 TLS 证书，再发送原有会话
  令牌并调用只读接口验证，验证通过后新请求改走局域网直连。
- 局域网直连断开时立即回退中继/Tailscale，只读请求最多补试一次；发送、创建
  话题、私聊与取消配对等写操作不会自动重试，结果未确认时保留草稿并提示检查。
  连续探测失败按 2 秒至 60 秒退避，网络变化会重置退避。后台不监听局域网发现，
  回到前台或网络变化时重新发现。直连失败回退后会重启发现并保留已匹配的局域网
  服务，即使 mDNS 没有新事件也会按退避重新探测。切换线路不会清空会话缓存或重建配对。
- 「我的 → 连接」显示当前实际线路（局域网直连、局域网、中继、Tailscale）以及
  回退原因。「我的 → 操作 → 手动配置中继」修改目标时会重新兑换一次性码；只有
  兑换并成功保存新会话后才原子替换原配对，保存失败会保留当前配对、连接与缓存并提示重试。
- 手动中继只接受无 userinfo、查询串、片段和路径穿越的 HTTPS 地址与合法设备
  编号；不接收或展示中继服务器共享密钥。扫码与局域网密码配对方式继续可用。

## 应用更新

- 「我的 → 应用更新」可手动检查稳定版本；应用在前台时每天自动检查一次，失败可
  重试。更新清单固定从 `codebay-labs/CodeBay-GO` 的
  `releases/latest/download/android-update.json` 获取，APK 使用清单中的
  `CodeBay-<version>-android.apk` 资产，二者都只接受 HTTPS。
- 更新代理与桌面端保持相同语义：默认 `auto` 依次尝试内置 GitHub 镜像
  （`gh-proxy`、`hk-gh-proxy`、`edgeone-gh-proxy`、`ghfast`）后直连；也可选择
  `direct` 或归一化的自定义 HTTPS 前缀（拒绝 userinfo、查询串与片段）。成功的
  镜像会被记住，后续查询与下载优先使用；镜像返回错误、HTML 拦截页或非安全重定向
  时切换下一候选。检查与下载都不携带任何聊天凭据或会话令牌。
- 只提示版本码高于当前安装包的版本。下载写入应用私有缓存目录，流式限制大小，
  校验 SHA-256、包名、目标版本码/版本名，以及更新包与已安装应用的签名证书一致；
  拒绝降级、错误摘要和签名不同的包。取消或失败会清理临时文件。校验通过后通过
  受限的 `FileProvider` 交给系统安装器；无安装权限时引导到系统设置授权，由用户
  确认安装。调试签名与正式签名不兼容时会明确提示，不会引导卸载或清除数据。

## 界面与交互

- 聊天气泡由 Kotlin 原生受限 Markdown 渲染器绘制标题、列表、引用、粗体/斜体、行内代码、围栏代码块和表格。消息中的原始 HTML 作为普通文本显示，Markdown 外部图片只显示替代文字，链接仅显示样式、不可点击也不触发外部导航；用户作为附件发送的图片由原生图片列表与全屏预览展示。代码块与宽表格可以横向滚动，解析结果带条数和体积上限缓存。
- @ 提及按当前群成员解析：快捷提及和草稿高亮使用成员姓名（有歧义时回退 handle），显示成员头像与选中态；点击或“回复 @”插入提及，再点一次取消。消息正文与页脚按成员令牌高亮，不再把普通 @ 文本误判为成员。成员卡片中的模型值递归去掉 JSON 引号和数组包装。
- 消息卡片显示 `#ID · HH:mm`、耗时、上下文 token 占用（圆环 + 百分比，点击查看 token 明细及自动压缩状态）与自动接力轮次；操作区提供复制、引用回复、回复 @。用户消息显示自己的头像；引用消息在正文和输入框上方显示引用卡片。
- 工具调用按桌面端样式聚合：头部显示读/改/执行/搜索/失败计数与总耗时，展开后按阶段展示每个工具的标题、类型、状态、耗时；可继续展开命令与输出（各自有复制按钮），支持上下文压缩节省提示。命令/输出由服务端裁剪后下发，缺失时回退旧版 `tool_names` 列表。
- 任务派发与协作状态消息（派发任务/验收/追加指令/完成/阻塞/待决/共享文件等）显示为轻量状态卡片，包含图标、徽标、发送者、详情与消息编号。
- 输入区支持选择图片（最多 4 张，自动缩小为最长边 1280 的 JPEG 并限制总大小 2 MiB），发送前显示缩略图与移除按钮；消息内的图片显示缩略图并可点击全屏查看。图片和引用随消息一并发送，失败时与草稿一起保留。

- 消息页支持置顶、搜索、群聊、私聊和话题筛选。首页数字表示本次会话中有新消息的会话数，未读标记仅在手机内存中维护，不同步桌面已读状态。
- 在「我的 → 外观」中选择跟随系统、浅色或深色，重启后保留选择。
- 通讯录和私聊选择器按档案 ID 合并同一个 Agent，优先进入已有私聊。各群保留自己的提及名称。
- 通讯录可进入群聊或选择已有成员发起私聊。桌面端按群组与成员 ID 查找已启用的成员，调用现有私聊创建逻辑，匹配时复用旧会话。手机无法指定工作目录、模型或权限。
- 群内可切换主消息和话题列表，查看验收状态、新建话题、引用回复、上传图片、按成员插入 @ 提及和发送文字。输入框旁的加号打开当前会话信息，回形针选择图片。服务端限制消息为 16 KiB，标题为 512 字节，手机还会限制消息 16000 字、标题 200 字。话题头像按桌面端类型显示（需求 sparkles、Bug、排查、常规/定时图标），首页话题标签同步显示类型。
- 成员头像使用电脑端的头像编号、照片或引擎图标，优先按发送者 ID 匹配。群头像支持图标、文字和照片。构建时从桌面资源目录复制预设头像与 SVG 图标，由原生 SVG 渲染器与 `people.jpg` 裁切显示。
- 手机端分页在桌面端序列化前只保留展示所需的白名单字段：正文、发送者、状态、时间、最多 20 个裁剪后的工具摘要、提及、引用、耗时、派发状态、数值上下文用量及压缩后的图片缩略图。大页从最新消息开始按 900 KiB 预算拆批，手机按游标自动取齐一页。单条正文超限时按 UTF-8 边界拆成最多 128 KiB 的片段，续传时校验消息 ID 和正文版本，防止拼接不同版本。工具命令/输出与图片均有固定上限，不传输调用 ID、工作目录、会话 ID、策略或错误详情。
- 对话按 ID 合并。每页最多 50 条，可向前加载。恢复连接时按游标补齐断档。发送与创建请求不会自动重试，发送未确认时保留草稿。
- 会话列表与每个会话最近一页消息会写入应用私有缓存（按端点隔离，整体上限
  8 MiB，工具命令/输出与图片附件不落盘）；重新打开应用或进入会话时先展示缓存
  再后台刷新，刷新成功后替换并回写缓存。取消配对、清除本机、HTTP 401 或重新配对
  时清空对应缓存。
- 前台聊天约每 2.5 秒轮询，列表约每 15 秒更新，断线时退避。HTTP 403 可恢复，HTTP 401 清除本机加密会话凭据并提示重新配对。应用进程重启会从加密存储恢复会话；退出连接或取消配对后需重新扫码。App 进入后台时暂停轮询，相机随生命周期解绑并释放。
- `GET /v1/inbox` 批量返回群组、话题及每个话题最新可见消息的前 120 个字符与时间。旧服务返回 404 时回退到分开的群组和话题请求。
- `POST /v1/dm` 仅接受 `group_id` 和 `member_id`，成功返回私聊频道 ID。`POST /v1/messages` 接受 `group_id`、`topic_id`、`text`、可选 `reply_to`（引用）与 `images`（最多 4 张，MIME 与 base64 严格校验，解码总大小不超过 2 MiB）。其他聊天请求沿用 `/v1/groups`、`/v1/topics` 和 `/v1/messages`。

## 配对契约与安全边界

- 配对服务由本机主 App 的 daemon 提供，Tailscale 监听只绑定校验通过的
  Tailscale IPv4:端口；启用局域网配对时另在私网地址的 `<端口+1>` 上监听，
  仅接受私网/回环来源且要求局域网密码。
  二维码原文只存在于主 App UI 内存与 daemon pairing 内存，不进入日志、剪贴板、
  设置、文件或 URL。
- 二维码内容为 UTF-8 纯 JSON，最长 512 字节：

  ```json
  {"type":"codebay.chat.pair","v":1,"endpoint":"100.64.0.1:8787","code":"<43 字符一次性码>"}
  ```

  手机端严格校验：单对象、恰好四个字段、无重复/未知字段/尾随数据；`type` 精确为
  `codebay.chat.pair`；`v` 必须为整数 `1`；`endpoint` 接受 Tailscale IPv4
  （`100.64.0.0/10`）+ 端口或 `https://<host>/r/<8–64 位编号>` 中继 URL；`code`
  为 `crypto/rand` 32 字节的无填充
  base64url 编码（恰好 43 字符）。任何不符合的二维码都按无效处理，错误不包含原文。
- 扫码后只向该地址发送一次 `POST /v1/pair`：`Authorization: Bearer <一次性码>`、
  `Content-Type: application/json`、正文 `{}`；不自动重试、不改用其他地址。
- 成功响应必须为 HTTP 200、`Cache-Control` 含 `no-store`（大小写不敏感），
  响应体为仅含 `token` 字段的 JSON 对象，且 `token` 为 64 字符小写十六进制
  （独立随机 32 字节会话令牌）。其他状态码、缺失 `no-store`、多余/重复字段、
  非 64 位小写 hex 均拒绝。
- 配对码、二维码原文与二维码图片不进入 URL、日志、剪贴板、普通文件、仓库或错误提示；
  会话端点、令牌与局域网 TLS 证书指纹仅通过 Android Keystore AES-GCM 加密后保存在
  应用私有 SharedPreferences（`allowBackup=false`），先同步写入成功后才替换内存中的
  当前连接，明文只存在于两端进程内存；取消配对、清除本机、HTTP 401 或重新进入扫码
  流程时立即删除。错误信息会脱敏一次性码与会话令牌，并限制长度。
- 扫码配对地址接受 Tailscale IPv4:端口或中继 URL；局域网密码配对只接受私网
  IPv4（`10/8`、`172.16/12`、`192.168/16`、`169.254/16`）、
  `*.local` 或 Tailscale 地址加端口；拒绝路径、查询串、IPv6、端口 0 或越界。
- 局域网密码配对：`POST /v1/lan/pair` 正文 `{"password":"..."}`，同一来源每分钟
  最多 5 次失败尝试，成功后返回与扫码一致的会话令牌。桌面端局域网监听使用
  TLS 1.2 与持久化自签设备证书；手机从 mDNS TXT 或 `/v1/direct` 获取证书公钥
  SPKI SHA-256 指纹后对本次连接做固定指纹校验，不合格或证书变化的电脑保持原
  中继/Tailscale 线路，不会向明文端口发送中继令牌。局域网配对必须持有有效指纹，
  恢复时若缺少或损坏指纹直接拒绝而不会降级为明文；旧版无指纹局域网配对需重新
  配对（Tailscale/中继不受影响）。`usesCleartextTraffic` 仅为兼容旧版局域网端点
  保留，新配对与自动直连均不自动降级为明文。
- 聊天请求的 `Bridge` 禁用系统代理和重定向，响应体最大 1 MiB，发送图片请求体
  最大 4 MiB；应用更新请求使用独立客户端，不携带聊天凭据，最多跟随 5 次且仅
  允许 HTTPS（本机回环地址除外）的重定向。一次性码和会话令牌只在 Kotlin 层处理，
  页面不能读取凭据或直接指定网络地址。工具命令/输出与图片附件只在已配对会话内
  明文传输并保存在手机进程内存，不写入文件、日志或剪贴板；图片选择与压缩在应用
  进程内完成，草稿图片仅在内存中保留。
- 相机仅在扫码时使用。拒绝权限后可从提示页打开系统设置或重试。应用进入后台时 CameraX 随生命周期暂停。
