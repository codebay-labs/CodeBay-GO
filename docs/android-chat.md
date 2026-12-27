# CodeBay Chat Android 客户端

基于 MyGo（beta.17）的 Android 群聊客户端，仅实现群聊的日常对话闭环。桌面端
daemon 仍持有 Store、Hub 与执行状态；手机端不运行 daemon，也不做数据库同步，
所有请求经 Tailscale 加密隧道访问桌面端独立启动的聊天桥接进程（`cmd/chatbridge`）。

## 范围

- 仅群聊：连接、群列表、话题切换/新建、消息阅读与向前分页、@成员选择与文本发送、
  流式状态、错误提示与重连。
- 不包含私聊、终端、Git、项目管理、机器人配置或远程通用 RPC。
- 手机端只使用 MyGo、Go 标准库与轻量 DTO（`internal/mobilechat`）。
- 令牌仅保存在内存中；断开连接即清除，不写入任何存储。

## 代码结构

| 路径 | 说明 |
| --- | --- |
| `cmd/android/main.go` | Android 入口：创建隐藏窗口视图并注册前后台事件 |
| `cmd/android/app.go` | 连接、会话、轮询生命周期、发送与翻页状态机（单 UI 线程） |
| `cmd/android/view.go` | 单栏逐层返回的界面：连接、群聊、话题、新建话题、对话 |
| `cmd/android/mygo.json` | 独立 MyGo 应用配置（包名 `com.codebay.chat`，ABI `arm64`） |
| `cmd/android/android.mod` / `android.sum` | 独立的 Go 模块文件，固定 MyGo `v1.0.0-beta.17` |
| `internal/mobilechat` | 纯逻辑包：端点/令牌校验、HTTP 客户端、聊天状态合并、轮询退避 |
| `scripts/build-android.sh` | 构建 arm64 APK，并检查本机 Android 工具链 |

## 界面与交互

- 单栏路由栈（`ui.Router` + `SystemStack`）：连接 → 群聊 → 话题 → 对话；
  系统返回键/手势逐层返回。在非系统栈环境（如桌面测试）下显示自绘返回按钮。
- 对话页：顶部状态条（离线/重试、暂停刷新、令牌失效、刷新中），消息气泡区
  （`user` 靠右、`member` 靠左、`system` 居中），流式状态徽标
  （`running` 显示“回复中…/Replying…”，`failed`、`canceled` 各有提示）。
- 输入区：成员快捷 `@handle` 按钮，点击在草稿末尾追加 `@handle `；多行输入框
  高亮已输入的 `@handle`；发送按钮在请求进行中禁用并显示“发送中…/Sending…”。
- 翻页：消息按 ID 升序展示最近 50 条；`has_more` 为真时顶部显示“加载更早消息”，
  加载后保持当前视口位置。
- 断档补齐：每次刷新除取最近一页外，若新页最早 ID 仍高于本地已知最新 ID（例如后台
  期间新增超过 50 条），会用 `before` 向前逐页补拉到已知边界，再按 ID 去重合并；
  已向前翻页的底部边界状态保持不变。任一分页失败或请求被取消则整批丢弃，下次轮询
  从头重试，不留下部分缺口，也不改变已知边界。
- 排序与防串话：消息按 ID 合并；每个话题单独的状态视图模型，旧请求/旧话题的
  响应通过会话代次与轮询序号丢弃，不会串到当前对话。
- 发送保护：写入不自动重试；同一时间只允许一个发送请求在途；失败时保留草稿并
  显示错误，再次点击发送即重试同一文本；成功后仅当草稿未被改动才清空。
- 错误区分：仅 HTTP 401 视为令牌无效，停止轮询并提示重新连接；HTTP 403（例如
  桥接进程暂时查不到对端 Tailscale 节点）属于可恢复错误，继续按退避轮询、显示
  连接中断与“重试”，不清空草稿也不清除会话。
- 刷新：前台约 2 秒轮询（`DefaultPollInterval`），失败按 1x/2x/4x… 退避至 16 秒
  （`DefaultMaxBackoff`），恢复成功后重置；后台（`Power.OnSuspend`）停止轮询并
  显示“已暂停刷新”，回到前台（`Power.OnResume`）立即补拉一次。
- 布局：单栏布局，窗口自动避让状态栏、挖孔与软键盘（Android `adjustResize`）；
  所有滚动区绑定持久化 `ScrollState`，切换页面后保留滚动位置；颜色取自
  `style.Palette`，跟随系统深浅色。

## 安全边界

