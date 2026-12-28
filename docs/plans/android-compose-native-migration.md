# Android 客户端 Jetpack Compose 原生迁移方案

> 状态：已实施。WebView 渲染层已替换为 Jetpack Compose，配对、安全与相机逻辑保留在 Kotlin 层；以下为原迁移方案归档，当前实现见 `docs/android-chat.md`。

## 1. 现状与目标

现状是“Kotlin 外壳 + WebView 单页应用”：

- **Kotlin 层（安全与系统能力）**：`Bridge.kt` 已实现严格的二维码解析、一次性配对、会话令牌、禁用代理与重定向、1 MiB 响应上限；`MainActivity.kt` 已实现 CameraX 扫码、权限处理、生命周期和系统栏适配。
- **WebView 层（全部界面和业务状态）**：`assets/app.js`（574 行）负责轮询、分页、合并、发送、草稿、私聊创建、断线退避、401/重连状态；`assets/ui.js`（766 行）负责 12 个页面和 6 种浮层；`markdown.js` 与随包的 `markdown-it` 负责富文本；`avatar.js` 与 `style.css` 负责头像、图标、主题和响应式样式。

迁移目标：**用 Compose 完全替换 WebView 渲染层，保留并复用现有 Kotlin 配对、安全与相机逻辑**；协议、桌面端和 daemon 均不改动。

## 2. 目标架构

建议目录结构（包名仍为 `com.codebay.chat`）：

```text
com.codebay.chat/
  MainActivity.kt                 # 唯一 Activity，edge-to-edge + IME insets + BackHandler
  core/
    PairingPayload.kt             # 二维码严格校验（不再依赖 WebView 边界）
    Bridge.kt                     # 保留现有配对/令牌/HTTP，收敛为可注入 transport
    Transport.kt                  # 默认 HttpURLConnection，测试可替换
  data/
    Models.kt                     # Group/Member/Topic/Message/Conversation/Route
    ChatRepository.kt             # inbox/404 回退、分页拆片、断档补齐、游标校验
    ResponseParser.kt             # 严格 JSON 解析与错误脱敏
  session/
    ChatViewModel.kt              # StateFlow<ChatUiState> + 意图方法
    ChatUiState.kt                # 不可变状态：屏幕栈、会话、草稿、未读、离线/401
  ui/
    App.kt                        # 页面分发与浮层宿主
    theme/                        # 配色/字体/深浅色/系统栏
    components/                   # Avatar、Icon、Markdown、MessageItem、Composer、Sheet
    screens/                      # Connect/Scan/Pairing/Denied/Failed/Home/Contacts/Me/
                                  # Group/TopicChat/DmChat/NewTopic
  camera/
    QrAnalyzer.kt                 # 复用 zxing 解码
    CameraBinder.kt               # 单次扫码闸门、生命周期解绑
  markdown/
    Parser.kt                     # 纯 Kotlin 块级/行内解析
    Ast.kt
    Render.kt                     # AnnotatedString + 自定义表格/代码块布局
```

**状态与线程模型**

- 用 `ViewModel` 持有一份不可变 `ChatUiState`，全部状态变更只在主线程 `viewModelScope` 内完成，后台请求走 `Dispatchers.IO`。
- 用递增的 `generation` 或 `sessionId` 丢弃旧会话回调，替代当前 WebView 中的 `generation` 和 `owner !== state` 防护，避免取消或重连后旧响应串到新会话。
- 轮询、退避（1.25s 起翻倍至 16s）、前后台切换、分页拼接全部迁入 Kotlin，纯逻辑可做 JVM 单测。
- 凭据明文只保存在内存中的 `Bridge` 实例里；已实施版本通过 Android Keystore AES-GCM 加密后保存在应用私有 SharedPreferences 以支持应用重开自动重连，不写入 `SavedStateHandle` 或 DataStore；普通配置仅保留 `pairedBefore` 与 `theme`。
- `values/strings.xml` + `values-zh/strings.xml` 替代 JS 的 `navigator.language` 判断。

## 3. 关键模块迁移要点

| 模块 | 方案 |
|---|---|
| 配对与安全 | `Bridge.kt` 基本原样保留：严格四字段 JSON、Tailscale IPv4 校验、43 字符 base64url、单次 POST、200 + `no-store`、64 位小写 hex、禁代理/重定向、1 MiB 上限、错误脱敏。去掉 `@JavascriptInterface` 后攻击面更小。 |
| 相机与扫码 | 保留 CameraX + zxing。用状态机（`Idle/Requesting/Pairing/Denied/Failed`）+ `AtomicBoolean` 闸门确保一帧只触发一次配对；取消、拒权、进入后台、离开页面都解绑相机并递增 generation；失败不自动重试，返回扫码页重扫。 |
| 导航与页面 | 12 个页面：Connect、Scan、Pairing、Denied、Failed、Home、Contacts、Me、Group、TopicChat、DmChat、NewTopic；6 个浮层：群选择、新建菜单、私聊选择、群信息、私聊信息、取消配对确认。浮层用 `ModalBottomSheet`/`AlertDialog` 或自绘 sheet，返回键行为与当前 `goBack()` 对齐。 |
| 列表与聊天 | `LazyColumn` / `reverseLayout`；保留置顶、筛选、搜索、未读仅在内存、5 分钟时间分隔、话题跳转 chip、工具名称折叠、发送状态、思考中占位（沿用 `8dd3a2f` 的“无正文不渲染空白气泡”规则）。滚动位置、草稿、正在发送去重、加载更早消息、断档补齐按现逻辑迁移。 |
| 富文本 | 自研受限 Markdown 解析：标题、段落/换行、列表、引用、粗斜体、行内代码、围栏代码、表格、链接只作不可点击样式、图片只显示 alt 文本、原始 HTML 转义、`@提及` 高亮。不引入带 HTML/远程图片/可点击链接默认行为的第三方渲染库，安全边界与现有 `markdown.js` 一致；缓存沿用条数/体积上限思路。 |
| 头像与图标 | 复用现有构建任务同步的 `avatars/people.jpg`、`agents/*.svg`、`uiicons/*.svg`；在 Kotlin 中移植 `avatar.js` 的 FNV 哈希、配色、群头像预设、portrait 裁切、photo base64 逻辑。SVG 建议在构建期转为 Android VectorDrawable/`ImageVector`，避免额外运行时 SVG 渲染依赖。 |
| 主题与系统栏 | Compose 主题复刻当前 CSS 变量（浅色/深色），跟随系统或手动覆盖并持久化；`enableEdgeToEdge` + `WindowInsets` 处理状态栏、导航栏、输入法、挖孔；横屏与小屏遵循当前 `max-height:510px` 的紧凑规则。 |

