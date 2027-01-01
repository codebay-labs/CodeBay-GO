<div align="center">
  <img src="resources/icon.png" width="112" alt="CodeBay 海獭船长图标" />
  <h1>CodeBay Go</h1>
  <p><strong>You're the captain. AI is your crew.</strong></p>
  <p>面向开发者的原生 AI 协作开发平台，让多个 Agent 在不同机器上组成团队，从需求、设计、实现、验证到交付持续演进。</p>
  <p>
    <a href="https://github.com/codebay-labs/CodeBay-GO/releases/latest"><img src="https://img.shields.io/github/v/release/codebay-labs/CodeBay-GO?label=release&amp;color=4F7BFF&amp;style=flat-square" alt="最新版本" /></a>
    <img src="https://img.shields.io/badge/desktop-macOS%20%7C%20Windows-111827?style=flat-square" alt="桌面平台" />
    <img src="https://img.shields.io/badge/mobile-Android-8FAE50?style=flat-square" alt="Android 手机端" />
    <img src="https://img.shields.io/badge/remote-Linux%20%7C%20SSH-555?style=flat-square" alt="Linux SSH 远端" />
    <img src="https://img.shields.io/badge/native-Go%20%2B%20mygo-00ADD8?style=flat-square" alt="Go + mygo 原生界面" />
  </p>
  <p><a href="#快速开始">快速开始</a> · <a href="#核心能力">核心能力</a> · <a href="#手机端">手机端</a> · <a href="#开发与文档">开发与文档</a></p>
</div>

<p align="center"><img src="docs/images/stage-deliverables.png" alt="CodeBay：群聊协作与阶段成果中心" width="100%" /></p>

## 为什么选择 CodeBay

传统 AI 编程助手通常围绕一个终端或一次会话工作。CodeBay 将多个真实 Agent、项目环境、协作记录和交付物放进同一工作空间；你是船长，Agent 是各司其职的船员。开发并不止于聊天结束：代码修改要可审计，Demo 要能预览，成果和知识要能被下一次任务使用。

- **一个需求，一次完整交付**：自动关联并行执行、接力、代码变化、文件、验收和结果，不用在多个会话之间拼接进度。
- **多机器，独立工作**：本机和 SSH 服务器可以加入去中心化 Mesh，各节点持久化协作记录；桌面关闭后，手机仍可按实际在线情况连接已授权节点。
- **开发知识持续积累**：群级知识库自动沉淀有价值的结论及成果版本，跨话题检索、按需复用，不把全部历史塞进提示词。
- **原生工作台**：Go + mygo 桌面 UI、libghostty-vt 终端、原生 Android UI，设备不是运行同一网页的多个壳。

## 核心能力

### 1. 多 Agent 团队协作

把 Claude Code、Codex、OpenCode、DeepSeek Harness、Antigravity、OMP 等 Agent 配置成群聊成员。成员可绑定不同的本机或 SSH 环境，各自保留原生运行方式、工具和技能。

- 群聊、私聊、按需求 / Bug / 排查隔离的话题；`@` 提及、默认主理人、任务分类及自动派单。
- 设计、研发、排查、验收等角色按职责协作，支持用户审批、权限规则、接力、停止与重试。设计成员可制作符合权限范围的文档与原型，而不是一律禁止写文件。
- ACP 会话呈现流式回答、工具调用、任务计划、实际上下文用量和 Diff；可在终端模式与 ACP 模式间切换，支持保留后台会话。
- 按成员自动发现技能、按需读取历史，内置上下文引擎进行有界增量折叠；遵循 Agent 实际模型窗口，不强制所有 Agent 使用同一种代理。

<p align="center"><img src="docs/images/channels-collab.png" alt="群聊话题详情、成员和群聊设置" width="100%" /></p>

### 2. 阶段成果中心

一条用户需求对应一个阶段，同一轮 Agent 协作、接力以及多个发布物合并到一张卡。在桌面右栏「阶段成果」或手机成果中心可以查看：