- 地址只接受 `ip:port` 形式的 Tailscale IPv4（`100.64.0.0/10`）加端口；拒绝域名、
  路径、查询串、IPv6、端口 0 或越界。
- 禁用系统代理（`Proxy: nil`），不跟随重定向（3xx 直接作为错误返回）。
- 每次请求带 `Authorization: Bearer <token>` 头；令牌只接受 32–512 位可打印
  ASCII 字符，不进入 URL、日志或错误提示（错误信息中对令牌做脱敏）。
- 响应体大小、错误文本长度均有限制（见 `internal/mobilechat/dto.go`）。
- HTTP 仅在已加密的 Tailscale 隧道内传输；实测 APK 声明 `INTERNET`、`ACCESS_NETWORK_STATE`、
  `POST_NOTIFICATIONS`、`FOREGROUND_SERVICE` 和签名级权限
  `com.codebay.chat.DYNAMIC_RECEIVER_NOT_EXPORTED_PERMISSION`。
  Android 13 及以上版本将通知权限列为运行时权限。群聊客户端不主动请求通知权限。

## 构建

### 工具链要求

- Go 1.27.3+（`GOTOOLCHAIN=auto` 可自动切换工具链）。
- 已验证的 MyGo `v1.0.0-beta.17`（已写入 `cmd/android/android.mod`，不修改桌面
  端 `go.mod`）。
- Android SDK（Platform 36、Build-Tools）、Android NDK（含 LLVM 工具链）、JDK 17。
  可用 `ANDROID_HOME` / `ANDROID_NDK_HOME` 指定位置，默认查找
  `$HOME/Library/Android/sdk` 下的 `platforms` 与 `ndk/*`。

### 构建命令

```bash
./scripts/build-android.sh
```

脚本等价于在 `cmd/android` 目录执行：

```bash
GOTOOLCHAIN=auto GOFLAGS=-modfile=$PWD/android.mod go tool mygo build -platform android/arm64
```

产物位于 `cmd/android/dist/android/codebay-chat-0.1.0.apk`（同目录还会生成 `.aab`）。
未配置签名 keystore 时 MyGo 使用调试密钥签名。

脚本在缺少 SDK 或 NDK 时提示并退出。首次构建时，Gradle 可能下载依赖，并根据已有许可向共享 SDK 补装 Build-Tools 35.0.0。

### 测试

```bash
GOTOOLCHAIN=auto GOFLAGS=-modfile=$PWD/cmd/android/android.mod \
  go test ./internal/mobilechat ./cmd/android -run '^Test' -count=1
```

- `internal/mobilechat`：端点/令牌校验、HTTP 客户端（`httptest` 假服务覆盖鉴权头、
  重定向拒绝、错误脱敏、分页参数）、状态合并、轮询退避。
- `cmd/android`：`ui.Tester` + 假 `chatAPI`，覆盖连接校验、群聊/话题切换、消息阅读、
  流式状态更新、@选择与发送、向前分页、失败保稿与防重复提交、401、403 可恢复
  与保稿、离线自动重连与手动重试、前后台暂停/恢复补拉（含超过一页的断档补齐与
  非连续 ID、失败重试、取消）、跨话题防串话、新建话题、断开清除令牌、
  英文语言与深色主题、@高亮范围。

## 安装与使用

1. 在桌面端启动聊天桥接进程（见桥接端使用说明文档），记下它绑定的 Tailscale
   地址与一次性生成的访问令牌。
2. 手机与桌面端加入同一 Tailscale 网络。
3. 安装 APK（例如 `adb install cmd/android/dist/android/codebay-chat-0.1.0.apk`），
   打开 CodeBay Chat。
4. 在连接页输入桥接地址（如 `100.x.x.x:8787`）与访问令牌，点击“连接”。
5. 选择群聊 → 选择或新建话题 → 阅读消息、点成员按钮插入 `@handle`、输入内容后
   点击“发送”。断网时顶部显示连接中断，恢复后自动重连，也可点击“重试”。

## 验证状态与已知限制

- 已通过：`internal/mobilechat` 与 `cmd/android` 的定向单测（假服务 + 假
  `chatAPI`，不依赖真实网络/设备）。
- 使用 NDK r28c 和 JDK 17 构建的调试 APK 已通过包名、权限、arm64-v8a、v2 签名和 16 KB 对齐检查。
- 未在模拟器或真机上运行；未与桌面端真实桥接进程联调；未验证真实 Tailscale
  网络下的群聊收发、@回复、重连与分页；未进行真机验收。
