# CodeBay-GO

CodeBay 的跨平台重写：**Go + mygo 原生 UI**，终端用 **libghostty-vt**（mygo `plugins/terminal`），
macOS / Windows / Linux 同一份代码。

和旧版 macOS app 可以同时安装、同时运行：不同的 bundle id（`com.codebay.go`）、
URL scheme（`codebay-go://`）、数据目录与 daemon socket，互不读写对方的文件。

## 跑起来

```sh
make run        # 起应用（先编到 .build-helpers/codebay，再运行它）
make test       # 全部测试
make build      # 打包当前平台到 build/<os>-<arch>/，窗口与 daemon 同一个二进制
make render     # 无窗口渲染截图到 /tmp/codebay-go-*.png
```

没有 make 时等价于：`export GOTOOLCHAIN=auto; MYGO_GHOSTTY_VT=/path/libghostty-vt.dylib go build -o .build-helpers/codebay ./cmd/codebay && .build-helpers/codebay`。
要编到一个**稳定路径**再跑：daemon 是同一个二进制加 `--daemon` 起的独立进程，`go run`
的临时可执行文件会随窗口退出一起消失，会话就跟着没了。

没设置 `MYGO_GHOSTTY_VT` 时，插件会去 user cache（`~/Library/Caches/mygo/natives/<sha256>/`）
找库，找不到会从 GitHub releases 下载。国内网络请先手动放好（见 `docs/ghostty.md`）。

打包：

```sh
make build              # = go tool mygo build
```

窗口和 daemon 是同一个可执行文件：`mygo.json` 不再列 `resources`，包里只有主程序
（macOS 在 `Contents/MacOS/CodeBay Go`）。应用启动时连不上 socket，就用自身路径加
`--daemon` detach 起一个独立进程，所以安装后不需要另装后台服务，也没有第二份产物
要签名。当前只按本机架构构建；macOS universal 包需要两种架构各编一个主程序。

## 架构

```
cmd/codebay        应用入口（mygo.App、窗口、Attach；--daemon 分流到 daemoncmd）
internal/daemoncmd 后台服务（PTY 与会话存活跨应用退出）
internal/app       状态 + 视图 + 会话注册（单包，按文件分面）
internal/{launch,agents*,git*,projects,tabs,settings,indexdb,files,ai,attention,...}
                   复用 Go 核心
```

- **终端**：每个标签一个 `terminal.Terminal`。本地模式由插件创建 PTY（Windows 走 ConPTY）；
  有 daemon 时程序在 daemon 里跑，界面用同一套 `terminal.Terminal` 做显示端
  （`Options.Conn` 喂 daemon 的字节流、输入与尺寸转回去），所以标题解析、搜索、选区都不变。
- **会话**：socket 是本应用自己的（macOS `~/Library/Caches/com.codebay.go/daemon.sock`），
  不会连旧版 app 的 daemon；启动时连它，没有就用自身二进制加 `--daemon` 起一个独立进程，
  起不来就退回本地进程。daemon 在时，退出可以「保留会话」，下次启动按
  `terminal-tabs.json` 里的 daemon 会话 id 直接 attach 回原屏。旧版 daemon 只做存在性检测与
  提示（共享数据文件时提醒你），不参与任何连接。
- **数据**：文件格式与旧版一致（`settings.json` / `projects.json` / `session-index.sqlite` /
  `terminal-tabs.json`），但落在本应用自己的目录：macOS `~/Library/Application Support/CodeBay Go`、
  Linux `~/.local/share/codebay-go`、Windows `%LOCALAPPDATA%\CodeBayGo`，单写者
  （`internal/paths`）。首次启动是空的，项目需要重新添加。

## 目录

| 文件 | 职责 |
|---|---|
| `app.go` | App 状态、启动装载、根视图、启动 action |
| `theme.go` | 调色板与尺寸令牌（唯一来源） |
| `rail.go` | 左栏：项目、会话、底部栏 |
| `terminal.go` | 中栏：标签条、终端、空态 composer |
| `dock.go` | 右栏四面：工作树 / 文件 / Git / shell |
| `preview.go` / `diff.go` | 阅读列：文件预览、Git 补丁 |
| `scan.go` | Agent 会话扫描（写索引） |
| `commit.go` | 暂存/提交/AI 生成提交信息 |
| `settings_*.go` | 9 页设置面板（含 Go 独有的「编辑器」页） |
| `palette.go` / `projects_ui.go` | ⌘K 命令面板、项目右键菜单与添加 |
| `platform.go` | 菜单、托盘、通知、深链、退出语义 |
| `floating.go` / `floating_model.go` | ⌥Space 悬浮窗：自己的项目/标签/抽屉/composer + 全局热键 |
| `mirror.go` | 同一会话的第二视图（悬浮窗用） |
| `daemon_client.go` / `daemon_transport.go` | daemon 客户端与显示端适配（spawn/attach/input/resize/ACK） |
| `i18n.go` | 中英文案（`t(中, 英)`）与语言解析 |
| `plugins.go` | `.codebayagent` 解析、7 项校验、粘贴/文件/https 导入 |
| `worktrees.go` / `branches.go` | 工作树与工作树组增删清理、分支面板与两阶段确认 |
| `icons.go` / `icon_names.go` | vscode-icons 文件图标与 Agent 图标 |
| `session.go` | 会话注册表（terminal 生命周期）、标题活动/注意判定 |

