<div align="center">
  <img src="resources/icon.png" width="112" alt="CodeBay Go 图标" />
  <h1>CodeBay Go</h1>
  <p><strong>把 AI Agent、终端、编辑器与 Git 装进一个原生工作台。</strong></p>
  <p>CodeBay Go 是一个用 Go 构建的桌面开发工作台：让 Claude Code、Codex、DeepSeek Harness 等 Agent 在本地或远端 SSH 机器上协作、写代码、跑命令，而代码、差异与进度始终清晰地呈现在你眼前。</p>
  <p>
    <a href="https://github.com/codebay-labs/CodeBay-GO/releases/latest"><img src="https://img.shields.io/github/v/release/codebay-labs/CodeBay-GO?label=release&color=4F7BFF&style=flat-square" alt="最新版本" /></a>
    <img src="https://img.shields.io/badge/platform-macOS%20%7C%20Windows%20%7C%20Linux-111827?style=flat-square" alt="支持平台：macOS、Windows、Linux" />
    <img src="https://img.shields.io/badge/UI-Go%20%2B%20mygo-00ADD8?style=flat-square" alt="原生 Go + mygo 界面" />
    <img src="https://img.shields.io/badge/terminal-libghostty--vt-555?style=flat-square" alt="libghostty-vt 终端" />
  </p>
</div>

<p align="center">
  <img src="docs/images/agent-workbench.png" alt="CodeBay Go：Agent 对话、工具调用与 Diff 审查" width="100%" />
</p>

## 为什么是 CodeBay Go

- **原生桌面，不是网页套壳。** Go + mygo 构建原生界面，终端基于 libghostty-vt；窗口与后台 daemon 共用同一个二进制，启动快、占用低，退出后会话还能保留。
- **Agent 全程可见、可控。** 既能直接在终端里运行，也能用 ACP 对话模式查看流式回答、工具调用、任务计划、Diff 和审批请求；两种模式随 Agent 切换，重启后还能接回原会话。
- **本地与远端是一套工作流。** SSH 远程项目、远程频道成员、远端 Git 与语言服务都在服务器执行，操作体验和本机一致。
- **从写代码到提交都顺手。** 编辑器、LSP、Diff 批注、Git 工作台、工作树和提交信息生成都在同一个窗口里完成。

## 核心能力

### 多 Agent 工作台

| 能力 | 说明 |
|---|---|
| 多 Agent 并行 | 内置 Claude Code、Codex、OpenCode、DeepSeek Harness、Antigravity、OMP，composer 可一次启动多个 Agent，支持新建工作树与附件。 |
| ACP 对话模式 | 流式回答、工具使用卡片、任务计划、审批请求和 Diff 审阅；重启后通过 `session/load` / `session/resume` 接回原会话。 |
| 终端体验 | libghostty-vt 渲染，支持滚动回看、选区、搜索、Kitty 键鼠协议、剪贴板、主题与连字。 |
| 自定义 Agent | 导入 JSON 定义并通过校验流水线；启用状态、可执行文件、运行参数与额外参数均可覆盖。 |

### 跨端协作频道 Channels

- **共享成员**：成员可绑定本地环境或远端 SSH 主机，按环境检测可用的 Agent 引擎，并缓存检测结果，下次打开先展示缓存再刷新。
- **三类分工**：产能型负责写代码、跑命令与执行构建；判断型只读分析与方案评审；设计型专注文档、架构 / 前端 / API 设计。
- **话题隔离**：按需求 / Bug / 排查 / 常规隔离消息与 ACP 上下文，首条回复自动提炼标题与分类，也支持手动编辑。
- **协作机制**：`@` 提及接力、默认主理人、防呆规则硬性拦截、验收标准自动核验、技能标签直接选择。
- **成员复用**：从任意频道复用配置开始新成员，或一键复制到其他频道；配置独立，会话从空白开始。

#### 频道分工与技能

选好工作环境和 Agent 后，在「职责与技能」中填写成员职责即可。新成员默认自动发现技能，合并 Agent 上报的技能和当前机器的项目、用户技能目录，过滤常用内置命令。同名技能优先采用 Agent 提供的说明。成员可通过 `member_skills` 按需查询其他成员的技能说明。切换到「不推荐技能」只关闭频道推荐，不会禁用 Agent 自带的工具。

已有手选清单的成员沿用「指定技能」。切换模式不会删除清单。原有自定义指令保留在「高级设置 → 补充指令」，只发给对应成员。

