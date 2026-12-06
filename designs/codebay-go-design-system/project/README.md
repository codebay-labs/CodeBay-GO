# CodeBay-GO 设计系统

CodeBay-GO 是一个 AI 编程工作台：左侧活动栏 + 会话抽屉，中间浮起的主卡承载 Agent 会话、代码与终端，右侧辅助面板。气质是「安静的水墨纸面 + 克制的工具 chrome」——首页用水墨山水与黑底白字标志，工作区用中性灰阶与单一品牌蓝。

**来源与同步状态（Not synced）**：本系统 1:1 提取自本地仓库 CodeBay-GO @ `9b8ce7d`（branch feature/workspace-modes）。app 是 Go 原生绘制 UI（`internal/app` + vendored `third_party/mygo/ui`），没有 JS 组件库；所有组件预览是**手写 HTML/CSS 复刻**，每张卡的 README 注明源路径。这不是自动同步：改 app 代码后需重新提取更新本系统。

## 内容基础

- 界面文案中文优先，源码用 `t("中文", "English")` 双语；本系统预览用中文原句（如「一张白纸，从哪儿下笔？」「还没有会话记录」「需要你的确认」）。
- 标签短、动词开头：新建会话、打开 Git 工作台、切换外观、重启会话、忽略、关闭标签。
- 状态文案直陈事实：运行中、占用中、等待你的确认、进程异常退出（代码 -1）。相对时间：刚刚 / N 分钟前 / N 小时前 / N 天前 / 1月2日。
- 数字与路径用等宽字体；计数徽标只放数字（如 Git 12）。

## 视觉基础

- **双主题**：浅色（light）与深色（dark），token 均双值。窗口底色 `--canvas` 比主卡 `--surface` 暗一档（浅色）/ 亮一档（深色），主卡以 `--card-inset`(8px) 浮起、`--radius-14` 圆角、`--card-edge` 细边——这是全 app 的空间语法。
- **灰阶分层**：面 `--surface` → 浮起 `--raised` → chip `--chip` → 悬停 `--chip-hover`；线 `--hairline`(输入卡) / `--separator`(控件边框、分隔线) / `--edge`(面板、toast) / `--card-edge`(主卡)。
- **间距**：4px 基础单位（mygo `Space(n)=4n`），token `--space-0.5`…`--space-14`。行内 gap 常用 4/6/8，卡内边距 8/12/14，页边距 16/20/32。
- **圆角**：控件 `--radius-8`（Theme.Radius），行/卡 `--radius-10`，输入卡/面板 `--radius-12`，主卡 `--radius-14`，home 卡 `--radius-18`，悬浮窗 `--radius-30`。圆形按钮用尺寸一半（30px→15）。
- **阴影克制**：只有命令面板 `--palette-shadow` 与 home 卡 `--home-card-shadow` 两处；其余靠边框分层。深色主卡无阴影。
- **强调色分工**：`--brand` 只做主按钮/运行态/链接/选中指示；控件默认强调是中性 `--accent`（ui.Button Primary、Switch on），不要误用品牌蓝。`--amber` 等待确认、`--red` 错误/停止、`--green` 成功/运行中、`--purple` 思考类工具、`--cyan` 读取/搜索类工具。
- **对比度旗标（源码原值，保留并标明）**：`--faint` 对 `--surface` 不足 4.5:1，只用于占位符/最弱信息；`--label` 约 3:1，只用于图标字形；`--muted` 浅色临界；`--brand` 浅底白字约 4:1。勿把这些组合用于正文。

## 字体

- 无捆绑字体文件：UI 走 `system-ui`（macOS 即 SF Pro，中文 PingFang SC），`--font-sans`。预览在其他平台回退系统字体，属预期。
- 等宽 `--font-mono`：JetBrains Mono → SF Mono → Menlo；home 路径用 `--font-home-mono`(monospace)。
- 字阶（token type styles）：display-30（home 标题，bold，字距 -0.4px 在 Home 预览内联）→ title-22 → heading-16 → input-15（行高 1.6）→ body-13（默认）→ body-12 → label-11 → label-10-5 → label-10 → label-9。源码未显式设行高，预览用 1.35（body）/1.3（label）近似，唯一近似项。

## 图标

- 标准 16px 线性图标放 18px 槽（`--icon-size`/`--icon-slot`），43 个 uiicons（见资产组 UI Icons），字形颜色 `--label` 或 `--muted`，激活 `--brand`。
- Agent 标识 6 枚 SVG（资产组 Agent Marks），会话行内 13px、composer chip 内 14px、home/悬浮按尺寸缩放。
- 文件图标 1163 枚只收代表子集（资产组 File Icons），其余在源码 `internal/app/assets/fileicons/`。
- 项目头像：无图标时用 IDEA 渐变字母块（9 对渐变，见 agent-identity.md），fnv32a(project.ID)%9 选对。

## 组件（16 张手写预览卡）

| 卡 | 组 | 消费者提供 | 源 |
| --- | --- | --- | --- |
| Controls | 基础控件 | 标签/状态 | third_party/mygo/ui/widgets.go:152,280、textinput.go:15、collapsible.go:85、internal/app/icons.go:116-216 |
| Chips | 基础控件 | agent/值/选中态 | internal/app/agentcomposer.go:17-258、dock.go:23-260 |
| ActivityRail | 导航 | 模式/徽标计数 | internal/app/rail.go |
| Rail | 导航 | 项目/会话列表 | internal/app/rail.go |
| TabStrip | 导航 | tab 列表/选中 | internal/app（tabStrip，见卡 README） |
| StatusBar | 导航 | 项目/路径/分支 | internal/app/workspace.go:585-640 |
| Home | 首页 | 项目/路径/agent | internal/app/home.go、home_tokens.go |
| Toast | 反馈 | 错误文案 | internal/app/app.go:1759-1785 |
| AgentCards | Agent | 步骤/计划/确认命令 | internal/app/agentview.go:29-835 |
| AgentComposer | Agent | chips/用量/状态 | internal/app/agentcomposer.go:17-258 |
| CommandPalette | 面板 | 项目/命令结果 | internal/app/palette.go:19-27,535-696 |
| Dock | 面板 | 工作树/终端/Git | internal/app/dock.go:23-260,565-666 |
| Settings | 面板 | 导航/分组/值 | internal/app/settings_view.go:13-17,140-341 |
| Floating | 面板 | agent/提醒态 | internal/app/floating_view.go:39-263,387-482、floating_geometry.go |
| Terminal | 终端 | 主题/退出码 | internal/app/terminal.go:33-278,812 |
| TerminalThemes | 终端 | 27 主题数据 | internal/app/terminal_palettes.go:19-50、terminal_theme.go:71-111 |

## 资产组

Logos（app 图标、菜单栏图标）、Brand（水墨浅/深）、UI Icons（43）、Agent Marks（6）、File Icons（代表子集）、Screenshots（`make render` 全量截图，1:1 视觉记录，2560×1640）。每组 README 说明用途。

## 延伸文档

- layout.md：窗口结构与全部结构尺寸 token。
- agent-identity.md：agent 标识色、IDEA 渐变、悬浮窗 glass/tint 配方。
- terminal-themes.md：27 个终端主题完整色表。

## 更新方式

改 app 后：重读 `internal/app/theme.go`、`home_tokens.go` 等源文件，整文件重写 tokens.json，逐卡核对预览，最后写索引。不要只改截图——代码优先于截图。