## 验证

```sh
go build ./... && go vet ./...
MYGO_GHOSTTY_VT=... go test ./internal/app   # 含真 shell 会话、设置、面板、平台用例
go run ./cmd/render                           # 渲染 /tmp/codebay-go-*.png 自查
```

## 已有

- 三栏布局、项目/会话索引、六个 Agent 的启动与恢复、会话扫描；工作区目录与子项目聚合
- **中英双语**：所有界面文案 `t(中, 英)`，设置里切换即时生效，跟随系统语言
- 终端：libghostty-vt（滚动回看、选区、⌘F 搜索、Kitty 键鼠、剪贴板、主题、连字）；
  daemon 模式下同一份显示端
- 标签：去序号、只显示当前项目过滤、关闭确认、重启/停止、失败横幅、自动滚到选中、
  `terminal-tabs.json` 持久化与恢复（daemon 在时 attach 回原屏）
- composer：多 Agent 一次启动、新建工作树开关、附件（拖入 / ⌘V 粘贴 / 选择，路径拼进首条消息）
- 阅读列：编辑器预览（语法高亮、行号、软换行、⌘F、:line 跳转；字体/字号/行高/制表符/行号样式/光标形状/
  空白字符/缩进参考线/括号自动闭合/自动保存均可在设置「编辑器」页调）、图片、CSV/TSV；diff 用编辑器 diff：
  并排/统一、行内高亮、hunk 导航、换行、**行批注**（持久化到 `diff-notes.json`）
- 代码编辑：多文件标签、未保存圆点、⌘S 保存；LSP（gopls / typescript-language-server / pyright 或 pylsp /
  rust-analyzer / clangd）提供补全、hover、⌘点击与 F12 跳转、诊断波浪线、⌥⌘L 格式化；服务器从 PATH 与常见
  安装目录自动探测；未安装时弹一次安装确认，同意后直接运行对应包管理器命令（无 npm 的 Python 环境回退到
  pip 的 pylsp），装完自动重新加载，之后也可从文件头「安装」按钮重试；clangd 需系统工具链，仅提示命令；
  跳转到项目外（GOROOT、node_modules 等）以只读标签打开；「编辑器」页可关闭语言服务
- Git：四区分组（冲突/已暂存/未暂存/未跟踪）+ 区头批量暂存/取消暂存、行菜单（预览/揭示）、
  提交框（已暂存计数、⌘↩、✨）；工作树与**工作树组**（多仓一条分支，全有或全无 + 回滚）；
  分支面板（检出/新建/重命名/删除/快进/Fetch，两阶段确认）
- 右栏宽度可拖并持久化；⌘K 面板（按项目最近会话 + 文件搜索）；左栏搜索与分页、运行中会话行
- AI：✨ 生成提交信息、composer 的 ✨ 改写首条提示、设置里的「测试连接」（温度/上限真正进请求）
- 自定义 Agent：JSON 粘贴 + **插件校验流水线**（7 项检查、粘贴/文件/https、安装即扫描）；字段保真
- 设置 9 页（写回同一份 settings.json），关闭的 Agent 不进 composer，可执行文件覆盖真正生效；
  「编辑器」页的排版设置同时作用于文件阅读器与 diff 视图
- 会话存活：daemon 在时 ⌘Q 可「保留会话并退出」，下次启动 attach 回来；工作树会话也进索引
- 悬浮窗（⌥Space）：独立的项目/标签/会话抽屉/composer，不再镜像主窗口
- 托盘、菜单（含 ⌘\ ⌥⌘R/G/T ⇧⌘D ⌘R ⌘. ⇧⌘K）、通知（可点击直达标签）、深链、关窗进托盘
- 文件图标（vscode-icons）+ Agent 图标；等待状态进标签与窗口标题
- GUI 从 Dock 启动时补全登录 shell 的 PATH（node、brew、fnm/nvm 等），Claude/Codex 的 hooks 不再报 command not found
- 首次启动自动启用已安装的 Agent（`agentSetupOffered` 记录后不再改），主窗口与悬浮窗的 composer 都只列已启用的
- Agent 解析会搜 fnm/nvm 的 node-versions 安装目录，pi 这类装在版本管理器里的命令不依赖某个 shell 的临时 PATH
- 单实例锁；GitHub Actions 三平台构建 + app 测试

## 还没做

- Windows/Linux 真机冒烟（CI 文件已写好，本机只验证了 macOS）。
- macOS universal 包仍是单架构（按构建机），需要时补第二架构的主程序。
- 远端/浏览器客户端（旧的 ipc/websocket 代码仍在仓库里，未接）。