在「频道设置 → 频道协作设置」选择协作模式、主理人和负责人。编辑任务类型可以设置描述和匹配关键词，用逗号分隔多个关键词。用户点名优先。未点名时，命中关键词最多且没有并列的类型优先分派。没有匹配、并列或无法选定负责人时交给主理人。内置类型支持 `role:dev`、`role:build` 和 `role:debug`，自定义类型可直接使用名称，例如 `[[请求:role:Data QA 核实日志]]`。已有话题可保留更严格的接力限制。

「数据共享」控制后续发给成员的数据。关闭聊天共享后，只发送当前直接请求或接力任务，无法再查阅旧消息。关闭工作区共享后，不再向成员提供共享结论、证据与任务清单。关闭文件共享后，停止文件发布、读取、下载和补丁验收。用户直接发送的当前消息和配图仍可交给点名的成员。收紧范围时下一轮会启用新会话。关闭开关不会删除本地资料、撤回已发送的数据或清理已下载的文件。重新启用后，成员可以按需查询保留的资料。

#### 话题工作区与 MCP

在频道右侧打开「话题工作区」，可以查看最新结论、已排除的假设、证据和待决事项。用户可以同时点名多个成员并行调查。成员之间用 `member_notify` 通知，用 `member_ask` 或 `task_create` 请求对方执行。默认遇到待决事项或阻塞时暂停后续自动接力。重复检测、增量汇报和待决暂停可在「协作行为」中分别调整。

支持 ACP 注入 stdio MCP 的成员在新建或恢复会话时获得 `codebay-channel` 工具。窗口保存话题数据，远端沿用已有 SSH 通道。成员用 `channel_read`、`channel_get_message` 和 `workspace_get` 获取原文、结论和文件清单。支持资源订阅的客户端可订阅 `codebay://topic/events`，重连后用 `channel_sync` 的 `after` 参数传入上次返回的 `cursor` 补读。窗口离线时无法访问共享数据。未接入 MCP 的客户端仍可通过文本指令协作。

- **共享文件**　在「共享文件与补丁」选择本机文件，或让成员调用 `artifact_publish` 发布自己工作目录下的非隐藏文件。仅共享明确发布的文件，单个文件最多 16 MiB。同一发布者更新同名文件时保留旧版本。清空话题会一并清除共享文件。
- **接收文件**　按文件编号和版本使用 `artifact_read` 或 `artifact_download`。超过 1 MiB 时使用下载。下载会校验 SHA-256 并落到接收成员工作目录的 `codebay-inbox/`，不会覆盖内容不同的同名文件。用户可在右侧选择「另存为」。
- **交付补丁**　用 `change_publish` 发布已有的 Git 补丁，`verify_request` 将验收任务绑定到具体版本和摘要。验收成员核对后用 `verify_report` 提交结果。共享补丁不会自动应用到工作区，成员回报与话题的机器验收结果分别记录。

### 原生代码编辑与语言服务

- 多文件标签、未保存提示、快捷键保存与关闭，交互沿用 IntelliJ IDEA 默认键位。
- LSP 覆盖 25 种常见语言（Go、TypeScript/JavaScript、Python、Rust、C/C++、Swift、Java、C#、Ruby、PHP、Kotlin、Lua、Zig、Haskell、Dart、Shell、YAML、JSON、HTML/CSS、Markdown、Vue、Svelte、Terraform、TOML 等），提供补全、hover、诊断、格式化、跳转定义、查找使用处与重命名。
- 多模块仓库按项目自动启动对应语言服务器；状态栏统一展示服务器状态、诊断计数与一键安装。
- 文件预览支持语法高亮、行号、软换行、查找、图片与 CSV/TSV；Diff 支持并排 / 统一视图、行内高亮、hunk 导航和持久化行批注。
- 行号菜单可开关 Git 注解列，按行查看作者与提交时间，点击注解直接打开对应提交的 Diff。

### Git 工作台

- 冲突 / 已暂存 / 未暂存 / 未跟踪四区分组，支持区头批量暂存、取消暂存与逐文件操作。
- 提交框支持暂存计数、快捷键提交和 AI 生成提交信息；文件历史、标题 / 内容搜索与提交 Diff 随手可查。
- 工作树与**工作树组**：多仓库共享同一条分支，支持全有或全无与回滚。
- 分支面板支持检出、新建、重命名、删除、快进与 Fetch，破坏性操作带两阶段确认。

### SSH 远程开发