| 成果 | 能力 |
|---|---|
| 原始需求与进度 | 长需求默认折叠，可定位原消息；关联处理人、状态、待决与验证信息。 |
| 文件与 Demo | HTML、CSS、JS、图片等静态资源打包，固定版本预览；普通文件及 ZIP 可查看或下载。 |
| 代码审计 | Git 与非 Git 工作目录均可捕获受限的前后变化；展示可读取的 Diff、修改摘要与证据。 |
| 执行证据 | 原始回复、变更归属、实际验证记录及失败状态，旧版本无快照的内容不会伪造 Diff。 |

多个文件在同一阶段直接列出，不再各占一张成果卡。历史、源节点与版本按需查看，正常状态保持界面简洁。HTML Demo 在隔离预览中运行，包内相对资源、CSS 与 JavaScript 可交互；需要外部 API 的动态应用仍须独立配置服务。

<p align="center"><img src="docs/images/stage-evidence.png" alt="阶段详情中的多节点协作过程、文件修改与 Diff" width="100%" /></p>

[成果中心与审计设计](docs/deliverables.md)

### 3. 自动群聊知识库

已完成且有实际价值的阶段会自动沉淀精简快照：已报告的结论、原型、代码变更、验收证据和不可变产物引用。知识归属群聊，来源话题仍可追溯；同一群内的新话题可以搜索和复用历史 Demo，而不要求用户手工记忆、复制或整理每一轮回复。

- 不额外调用模型创建知识快照；不重复保存文件正文，不自动沉淀寒暄或未恢复的失败任务。
- 自动匹配相关知识最多 **3 条，总计 900 UTF-8 字节**（含索引提示）；无相关命中则不注入。Agent 可以通过 MCP 显式检索和按需读取精确版本。
- 版本历史、来源阶段、预览及复用；保留手动收藏能力。

<p align="center"><img src="docs/images/group-knowledge.png" alt="跨话题自动知识沉淀与版本复用" width="100%" /></p>

[群知识库设计与上下文预算](docs/group-knowledge.md)

### 4. 去中心化 Mesh 工作空间

在桌面「项目管理 → Mesh 组网」添加可信 SSH 服务器，各成员节点独立持久化协作数据，通过已验证的直连或 Relay 同步；桌面不是中心转发服务器。拓扑绿色实线表示本机观察到的直连，蓝色虚线表示 Relay，未探测到的链路不会绘制。

<p align="center"><img src="docs/images/mesh-multi.png" alt="五节点 Mesh 组网拓扑，直连、Relay 和未观测节点" width="100%" /></p>

<details><summary>查看完整组网管理页面</summary>
<p align="center"><img src="docs/images/mesh-topology.png" alt="Mesh 组网成员管理与线路信息" width="100%" /></p>
</details>

- 新加入的空节点默认补齐最近 **7 天**，保留必要的历史引用，既有副本不裁剪；快照不可用时完整回填。
- 小型交付正文按有界预算复制（单文件 **2 MiB**、单轮 **4 MiB**）；大成果只复制清单、版本、哈希及来源节点，查看时按需读取。
- 支持协商压缩同步数据，端到端加密传输；验证内容、成员身份及权限，避免断线后的重复写入。手机在已授权且实际可用的节点之间切换。
- **不自动同步项目代码、模型凭据或执行进程。** 来源离线且没有正文副本时，仍可看成果记录，但不能预览原文件。仅 SSH 连通不代表独立同步已经成功；远端常驻能力应实际确认。

[Mesh 组网、历史策略与运维](docs/mesh.md)

### 5. 原生开发工作台

<p align="center"><img src="docs/images/agent-workbench.png" alt="ACP 对话、工具调用与代码 Diff 审阅" width="100%" /></p>
<p align="center">多 Agent ACP 会话 · 工具卡片和代码审阅</p>

<p align="center"><img src="docs/images/editor-lsp.png" alt="原生资源管理器、语言服务和代码编辑器" width="100%" /></p>
<p align="center">原生开发工作台 · 文件树、代码编辑和 Agent 并行</p>

