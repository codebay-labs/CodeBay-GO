# 架构与开发说明

> 本文档记录 CodeBay Go 的架构、目录与底层实现细节；产品功能概览请阅读根目录 [README](../README.md)。部分「已有」清单可能滞后，以 README 与 [CHANGELOG](../CHANGELOG.md) 为准。

CodeBay Go 的跨平台重写：**Go + mygo 原生 UI**，终端用 **libghostty-vt**（mygo `plugins/terminal`），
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
- **手机扫码配对**：仅本机 App 管理的本机 daemon（`cmd/codebay --daemon`）可启动 daemon 内置的
  Tailscale HTTP 配对与群聊桥接服务；主 App 经本地 IPC 的 `chat.pair.{start,snapshot,refresh,stop}`
  控制，默认端口 8787；可选的回环 TCP/WebSocket 监听即使通过普通认证也拒绝这四个 RPC，
  只有本地 IPC 能管理配对或读取二维码。远端 SSH daemon、stdio daemon 和独立 `codebayd`
  不启动该监听。停止配对、`Serve` 异常退出或 daemon 退出都会撤销未使用配对码并关闭 listener，
  daemon 退出还会清空内存会话令牌。协议与安全细节见 [chatbridge.md](chatbridge.md)。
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
- **ACP 对话模式**：DeepSeek（`dsh --profile acp`）、OpenCode、OMP 等官方 ACP 入口在 CodeBay 自己的
  时间线里运行——流式回答、工具调用卡、计划、审批请求，重启后 `session/load` / `session/resume` 接回；
  在设置 → Agents → 详情页开启，默认仍走终端，两种模式随 Agent 切换
- 阅读列：编辑器预览（语法高亮、行号、软换行、⌘F、:line 跳转；字体/字号/行高/制表符/行号样式/光标形状/
  空白字符/缩进参考线/括号自动闭合/自动保存均可在设置「编辑器」页调）、图片、CSV/TSV；diff 用编辑器 diff：
  并排/统一、行内高亮、hunk 导航、换行、**行批注**（持久化到 `diff-notes.json`）
- 项目文件面板：按项目原有层级逐级展开（`internal` 下面先是子文件夹，点开才看到里面的文件），
  搜索时自动展开命中项所在层级；每个文件夹行右侧是它下面的文件数
- 代码编辑：多文件标签、未保存圆点、⌘S 保存、⌘W 关闭当前文件标签（关掉最后一个标签后阅读列留空页，左侧仍可开文件；只剩 diff 时关 diff，否则关会话标签）；LSP 覆盖 25 种常见语言（Go、TypeScript/JavaScript、Python、Rust、
  C/C++、Swift、Java、C#、Ruby、PHP、Kotlin、Lua、Zig、Haskell、Dart、Shell、YAML、JSON、HTML/CSS、Markdown、
  Vue、Svelte、Terraform、TOML；Python 用 pyright，没有 npm 时回退 pylsp）提供补全、hover、诊断波浪线、⌥⌘L 格式化；交互按 IntelliJ IDEA 默认键位：
  ⌘B（Windows/Linux Ctrl+B）与 ⌘点击跳转定义、F1 快速文档、⌘D 复制行/选区、⌘⌫ 删除行（Windows/Linux Ctrl+Y）、
  ⇧⌘↑/↓ 移动行、Tab/Enter 接受补全、Ctrl+Space 主动补全、Esc 关闭；⌘F 打开编辑器内的查找条
  （Enter/⇧Enter 上下一个、Esc 关闭）；⌘P 参数提示（输入 `(` 或 `,` 自动弹出）；
  ⌘点击声明处改为查看使用处（⌥F7 也可主动查找），⇧F6 重命名符号；文件刚打开、服务器还在启动时点的那一下会在
  服务就绪后自动补上；按住 ⌘ 时指针下的名字加下划线（同 IDEA）、划过名字立刻弹出原型/文档（光标变成手形，
  不必像普通 hover 那样等 0.6 秒）；每次查找的经过写进 `$TMPDIR/codebay-go-lsp.log`，状态栏也会写结果
  （找不到定义、服务器报错都在这里说明）；语言服务继承 GUI 环境，未设置 `GOTOOLCHAIN` 时补成 `auto`，
  这样 go.mod 要求比 PATH 里的 Go 更新时 gopls 仍能取到包元数据；
  点行号打开行号菜单 → 注解（Annotate）：行号左侧出现注解列，每行一个日期和作者，随滚动与代码
  对齐、保存后自动重读；hover 注解看提交时间/作者/摘要与短 hash，点注解行打开该提交的 diff，尚未提交的行
  不跳转；同一个菜单里再点一次关掉（项目外的只读文件没有行号菜单）；
  ⌥⌘←/→（Windows/Linux Ctrl+Alt+←/→）在跳转历史中后退/前进；
  编辑器底部一条状态栏：左边是 IDEA 式路径面包屑（`项目 › 目录 › 文件`，点目录打开 IDEA 式文件夹卡片：
  文件夹排在前、点文件直接打开、`↰ 上级` 可一路回到项目根，走进文件自身路径以外的文件夹也不会关掉卡片；
  按 ⌘K 仍是搜索面板并搜该目录），
  右边放语言相关的东西：语言名、「● gopls +3」（绿色实心＝就绪、黄色空心＝启动中，`+3` 是同一目录里别的项目
  正在跑的几个服务器）、服务器的错误/警告计数、
  缺服务器时的「安装」按钮，找不到定义也在这里说明；服务器从 PATH 与常见安装目录自动探测；打开已知语言的文件而服务器缺失时自动弹一次
  安装确认，同意后直接运行对应包管理器命令（npm / pip / go / gem / brew / rustup / dotnet；无 npm 的 Python
  环境回退到 pip 的 pylsp），装完自动重新加载，之后也可从状态栏「安装」按钮重试；Swift、Dart、clangd 这类
  没有一条包管理器命令的，弹窗给出可复制的安装方法（xcode-select --install 等）；跳转到项目外（GOROOT、node_modules 等）以只读标签打开，
  只读标签复用项目正在跑的语言服务，可继续 ⌘点击往下跳（不另起服务器），确实不能跳时状态栏写明原因；
  一个目录里装了多个项目时（比如 base/zhike/keban-pro 各有一份 go.mod），每个项目按自己的 go.mod、
  tsconfig.json、Cargo.toml 上下起自己的服务器，多模块仓库里的 `go.work` 算作一个；状态栏的「● gopls +N」
  点开是语言服务器卡片：每个服务器一行，名字、状态、语言与所属项目，行尾 ↻ 重启这一个、⚙ 进「语言服务」设置；
  状态栏「配置」直达设置「语言服务」页：开关语言服务、看每个内置服务器装没装并一键安装、复制装不了的命令，
  还能添加自定义服务器（命令/参数/扩展名/语言 ID，存进 settings.json 的 `lsp/servers`，按扩展名优先于内置）。
  重命名要求目标文件已保存；使用处列表按文件:行:列展示