- 本地窗口连接服务器 daemon，通过 SSH 端口转发通信；终端、文件、Git、Agent 和语言服务都在远端执行。
- 首次连接自动安装 Linux 组件，连接页实时展示进度与失败原因，完整记录写入 `remote.log`。
- 远端 Agent 的启用状态、可执行文件、参数与自定义定义以服务器设置为准；远端项目文件通过 FUSE agent 挂载。
- 远端频道成员可直接在服务器上干活，本地成员负责本机编译、内网查询或评审，跨端协作自然衔接。

### 效率与桌面体验

- `⌘K` 命令面板搜索会话、项目与命令；`⌥Space` 随时唤起悬浮窗；`⌘4` / `⌥⌘C` 直达频道。
- daemon 模式支持保留会话退出，下次启动直接 attach 回原屏；窗口、标签与会话索引持久化。
- 深色 / 浅色主题、中英双语界面、托盘常驻、系统菜单、可点击通知、深链与单实例锁。
- 自定义 Agent 插件机制、项目级会话扫描与工作区聚合，以及 macOS / Windows 安装包与自动更新。

## 界面一览

<table>
  <tr>
    <td width="50%"><img src="docs/images/agent-workbench.png" alt="多 Agent 工作台：对话、工具调用与 Diff 审查" /></td>
    <td width="50%"><img src="docs/images/channels-collab.png" alt="频道协作：话题、成员分工与防呆规则" /></td>
  </tr>
  <tr>
    <td align="center">多 Agent 工作台：对话、工具调用与 Diff 审查</td>
    <td align="center">频道协作：话题、成员分工与防呆规则</td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/images/editor-lsp.png" alt="编辑器、文件树与语言服务" /></td>
    <td width="50%"><img src="docs/images/git-workbench.png" alt="Git 工作台与文件历史" /></td>
  </tr>
  <tr>
    <td align="center">编辑器、文件树与语言服务</td>
    <td align="center">Git 工作台与文件历史</td>
  </tr>
</table>

## 快速开始

### 安装

| 平台 | 安装方式 |
|---|---|
| macOS 13+ | 从 [Releases](https://github.com/codebay-labs/CodeBay-GO/releases/latest) 下载 `.dmg`，或执行下方 `install.sh`。 |
| Windows | 从 [Releases](https://github.com/codebay-labs/CodeBay-GO/releases/latest) 下载安装包。 |
| Linux | 克隆源码后运行 `make build` 打包当前平台；CI 已覆盖构建验证。 |

macOS 与 Linux 也可以通过安装脚本安装最新版：

```sh
curl -fsSL https://github.com/codebay-labs/CodeBay-GO/releases/latest/download/install.sh | sh
```

### 第一次打开

1. 添加本地项目，或连接一台 SSH 主机。
2. CodeBay Go 会自动检测已安装的 Agent，在设置里启用需要的引擎。
3. 在 composer 里选择 Agent 开始会话；需要团队协作时切到「频道」，添加成员后用 `@` 分配任务。

## 常用快捷键

| 快捷键 | 作用 |
|---|---|
| `⌘K` | 搜索会话、项目与命令 |
| `⌥Space` | 打开 / 收起悬浮窗 |
| `⌘4` / `⌥⌘C` | 进入频道 |
| `⌘F` | 在终端或编辑器中搜索 |
| `⌘S` | 保存当前编辑文件 |

Windows / Linux 下将 `⌘` 对应为 `Ctrl`，`⌥` 对应为 `Alt`。

## 开发

环境要求：Go（版本见 `go.mod`）、make，以及 libghostty-vt（未设置 `MYGO_GHOSTTY_VT` 时，mygo 插件会从 user cache 查找或从 GitHub Releases 下载；国内网络可先手动放到缓存目录）。

```sh
make run      # 编译并启动应用
make build    # 打包当前平台到 build/<os>-<arch>/
GOTOOLCHAIN=auto go run ./cmd/mockrender  # 用合成数据重新生成 docs/images 里的界面截图
```

提交前按改动面运行对应测试并重新打包：

```sh
go test ./internal/channels/ -count=1   # 示例：按改动选择对应包
make build
```

## 更多文档

- [架构与开发说明](docs/architecture.md)
- [更新日志](CHANGELOG.md)
- [ACP 交互设计](docs/acp-interaction-design.md)
- [GitHub Releases](https://github.com/codebay-labs/CodeBay-GO/releases)

## 致谢

CodeBay Go 的超长上下文增量折叠能力使用了开源项目 [billion-context](https://github.com/ranxianglei/billion-context)（MIT License + 产品出处署名附加条款）：`https://github.com/ranxianglei/billion-context`。

---

<p align="center">如果 CodeBay Go 让你的 Agent 工作流更顺手，欢迎 Star 支持。</p>