<p align="center"><img src="docs/images/git-workbench.png" alt="Git 工作台：提交历史、分支与变更文件" width="100%" /></p>
<p align="center">Git 工作台 · 提交历史、分支、暂存和 Diff</p>

| 能力 | 说明 |
|---|---|
| 多 Agent 和终端 | ACP 对话、并行计划、工具卡片、审批与原生 libghostty-vt 终端。 |
| 文件与 LSP | 文件树、语法高亮、补全、跳转、诊断、格式化、远端语言服务与 Diff 行批注。 |
| Git 工作台 | 暂存与提交、分支、日志、Diff、工作树组、AI 生成提交信息和破坏性操作确认。 |
| SSH 远程开发 | 基础文件读取走 SSH/SFTP、只读 Git 走有界远端查询；执行、写入和有状态操作使用远端 daemon。 |
| 桌面体验 | 深浅色、中英双语、命令面板、悬浮窗、后台会话、托盘、更新及通知。 |

## 手机端

CodeBay Android 采用原生 Compose 的夜航设计，同步会话、话题与 Agent 执行状态。手机不仅能看消息，也能处理审批、继续分配任务、查看成果和复用群级知识。在配对授权及 Mesh 路由可用的前提下，不必让桌面一直开着。

<table>
  <tr>
    <td width="33%"><img src="docs/images/mobile-home.png" alt="Android 工作台" /></td>
    <td width="33%"><img src="docs/images/mobile-chat.png" alt="Android 群聊与多 Agent 协作" /></td>
    <td width="33%"><img src="docs/images/mobile-stage.png" alt="Android 需求阶段、交付文件与变更" /></td>
  </tr>
  <tr>
    <td align="center">工作台</td><td align="center">群聊协作</td><td align="center">阶段成果</td>
  </tr>
  <tr>
    <td width="33%"><img src="docs/images/mobile-knowledge.png" alt="Android 群知识库" /></td>
    <td width="33%"><img src="docs/images/mobile-approvals.png" alt="Android 任务与审批" /></td>
    <td width="33%"><img src="docs/images/mobile-light.png" alt="Android 浅色主题" /></td>
  </tr>
  <tr>
    <td align="center">群聊知识</td><td align="center">任务与审批</td><td align="center">浅色主题</td>
  </tr>
  <tr>
    <td width="33%"><img src="docs/images/mobile-contacts.png" alt="Android 多 Agent 通讯录" /></td>
    <td width="33%"><img src="docs/images/mobile-member.png" alt="Android 成员环境与职责编辑" /></td>
    <td width="33%"><img src="docs/images/mobile-quota.png" alt="Android 多模型订阅额度" /></td>
  </tr>
  <tr>
    <td align="center">团队通讯录</td><td align="center">成员编辑</td><td align="center">订阅额度</td>
  </tr>
</table>

> 界面截图来自当前桌面原生 UI 和 Android 模拟器。Harbor Studio 是虚构示例团队，包含多个协作群、话题、Agent 及节点；所有代码、提交、消息、模型额度与演示内容均为合成夹具，不包含真实项目或账户凭据。

## 快速开始

### 安装

