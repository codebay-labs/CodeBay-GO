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

选好工作环境和 Agent 后，在「职责与技能」中填写成员职责即可。新成员默认自动发现技能，合并 Agent 上报的技能和当前机器的项目、用户技能目录，过滤常用内置命令。同名技能优先采用 Agent 提供的说明。成员可通过 `member_list(target="成员标识")` 按需查询其他成员的技能说明。切换到「不推荐技能」只关闭频道推荐，不会禁用 Agent 自带的工具。

已有手选清单的成员沿用「指定技能」。切换模式不会删除清单。原有自定义指令保留在「高级设置 → 补充指令」，只发给对应成员。

在「频道设置 → 频道协作设置」选择协作模式、主理人和负责人。编辑任务类型可以设置描述和匹配关键词，用逗号分隔多个关键词。用户点名优先。未点名时，命中关键词最多且没有并列的类型优先分派。没有匹配、并列或无法选定负责人时交给主理人。内置类型支持 `role:dev`、`role:build` 和 `role:debug`，自定义类型可直接使用名称，例如 `[[请求:role:Data QA 核实日志]]`。已有话题可保留更严格的接力限制。

「数据共享」控制后续发给成员的数据。关闭聊天共享后，只发送当前直接请求或接力任务，无法再查阅旧消息。关闭工作区共享后，不再向成员提供任务清单和待处理事项。关闭文件共享后，停止文件发布、读取、下载和补丁验收。用户直接发送的当前消息和配图仍可交给点名的成员。收紧范围时下一轮会启用新会话。关闭开关不会删除本地资料、撤回已发送的数据或清理已下载的文件。重新启用后，成员可以按需查询保留的资料。

#### 话题工作区与 MCP

右侧「当前任务」展示负责人、状态和回复摘要。待决、阻塞事项排在最前，点击「已处理」只清除提醒，不会授权或启动任务。展开「任务详情」可以查看执行过程、交付物、验收结果和来源消息。「共享文件」可直接打开本话题的文件与补丁，「历史」保留搜索、用量和上下文管理。

成员直接回复即可，系统从回复提取摘要。「已回复」表示成员给出了答复，补丁是否通过验收以验收人的回报为准。需要跨话题复用的内容，由用户点击消息下方的「保存到群聊知识库」保存文字快照。后续话题会按预算引用生效中的知识，原消息的图片和工具输出不随文字保存。

`codebay-channel` 提供以下 8 个 MCP 工具，按群聊共享和接力设置显示。旧工具名已移除。

| 工具 | 用途 |
| --- | --- |
| `channel_messages` | 使用 `mode=recent/unread/get/sync` 读消息，或用 `mode=reply` 和消息编号单独引用回复。最终答复会自动送达。 |
| `channel_search` | 按关键词或消息编号查本话题。指定 `scope=channel` 时只查群聊知识库。 |
| `workspace_get` | 按需查看任务、派单、结果和待处理事项。每类默认返回 12 条，最多 50 条。 |
| `member_list` | 查看可用成员、忙闲和排队情况。指定 `target` 时查询该成员的技能。 |
| `member_dispatch` | `mode=ask/assign` 请求协作，`notify` 只通知，`verify` 指定补丁编号和版本发起验收。默认本轮结束后派发，`immediate=true` 可立即触发。 |
| `task_report` | 用派单消息编号回报 `update/complete`，用 `block/decision` 提出阻塞或待决事项。验收人用 `pass/fail/blocked` 回报绑定版本的验收结果。 |
| `artifact_publish` | 发布工作目录内的非隐藏文件，单个文件最多 16 MiB。用 `kind=patch` 发布补丁，发布不会自动应用补丁。 |
| `artifact_read` | `action=list/read/diff/image` 查看列表、内容、差异或消息图片。超过 1 MiB 的文件用 `action=download` 校验后保存到 `codebay-inbox/`，不会覆盖内容不同的同名文件。 |

支持资源订阅的客户端可订阅 `codebay://topic/events`，重连后用 `channel_messages(mode="sync", after=上次返回的游标)` 补读。远端成员沿用已有 SSH 通道。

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

- 本地窗口统一调用本机 Daemon `HostRouter`。基础文件读取走 SSH/SFTP，类型化 Git 读取走有界远端 Git 命令或 SFTP 发现；终端、Agent、LSP、共享目录、文件/Git 写入和有状态操作仍走服务器 daemon（自动同步/安装 Linux 组件）。远端 daemon 不可用时，已有 SSH 权限的基础读取不受其部署状态阻塞。
- 连接页实时展示连接进度与密码质询，失败原因与连接日志经 daemon `hosts.*` RPC / `host.*` 事件提供，密码取消后不会反复弹窗。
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
GOTOOLCHAIN=auto go run ./tools/dev/mockrender  # 用合成数据重新生成 docs/images 里的界面截图
```

提交前按改动面运行对应测试并重新打包：

```sh
go test ./internal/channels/ -count=1   # 示例：按改动选择对应包
make build
```

## 上下文压缩

在成员设置中开启上下文压缩后，执行该成员的本机或远端 daemon 使用内置引擎。压缩功能无需单独安装组件。Agent 自身需要的运行环境仍需保留。

升级后，使用旧外置引擎的频道成员会在下次发言时新建会话。频道和话题中的消息仍然保留。开启聊天记录共享后，成员可通过 `channel_messages` 和 `channel_search` 查阅当前话题内有权限访问的历史。旧引擎的压缩引用、未发布的工具输出和内部对话不会导入新会话。

## 更多文档

- [架构与开发说明](docs/architecture.md)
- [更新日志](CHANGELOG.md)
- [ACP 交互设计](docs/acp-interaction-design.md)
- [GitHub Releases](https://github.com/codebay-labs/CodeBay-GO/releases)

## 致谢

早期版本的超长上下文增量折叠功能曾使用开源项目 [billion-context](https://github.com/ranxianglei/billion-context)（MIT License + 产品出处署名附加条款）：`https://github.com/ranxianglei/billion-context`。

---

<p align="center">如果 CodeBay Go 让你的 Agent 工作流更顺手，欢迎 Star 支持。</p>


### 命令入口与构建角色

同一套 `cmd/codebay` 源码提供三种构建，分别部署、不相互混入 UI 与服务依赖：

- 默认构建：桌面窗口与本机 daemon；不带参数打开窗口，使用 `codebay daemon` 启动后台。
- `-tags codebay_headless`：无 UI 的后台与控制 CLI，远程 Linux 自动部署仍沿用原资源和路径。
- `-tags codebay_relay`：仅公网中继，`codebay relay -listen :8787`；不携带 daemon、数据库和 UI。

控制命令：`codebay session <spawn|list|attach|kill>`、`codebay rpc <method> [json]`、`codebay channel <command>`、`codebay cron <command>`。开发辅助入口集中于 `tools/dev`，不进入安装包。

`make cli` 和 `make relay` 分别生成 `.build-helpers/cli/codebay` 与 `.build-helpers/relay/codebay`，并提供历史命令名的兼容链接；旧的 daemon、MCP、Git editor、VFS 参数保持兼容。不要手工替换远端运行中的程序或更改其路径。
