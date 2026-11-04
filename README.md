# CodeBay-GO

CodeBay 的跨平台重写：**Go + mygo 原生 UI**，终端用 **libghostty-vt**（mygo `plugins/terminal`），
macOS / Windows / Linux 同一份代码。

## 跑起来

```sh
export GOTOOLCHAIN=auto            # go.mod 要求 Go 1.27.3
MYGO_GHOSTTY_VT=/path/libghostty-vt.dylib go run ./cmd/codebay
```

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
| `session.go` | 会话注册表（terminal 生命周期） |

## 验证

```sh
go build ./... && go vet ./...
MYGO_GHOSTTY_VT=... go test ./internal/app   # 含真 shell 会话、设置、面板、平台用例
go run ./cmd/render                           # 渲染 /tmp/codebay-go-*.png 自查
```

## 还没做

- 悬浮窗与全局热键只读，未接线；外观切换不落盘（设置页可改）。
- 工作树/分支的创建、删除、快进；Git 行级暂存。
- AI key 只在设置里显示状态（`internal/ai` 没有写 key 的 API）。
- 文件图标（vscode-icons）与 Agent 图标仍是字母牌。
- 单实例锁（Windows/Linux 深链转发）、Windows/Linux 真机冒烟。
- 英文界面与 i18n（当前只有中文）。