## 4. 分阶段实施与成本

| 阶段 | 内容 | 预估（单人） |
|---|---|---|
| 0 预检与骨架 | 核实 Compose 依赖可获取（`org.jetbrains.kotlin.plugin.compose` 2.2.21、Compose BOM、activity/lifecycle Compose），加一个不替换正式入口的内部 Compose Activity 骨架并跑通构建 | 0.5–1 天 |
| 1 领域与安全层 | 抽出模型、`Transport`、`ChatRepository`、分页/拆片/合并/轮询/退避纯逻辑；保留现有 `Bridge` 并补 JVM 单测；此阶段正式界面仍走 WebView | 1.5–2 天 |
| 2 配对与相机原生流程 | Connect/Scan/Pairing/Denied/Failed 原生页面、权限、生命周期、单帧闸门、401 回退 | 1–1.5 天 |
| 3 设计系统与主界面 | 主题、字体、头像、图标、Tab、Home/Contacts/Me、6 个浮层、搜索筛选、草稿与未读 | 2–3 天 |
| 4 聊天页面 | Group/TopicChat/DmChat/NewTopic、消息列表、工具、话题 chip、输入框、提及、发送失败保留草稿、分页与断档 | 2.5–3.5 天 |
| 5 原生 Markdown | 解析器、AST、表格/代码块横向滚动、提及高亮、转义与安全性、渲染缓存、与现 `markdown-it` 输出对照的黄金用例 | 2–3 天 |
| 6 切换与清理 | 正式入口切到 Compose；删除 WebView、HTML/CSS/JS 与 `markdown-it`；重写仪器测试；更新 `docs/android-chat.md` 与构建脚本；APK 构建核验 | 1.5–2 天 |

合计约 **12–18 人日（2.5–4 周）**，主要不确定性在 Markdown 原生渲染的视觉还原和长消息性能。

## 5. 验证计划

- **JVM 单测**：二维码/响应严格解析、非法字段/重复字段/尾随数据、IP/端口/码/令牌校验、错误脱敏、401 清会话、分页拆片与游标校验、断档补齐、未读、退避、发送失败保留草稿。
- **Compose 仪器测试**（重写 `ChatCheck.kt`，用假 `Transport` + Compose 语义树）：多帧并发只发一次 `/v1/pair`、无效/过期/已用统一失败、取消/拒权/后台释放相机、旧回调不串会话、扫码成功进群列表、多轮发送/分页/话题/私聊/取消配对、思考中无空白气泡、Markdown 转义与表格/代码块、401 回登录页、重启后无凭据需重扫。
- **安全回归**：确认二维码原文、一次性码、会话令牌不进入日志、异常信息、剪贴板、设置、文件、URL；确认禁用代理与重定向、响应上限、无自动重试。
- **构建核验**：使用已配置 NDK 与 JDK17 构建 APK，检查 `build/android/CodeBay.apk` 内不再含 `assets/*.js`、`vendor/markdown-it.min.js`；对称验证多个屏幕尺寸与深浅主题。
- **单列未验项**：真机相机对焦、真实 Tailscale 跨设备配对与收发，仍需实机验收。

## 6. 风险与建议

1. **Markdown 是最大工作量与保真风险**：现有功能依赖 markdown-it 的表格、围栏代码、自动换行与转义行为。建议直接做受限子集并固化黄金用例，而不是追求完整 CommonMark；如果要求 100% 一致，成本需上浮。
2. **依赖下载与磁盘限制**：Compose 会引入新的 Maven 依赖，阶段 0 必须先确认 Gradle 缓存/网络可用；不得重复下载工具链，依赖不可得时应立即停下回报。
3. **过渡期双实现**：原生开发期间 WebView 版仍需可用。建议新界面先放在内部 Activity/测试入口，功能对齐后一次性切换并删除 WebView 代码，不长期并行维护两套 UI；迁移期间只修 WebView 版的 P0 缺陷。
4. **APK 体积**：Compose 运行时会使 debug APK 增大，需在阶段 0 先测一次基线，必要时评估启用 R8 或裁剪 material3 组件；不改变应用包名和现有数据。
5. **行为细节**：滚动定位、输入法避让、返回键、浮层关闭、系统栏颜色、通知刷新节奏容易产生回归，建议逐屏对照现有页面验收。

如果确认这个方向和成本，下一步可以从阶段 0 开始：先做依赖预检与 Compose 骨架，再按阶段 1 抽出数据与安全层。