- Git：四区分组（冲突/已暂存/未暂存/未跟踪）+ 区头批量暂存/取消暂存、行菜单（预览/揭示）、
  提交框（已暂存计数、⌘↩、✨）；工作树与**工作树组**（多仓一条分支，全有或全无 + 回滚）；
  分支面板（检出/新建/重命名/删除/快进/Fetch，两阶段确认）
- 右栏宽度可拖并持久化；⌘K 面板（按项目最近会话 + 文件搜索）；左栏搜索与分页、运行中会话行
- AI：✨ 生成提交信息、composer 的 ✨ 改写首条提示、设置里的「测试连接」（温度/上限真正进请求）
- 自定义 Agent：JSON 粘贴 + **插件校验流水线**（7 项检查、粘贴/文件/https、安装即扫描）；字段保真
- 设置 10 页（写回同一份 settings.json），关闭的 Agent 不进 composer，可执行文件覆盖真正生效；
  「编辑器」页的排版设置同时作用于文件阅读器与 diff 视图；「语言服务」页管理内置与自定义语言服务器
- 会话存活：daemon 在时 ⌘Q 可「保留会话并退出」，下次启动 attach 回来；工作树会话也进索引
- 悬浮窗（⌥Space）：独立的项目/标签/会话抽屉/composer，不再镜像主窗口
- 托盘、菜单（含 ⌘\ ⌥⌘R/G/T ⇧⌘D ⌘R ⌘. ⇧⌘K）、通知（可点击直达标签）、深链、关窗进托盘
- 文件图标（vscode-icons）+ Agent 图标；等待状态进标签与窗口标题
- GUI 从 Dock 启动时补全登录 shell 的 PATH（node、brew、fnm/nvm 等），Claude/Codex 的 hooks 不再报 command not found
- 首次启动自动启用已安装的 Agent（`agentSetupOffered` 记录后不再改），主窗口与悬浮窗的 composer 都只列已启用的
- Agent 解析会搜 fnm/nvm 的 node-versions 安装目录，pi 这类装在版本管理器里的命令不依赖某个 shell 的临时 PATH
- 单实例锁；GitHub Actions 三平台构建 + app 测试
- SSH 远程项目：本地窗口连服务器 daemon，经 SSH 端口转发走 WebSocket，首次连接自动安装 linux 组件；
  终端、文件、git、Agent 都在服务器执行，Agent 的启用状态、路径、参数、自定义定义与启动命令解析也以服务器设置
  为准（设置页显示「远端作用域」）；连接页实时显示进度与失败原因，完整记录写到 remote.log

## 还没做

- Windows/Linux 真机冒烟（CI 文件已写好，本机只验证了 macOS）。
- macOS universal 包仍是单架构（按构建机），需要时补第二架构的主程序。
- 浏览器客户端（WebSocket 传输已用于 SSH 远程，浏览器前端未接）。