访问 [GitHub Releases](https://github.com/codebay-labs/CodeBay-GO/releases/latest) 下载最新版。

| 平台 | 安装方式 |
|---|---|
| macOS 13+（Apple Silicon） | 下载 ARM64 `.dmg` 安装包。 |
| Windows（amd64） | 下载 `.exe` 安装包。 |
| Android | 下载签名 `.apk`，在桌面开启手机配对后扫码。 |
| Linux / 远端服务器 | 桌面连接可信 SSH 服务器时自动部署远端组件；Linux 桌面可从源码构建。 |

macOS 也可从 Release 下载并检查官方 `install.sh` 后执行安装。请勿直接将旧版 daemon 覆盖到运行中的数据目录。Mesh 的成果协议涉及多个参与节点，升级时建议桌面、相关远端 daemon 与手机均使用同一版本。

### 创建你的 AI 船员团队

1. 添加本地项目或 SSH 机器，安装需要的 Agent CLI 并完成相应授权。
2. 在「消息」中创建群聊，添加成员，选择项目目录、Agent、职责与协作规则。
3. 创建话题并 `@` 分配任务；在「阶段成果」查看需求与实际交付，在「群聊知识」搜索早期成果。
4. 在「项目管理 → Mesh 组网」按需让可信服务器入网；通过桌面手机配对授权 Android。

## Agent MCP 与权限

CodeBay 为群内 Agent 提供 `codebay-channel` MCP 工具。按实际群聊共享范围、成员职责和权限展示；关闭聊天、工作空间或文件共享会限制后续访问，不会删除历史资料或撤回已经下载的文件。

| 工具 | 用途 |
|---|---|
| `channel_messages` | 按游标读近期、未读或指定消息，引用回复。 |
| `channel_search` | 搜索话题；`scope=channel` 检索群知识，`knowledge_id` 查看精确条目。 |
| `workspace_get` | 获取任务、派单、结果与待决事项。 |
| `member_list` | 查询团队成员、状态、队列和目标成员技能。 |
| `member_dispatch` | 按协作规则请求、分派、通知或发起验收。 |
| `task_report` | 报告进度、完成情况、待决、阻塞与绑定版本的验收结论。 |
| `artifact_publish` | 发布授权工作目录文件、补丁及 HTML 静态 Demo，单个文件最多 16 MiB。 |
| `artifact_read` | 查看精确文件版本、差异、图片与下载；使用 `knowledge_id` 下载群内已授权的固定知识产物。 |

支持资源订阅的客户端可订阅 `codebay://topic/events`；重连后用 `channel_messages(mode="sync", after=上次游标)` 补读。

## 开发与文档

环境：Go（版本见 `go.mod`）、make、libghostty-vt 构建依赖。桌面、无界面 daemon / CLI 和 Relay 共用 `cmd/codebay` 源码，根据构建角色隔离 UI、数据库和服务依赖。

```sh
make run               # 编译并启动桌面
make build             # 打包当前平台
make verify-roles      # 验证构建角色隔离
go test ./...          # 回归测试
go vet ./...           # 静态检查
cd android && ./gradlew testDebugUnitTest assembleDebug
```

`make cli` 和 `make relay` 构建无界面 CLI 与中继；单一命令入口支持 `codebay daemon`、`codebay relay`、`codebay session`、`codebay rpc`、`codebay channel`、`codebay cron`。开发辅助工具位于 `tools/dev`，不进入安装包。README 截图可以通过隔离数据夹具重新渲染（使用合成演示数据，不读取真实工作区）：

```sh
CODEBAY_README_CHANNEL_DIR=/tmp/readme-channels go test ./internal/app -run TestReadmeChannelsScreens -count=1
CODEBAY_README_DEV_CAPTURE=/tmp/readme-dev go test ./internal/app -run TestREADMEDevScreens -count=1
```

开发工作台截图需要本地安装 Git 与 gopls。

| 文档 | 内容 |
|---|---|
| [成果与审计](docs/deliverables.md) | 需求阶段、不可变文件、HTML 预览和证据边界 |
| [群知识库](docs/group-knowledge.md) | 自动快照、复用、安全和上下文预算 |
| [Mesh](docs/mesh.md) | 去中心化组网、历史补齐、授权和故障切换 |
| [架构](docs/architecture.md) | 桌面、daemon、远端与通信职责 |
| [Android](docs/android-chat.md) | 手机连接、交互与配对 |
| [ACP](docs/acp-interaction-design.md) | Agent 对话和工具交互 |
| [更新日志](CHANGELOG.md) | 全部版本变更 |

## 致谢

早期版本的超长上下文增量折叠功能曾使用开源项目 [billion-context](https://github.com/ranxianglei/billion-context)（MIT License + 产品出处署名附加条款）：`https://github.com/ranxianglei/billion-context`。

---

<p align="center">You're the captain. AI is your crew. · 如果 CodeBay 帮你完成了更多工作，欢迎 Star。</p>
