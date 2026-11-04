# CodeBay-GO

CodeBay 的跨平台重写：**Go + mygo 原生 UI**，终端用 **libghostty-vt**（mygo `plugins/terminal`），
macOS / Windows / Linux 同一份代码。

## 跑起来

```sh
make run        # 起应用（自动带上 GOTOOLCHAIN 与终端库路径）
make test       # 全部测试
make build      # 打包当前平台到 build/<os>-<arch>/
make render     # 无窗口渲染截图到 /tmp/codebay-go-*.png
```

没有 make 时等价于：`export GOTOOLCHAIN=auto; MYGO_GHOSTTY_VT=/path/libghostty-vt.dylib go run ./cmd/codebay`。

没设置 `MYGO_GHOSTTY_VT` 时，插件会去 user cache（`~/Library/Caches/mygo/natives/<sha256>/`）
找库，找不到会从 GitHub releases 下载。国内网络请先手动放好（见 `docs/ghostty.md`）。

打包：

```sh
go tool mygo build      # → build/<平台>/CodeBay.app + dmg / 安装器
```

## 架构

```
cmd/codebay        应用入口（mygo.App、窗口、Attach）
internal/app       状态 + 视图 + 会话注册（单包，按文件分面）
internal/session*  终端会话：terminal.Terminal（权威）+ 每视图一个 View
internal/{launch,agents*,git*,projects,tabs,settings,indexdb,files,ai,attention,...}
                   复用 Go 核心；没有 daemon、没有 IPC、没有帧协议
```

- **终端**：每个标签一个 `terminal.Terminal`，PTY 由插件按平台创建（Windows 走 ConPTY）。
  mygo 的终端协议、选择、搜索、剪贴板、Kitty 键鼠协议全部来自 libghostty-vt。
- **数据**：沿用旧版 `settings.json` / `projects.json` / `session-index.sqlite`，
  单写者、格式不变（`internal/paths`）。
- **不用 daemon**：关窗进托盘、会话随进程；退出即结束会话。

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
| `settings_*.go` | 8 页设置面板 |
| `palette.go` / `projects_ui.go` | ⌘K 命令面板、项目右键菜单与添加 |
| `platform.go` | 菜单、托盘、通知、深链、退出语义 |
| `floating.go` | ⌥Space 悬浮窗（Mirror 第二视图）+ 全局热键 |
| `mirror.go` | 同一会话的第二视图（悬浮窗用） |
| `worktrees.go` / `branches.go` | 工作树增删清理、分支面板与两阶段确认 |
| `icons.go` / `icon_names.go` | vscode-icons 文件图标与 Agent 图标 |
| `session.go` | 会话注册表（terminal 生命周期）、标题活动/注意判定 |

## 验证

```sh
go build ./... && go vet ./...
MYGO_GHOSTTY_VT=... go test ./internal/app   # 含真 shell 会话、设置、面板、平台用例
go run ./cmd/render                           # 渲染 /tmp/codebay-go-*.png 自查
```

## 已有

- 三栏布局、项目/会话索引、六个 Agent 的启动与恢复、会话扫描
- 终端：libghostty-vt（滚动回看、选区、⌘F 搜索、Kitty 键鼠、剪贴板、主题、连字）
- 标签条、⌘1-9 切换、退出横幅、会话页脚
- 阅读列：代码编辑器预览（语法高亮 + 行号，⌘+click 终端里的路径直达）、图片预览（png/jpg/gif/webp/svg）、CSV/TSV 表格、Git 补丁
- Git：变更列表、暂存全部、提交、✨ AI 提交信息；工作树增删清理；分支列表/检出/新建/删除/快进/Fetch，破坏性操走 Plan→Impact→Apply
- ⌘K 命令面板、项目右键菜单、添加项目、会话归档（右键）
- AI：✨ 生成提交信息、composer 的 ✨ 改写首条提示（同一套 OpenAI 兼容设置）
- 自定义 Agent：设置 → Agents 里粘贴 JSON 定义（启动参数 + 会话目录），保存到 settings.json 并立即重扫；composer 里直接可选
- 单实例锁；GitHub Actions 三平台构建 + macOS app 测试
- 设置 8 页（写回同一份 settings.json）
- 悬浮窗（⌥Space，Mirror 第二视图）、托盘、菜单、通知、深链、关窗进托盘
- 文件图标（vscode-icons）+ Agent 图标；标题里的等待状态进标签与窗口标题，并弹系统通知（正在看的标签不弹）
- 旧版后台服务检测与一键停用

## 还没做

- 英文界面与 i18n（当前只有中文）。
- 工作树组（多仓一条分支）。
- 标签持久化（terminal-tabs.json 未接）。
- Windows/Linux 真机冒烟（CI 文件已写好，本机只验证了 macOS）。
- 远端/浏览器客户端（旧的 ipc/websocket 代码仍在仓库里，未接）。