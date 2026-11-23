# UI 外观对齐：差异清单与修复方案

> 基准：Swift 版 CodeBay（`/Users/wu/VibeCodeProjects/CodeBay`）的**现行代码**与其 UI harness 截图。
> 目标：外观完全一致。现状见第 0 节验收清单，允许的例外见 0.3。
> 状态标记：✅ 已完成　🟡 进行中　⬜ 未开始　❓ 待核实
> 详细记录按轮次排列（§1–§25），供追溯；结论以第 0 节为准。

## 0. 验收清单

按区域列出当前状态。✔ 已对齐并验证过；⧗ 待决策或需要新行为；✖ 属于允许的例外。
每条后面是证据（docs 章节号 / 提交号 / 测试名）。

### 0.1 已对齐（✔）

| 区域 | 内容 | 证据 |
|---|---|---|
| 窗口骨架 | 三栏贴边平铺、窗口底色 `#F1F1F2`/`#262628`、卡片内缩与间隙、左栏发丝线 | §10，`76f75b1` |
| 左栏 | 行位（残差 ≤1.5pt）、导航行内缩 22pt、分区头 14/28/4、空态行与文案、选中行 `SelectedRow` | §10 §14 |
| dock | 四面（工作树/项目文件/Git 变更/终端）、面名、项目名样式、工作树行「分支在前」、分组仅同分支折叠、隐藏空白标签 | §11 §12，`220a29a` `33c94ae` `ce4873e` |
| 标签条 | 启动即有空白「新会话」标签、选中态灰底无描边、控件顺序与列表图标 | §13，`f27f435` |
| 空页 / composer | 标题「一张白纸，从哪儿下笔？」、`~` 路径、单卡片布局、底行 ＋/Agent/✨/新建工作树/发送 | §12 §13 |
| 终端主题 | 27 套调色板取自 Swift 目录、终端页改为浅/深两段主题卡片 | §2，`a02509e` |
| Git 面 | 提交框在列表上方、仓库摘要行、区块标题「变更」、按钮禁用态 | §16，`91d4b6c` |
| 阅读布局 | 左 300pt 列表 + 右内容、dock 让位、退出回会话、文件/补丁共用 | §17，`3c5293d` |
| 文件列表 | 搜索框（填充 pill）、目录折叠、当前文件选中、内容搜索 + 命中放大镜 + 定位到行 | §18 §23 §24，`797b6d9` `70e6326` `8c8a410`，`TestFileSearchMatchesContent` `TestFirstMatchLine` |
| 命令面板 | 宽 680 / 搜索行 52 / 结果区 424 / 行 34 / 分组 30 / 圆角 12、无页脚 | §15，`cb66df3` |
| 设置窗口 | 独立窗口 720×640、侧栏 160、9 页顺序（含 Go 独有「编辑器」页）、卡片与行、分隔线、值控件、`SettingsGround`/`SettingsSide` 深色 | §2 §9 §22，`75328bb` `37642e9` `1d8f3f1` |
| 设置 · AI 页 | 服务器/模型/密钥/温度/上限、测试连接 + 发一次、「用于」区块、三段页脚 | §22 |
| 设置 · Agents 页 | 页头 + 搜索 + 状态筛选 + 添加 Agent、单卡分行、行内显示 `vX.Y.Z · 路径` | §19 §25，`6554ed8` `44321ba`，`TestParseVersion` |
| 设置 · 悬浮窗页 | 行顺序（启用/快捷键/退出方式/毛玻璃/窗口暗度/终端不透明度）、用词、页脚 | §22 |
| 插件页 | 内置 AI 写 / 复制提示词 / 让 AI 修复 / 复制失败原因，按密钥状态切换 | §20，`30d8805` |
| 悬浮窗 | 恒深色、composer 作为空态、底部状态栏、去掉重复项目名 | §21，`e8e9f2b` |
| 深色模式 | 主窗口与设置页的侧栏/底色/卡片/选中行均与 Swift 一致 | §14 §22 |
| 阅读器底色 | 编辑器主题的 Background 改为卡片色，实测与 Swift 同为 #FFFFFF | §28，`TestReaderThemePaintsTheCard` |
| 内容命中高亮 | 命中行用 `LineBackgrounds` 标出（琥珀 16%） | §28，`TestReaderHighlightMarksTheMatchedLine` |
| Agents 子页 | 行尾 `›` 进入该 Agent 的页面：启用 / 可执行文件 / 额外参数 / 会话目录 + 返回 | §31，`TestAgentDetailPageShowsTheOverrides` |
| 插件本机证据 | 解析可执行文件、跑 `--help`、列出确实存在的会话目录，随请求发给模型 | §30，`TestPluginEvidenceLines` `TestPluginEvidenceListsOnlyRealStores` |
| 插件自动重写 | AI 写的插件校验失败时自动回传失败项重写，最多 8 轮 | §30，`TestPluginRepairStopsWithoutAuto` |
| 悬浮窗出现位置 | `appearsOn`：鼠标所在屏幕 / 主屏幕，接上 `placeFloating` | §29，`TestFloatingScreenChoice` |
| 打开时显示会话列表 | `isDrawerOpen` 控制面板打开时的抽屉 | §29 |
| 通知渠道 | 「播放提示音」接 `mygo.Shell.Beep()`；「系统通知」真正开关投递（原来无开关） | §27，`TestNotificationChannels` |
| 菜单快捷键 | 与 Swift 一致：⌘⇧N / ⌘O / ⌘W / ⇧⌘W / ⌘\ / ⌘K / ⌥⌘R / ⌥⌘G / ⌥⌘T / ⇧⌘D / ⇧⌘K / ⌘R / ⌘. / ⌘, / ⌘Q | §26, `TestAppMenuTemplate` |

### 0.2 待决策或需要新行为（⧗）

| 项 | 差距 | 需要什么 |
|---|---|---|
| 通知页 · Dock 弹跳 | Swift 有「Dock 图标弹跳」；mygo 只提供 Dock 徽标与系统提示音，没有弹跳 API | mygo 增加弹跳能力，或接受用徽标代替 |
| 自定义 Agent 位置 | Swift 与内置同列；GO 分在下方小节 | 列表合并 |
| 悬浮窗呼出 · 双击 ⌘ | Swift 支持双击 ⌘；mygo 的 `GlobalShortcut` 只能注册组合键，没有单独修饰键的监听 | 需要 mygo 增加全局事件监听 |
| 悬浮窗覆盖菜单栏 | Swift 有开关；mygo 只有 `AlwaysOnTop`，没有高于菜单栏的窗口层级 | 需要 mygo 增加窗口层级 |

### 0.3 允许的例外（✖）

1. **文字光栅化**：SF 字体与 mygo 文字引擎的抗锯齿不同；位置、字号、行高对齐（≤1pt），字形边缘不保证。
2. **原生控件**：NSAlert、NSMenu、系统滚动条、NSTextView 光标只能模仿样式。
3. **SF Symbols**：导出使用需符合其许可；GO 的手绘图标与符号有可见差别（如「高级」的扳手）。
4. **命令面板的实拍图**：harness 触发不到菜单快捷键，只做到参数级一致。

### 0.4 怎么复核

- 设置页：`CODEBAY_DATA_DIR=/tmp/cb-parity-data` + 渲染脚本，与 harness 截图并排。
- 主窗口 / dock / 阅读布局：同一 fixture（`/tmp/parity-repo`、`.build-ui/fixtures`）+ `cmd/render`。
- 悬浮窗：`OpenFloatingForRender` + `FloatingViewForRender`。
- 每轮结束跑 `go build ./... && go vet ./... && go test ./...`。

---

## 详细记录（按轮次，供追溯）

## 1. 基准与口径

- Swift 仓库的 README 与现行代码有出入（例如 README 写「没有状态栏」，代码里有 `TerminalFooterView`；README 写项目行是首字母色块，代码里是文件夹图标）。**以代码为准，不以 README 为准。**
- `web/assets/shots/hero.webp` 是官网宣传图，不作为像素基准。
- Swift 侧基线：`Tests/UIHarness` 的 `settings` 场景（`--temp-storage`），截图在 `.build-ui/snapshots/`。
- GO 侧基线：临时渲染程序（用完即删）按同样尺寸（720×640pt，2 倍缩放）截取，输出 `/tmp/go-window/`。
- 两边初始状态对齐：语言为简体中文，外观为浅色，默认 Agent 为 Claude Code，启动行为为恢复上次项目。

## 2. 设置页（窗口与通用结构）

### 2.1 已完成 ✅

| 项 | 改动 | 位置 |
|---|---|---|
| 独立窗口 | 由 `ui.Modal` 弹层改为独立窗口，固定 720×640，隐藏标题栏文字；`settingsOpen` 驱动显示/隐藏；关闭按钮只隐藏窗口 | `settings_view.go` `setupSettings` / `syncSettingsWindow` |
| 窗口内快捷键 | ⌘, 与 Escape 关闭设置窗口 | `settings_view.go` `settingsWindowView` |
| 页面顺序 | 通用、Agents、终端、悬浮窗、通知、AI、项目、高级（与 Swift 一致）；Go 在「终端」后另加一页 Go 独有「编辑器」，用于文件阅读器排版（Swift 无此页） | `settings_state.go` `settingsPages` |
| 外观并入通用 | 「外观」成为通用页第一行，原独立「外观」页已删除 | `settings_pages.go` |
| 自动扫描移位 | 「自动扫描会话」从通用移到「项目」页，并新增「自动索引新项目」「默认项目目录」「忽略规则」 | `settings_pages.go` `settingsProjectsPage` |
| 高级页 | 取代原「关于」页：日志级别、数据目录覆盖、重建索引，以及版本/数据目录/设置文件三项信息 | `settings_pages.go` `settingsAdvancedPage` |
| 侧栏 | 160 宽、实色底、左右内边距 10、选中为圆角底 | `settingsWindowView` / `settingsNav` |
| 内容区 | 左右内边距 20，去掉页面大标题、副标题与底部「改动立即写入」页脚 | `settingsWindowView` |
| 卡片 | 每页设置项放进白色（深色 #1C1C1E）圆角 10 的容器，行间细分隔线 | `settingsGroup` / `settingsRow` |
| 写入失败 | 仅出错时在页面底部显示红色提示 | `settingsWindowView` |
| 通用页说明 | 底部加入 Swift 同款说明文字 | `settingsGeneralPage` |
| 测试 | 设置相关测试改为对设置窗口内容建独立 tester；`go test ./internal/app` 通过 | `settings_tester_test.go` |

### 2.2 未完成（设置页）

| # | 差异 | Swift 现状 | GO 现状 | 优先级 | 修复方案 |
|---|---|---|---|---|---|
| S1 | 侧栏图标 | 每项有 SF Symbol 图标（通用=gearshape，Agents=cpu，终端=terminal，悬浮窗=macwindow，通知=bell，AI=sparkles，项目=folder，高级=wrench.and.screwdriver） | 无图标 | P1 | 导出 8 个符号为 SVG，放入 `internal/app/assets/uiicons`，侧栏行加 18pt 图标位（图标 16pt，与文字间距 10pt） |
| S2 | 下拉控件样式 | 文字 + 上下箭头（chevron.up.chevron.down），无边框 | 带边框的 `ui.Select` 方框 + 下箭头 | P1 | 新增 `settingsValueControl`：文字 + 上下箭头图标，无边框，hover 时才有底色；同时解决行高偏大（当前约 42pt，目标约 35.5pt）的问题 |
| S3 | 行分隔线 | 行间分隔，首行无上线 | 每行下方都有分隔线，末行也有 | P2 | `settingsRow` 改为只在非末行绘制分隔线（需要知道行序号，通过 `settingsGroup` 传入） |
| S4 | 终端主题选择 | 配色卡片（`TerminalThemeCards.swift`），每张卡直接画出前景、背景与 16 色 | 下拉框选择主题 id | P2 | 实现卡片网格（浅色/深色两组），点击切换；主题 id 集合先按 S8 对齐 |
| S5 | 悬浮窗热键 | `HotkeyRecorderField`：可录制新热键 | 只读显示，需改 settings.json 才能换 | P2 | 实现录制控件（监听按键组合，写回 `floating.hotkey`）；Carbon 键码映射需对照 Swift `HotkeyManager` |
| S6 | 高级页内容 | 另有「日志文件」（路径或「未启用」）与「Agent 搜索路径」两行 | 缺这两行 | P2 | 日志文件：GO 当前无日志文件，需先确认 GO 的日志位置，再决定显示「未启用」还是真实路径；Agent 搜索路径：读取 `internal/launch` 的搜索路径列表 |
| S7 | Agents 页 | 行是卡片，含开关与可执行文件覆盖 | 行为 `Raised` 底色卡片，结构相近 | P2 | 与 Swift `AgentSettingsRow` 逐项比对后调整（未核对，❓） |
| S8 | 终端主题 id 集合 | `TerminalThemeCatalog.swift`（约 506 行，含 40+ 套） | GO 设置里列出 28 个 id | P2 | 脚本提取两边的主题名做集合差，补齐缺失项 ❓ |
| S9 | 通知/AI/悬浮窗页视觉 | 字段布局与间距 | 未逐页比对 | P2 | 逐页截图对比后修正（❓） |
| S10 | 深色模式 | — | 只核对了通用页浅色 | P2 | 对每页跑深色截图对比（❓） |

## 3. 主窗口与其他区域（未核对，多数已通过代码检索确认）

| # | 区域 | 差异 | 证据 | 状态 | 优先级 | 修复方案 |
|---|---|---|---|---|---|---|
| M1 | 左栏视图菜单 | Swift 有 All Projects / Recent / Starred 三个智能视图与排序（A-Z / RECENT / ACTIVE）；GO 未检出 | Swift `ProjectRailModels.swift`、`ProjectRailView+Header.swift`；GO 检索无命中 | ✅ 已确认 | P1 | 在 `rail.go` 项目小节头加视图菜单；状态写入 settings.json 的新字段（需先确认数据模型，见 M9） |
| M2 | 项目行 | Swift 行右侧有运行中终端数、星标、脏状态点（CBDirtyDot）；GO 只有分支内联 | Swift `ProjectRailView+Rows.swift`；GO `rail.go` 无星标 | ✅ 已确认（脏点/星标）；❓（运行数） | P1 | 补星标按钮与脏点；运行数从 `session.go` 的活动会话计数得出 |
| M3 | 插件 AI 辅助 | Swift 有「用内置 AI 写插件」「让 AI 修复」「复制提示词」「复制失败原因给 AI」；GO 插件页无入口 | Swift `Localizable.strings`、`AIAssistant.swift`；GO 检索无命中 | ✅ 已确认 | P1 | 复用 GO 的 `internal/ai/prompts.go` 与 `internal/aiapi`，在 `plugins.go` 加三个入口；失败原因回传给模型，最多 8 轮 |
| M4 | 快捷键 | Swift 菜单：⌘⇧N 新建会话、⌘O 添加项目、⌘W/⇧⌘W 关闭、⌘, 设置 等；GO README 只列了部分 | Swift `CodeBayApp.swift`；GO `platform.go` 菜单模板 | ❓ | P1 | 逐项核对 `appSubmenu` 与 `terminalSubmenu`，缺的补上；同步更新 GO README 的键位表 |
| M5 | 悬浮窗呼出 | Swift 支持双击 ⌘ 呼出（`CommandDoubleTapMonitor`，需辅助功能授权）；GO 只有 ⌥Space 热键 | Swift `Views/FloatingWindow/`；GO `floating.go` | ✅ 已确认 | P2 | 评估 mygo 是否提供修饰键监听；如不能，记为例外并说明 |
| M6 | 终端底部栏 | Swift 有 `TerminalFooterView`（项目、目录、分支漂移）；GO 有 `statusBarHeight = 28` 的状态栏 | Swift `TerminalFooterView.swift`；GO `terminal.go:141` | ✅ 概念一致；样式❓ | P1 | 截图对比底栏字体、分隔符与漂移标记的样式 |
| M7 | 项目行图标 | Swift 与 GO 都是文件夹图标 | Swift `ProjectRailView+Rows.swift:10`；GO `rail.go` | ✅ 一致 | — | 无需改动 |
| M8 | Diff 视图 | GO 多了行批注（`diff-notes.json`）；Swift 有 `SideBySideDiffView` 与 `DiffTextView` | Swift `Views/SidePanel/`；GO `diff.go` | ✅ 已确认 | P2 | 行批注属于 GO 额外功能，决定保留或删除（需确认）；并排/统一视图逐项对比样式 |
| M9 | 数据模型 | 左栏星标、排序、视图状态需要持久化 | — | ⬜ | P1 | 先在 `internal/settings/schema.go` 确认字段命名，与 Swift `AppSettings` 对齐后再实现 M1/M2 |
| M10 | 深链 | Swift `codebay://session`、`codebay://settings`；GO `codebay-go://` | Swift `DeepLinkRouter.swift`；GO `platform.go` | ✅ 有意不同 | — | 协议名保留（与旧版隔离）；路由名对齐 |
| M11 | 图标体系 | Swift 用 33 个 SF Symbol；GO 用自绘 19 个 SVG | Swift `grep systemName`；GO `internal/app/assets/uiicons` | ✅ 已确认 | P1 | 导出 Swift 用到的 33 个符号，替换 GO 对应的自绘图标（与 S1 合并实施） |
| M12 | 设计令牌 | 颜色、尺寸来自 `Theme.swift` / `Layout.swift` | GO `theme.go` | 🟡 颜色看起来同源 | P2 | 写脚本逐项比对，输出差异表后修正 |

## 4. 分期修复方案

### 第一期：设置页收尾（P1）
- S1 侧栏图标（8 个符号）
- S2 下拉控件样式（同时修正行高）
- 验收：通用页与 Swift 的并排对比图无可见差异（允许文字光栅化差异）

### 第二期：设置页其余（P2）
- S3 行分隔线、S4 终端主题卡片、S5 热键录制、S6 高级页补行、S7 Agents、S8 主题 id、S9 逐页视觉、S10 深色
- 验收：8 页逐页对比图通过

### 第三期：主窗口（P1 为主）
- M9 数据模型 → M1 视图菜单 → M2 星标与脏点
- M3 插件 AI 辅助
- M4 快捷键核对
- M6 底栏样式、M11 图标替换
- 验收：左栏、标签条、底栏、dock 四面、composer、命令面板逐项对比图通过

### 第四期：细节与额外功能（P2）
- M5 双击 ⌘（若 mygo 支持）、M8 行批注去留、M12 令牌比对

## 5. 允许的例外

以下差异无法从技术上完全消除，经你确认接受：

1. **文字光栅化**：SF 字体与 mygo 文字引擎的抗锯齿、字形提示不同。位置、字号、行高、字距与 Swift 保持一致（误差 ≤1px），字形边缘不做到像素级一致。
2. **原生控件**：NSAlert 确认框、NSMenu 右键菜单、系统滚动条、NSTextView 光标。GO 只能模仿样式，不能复用同一套控件。
3. **SF Symbols**：导出后嵌入 GO 使用，需确认是否符合 SF Symbols 的使用条款。

## 6. 验证方法

- **设置页**：在 `/tmp/cb-baseline-home` 下固定语言与外观，用临时渲染程序截取 8 页与深色通用页；与 Swift `settings` 场景截图并排输出（`/tmp/go-window/compare-*.png`），人工逐页对比。
- **主窗口**：沿用 GO 的 `cmd/render`，同时补充 Swift 侧的同状态截图（需要 `--temp-storage` 与固定 fixture）。
- **自动化**：`go test ./internal/app` 必须通过；设置相关断言改为对设置窗口内容建独立 tester。
- **像素对比**：屏蔽 Swift 截图中的 harness 调试网格与时间相关文本后，再做区域级差异统计。

## 7. 未决事项（需要你确认）

1. 「外观」「关于」两项的处理：外观已并入通用，关于已并入高级。是否接受？
2. 行批注（M8）保留还是删除？
3. 双击 ⌘ 呼出（M5）是否要做，需要辅助功能授权？
4. 左栏的排序与星标数据存放在 settings.json 的哪些字段？（需确认后实施 M9）
5. 当前分支 `align/settings-window` 是否提交？

## 8. 进展更新（本轮）

| 项 | 状态 | 说明 |
|---|---|---|
| S1 侧栏图标 | 🟡 | 8 个图标已接入：gear、terminal、sparkles、folder 复用现有图标；cpu、macwindow、bell、wrench 为新画的线性 SVG（`internal/app/assets/uiicons`）。这是手绘近似，不是 SF Symbol 的精确导出，高级页的扳手图标与 Swift 差异最明显。 |
| S2 下拉控件 | ✅ | 改为「文字 + 上下箭头」，无边框，左键弹出菜单（`settingsValueMenu`）。通用页的「语言」行也已统一。 |
| 未选中导航文字 | ✅ | 改为次级色，选中项为主色。 |
| 行高 | ✅ | 与 Swift 基本一致（约 36pt），原因是下拉框撑高的问题已消除。 |

验证：`go build ./...`、`go vet ./internal/app`、`go test ./internal/app` 通过。通用页并排对比图已生成（`/tmp/go-window/compare-general.png`）。

仍待处理：S3（行分隔线去掉末行）、S4（终端主题卡片）、S5（热键录制）、S6（高级页补两行）、S7–S10，以及主窗口的 M1–M12。

## 9. 进展更新（第二批）

| 项 | 状态 | 说明 |
|---|---|---|
| S3 行分隔线 | ✅ | 分隔线改为画在第 2 行起的行上方，组内末行没有线。 |
| S6 高级页 | ✅ | 分成两组，与 Swift 一致。补上「Agent 搜索路径」（取 launch 解析结果，前 6 个，单行省略）。「日志文件」：GO 没有应用日志，只在 daemon.log 存在时显示其路径，否则「未启用」——这是架构差异，记为例外。去掉了原来 GO 自有的「版本 / 数据目录 / 设置文件」三行，因为 Swift 的高级页没有这些行。 |
| 文本输入框 | ✅ | 白底、1pt 边框、圆角，与 Swift 的 roundedBorder 一致（影响所有设置页的文本框）。 |
| 「重建」按钮 | ✅ | 改为浅灰 chip 样式（`settingsChipButton`）。 |
| 分组间距 | ✅ | 16pt，与 Swift 一致。 |
| 设置行说明 | ✅ | 单行省略，不再换行。 |

验证：`go build ./...`、`go vet ./internal/app`、`go test ./internal/app` 通过。高级页并排对比图：`/tmp/go-window/compare-advanced.png`。

仍待处理：终端页（主题卡片，S4）、悬浮窗页（热键录制，S5）、Agents 页（S7）、通知与 AI 页（S9）、深色模式（S10），以及主窗口 M1–M12。

## 10. 左栏与窗口骨架（本轮）

以 1200×748 窗口、同一批 fixture 项目、Swift UIHarness 截图与 GO 渲染逐像素比对后修正：

| 项 | Swift 实测 | GO 修正前 | 处理 |
|---|---|---|---|
| 窗口底色 | #F1F1F2（暗色 #262628） | #EFEFF0（暗色 #0D0D0F） | 改为 Swift 值 |
| 左栏形态 | 贴窗口边缘、无圆角无阴影，右侧一条发丝线 | 内缩 8pt 的圆角卡片 | 改为贴边平铺，仅中栏与 dock 保留卡片 |
| 左栏底色 | 与窗口底色同色 | #F5F5F7 | 改用窗口底色 |
| 卡片内缩 | 上下 7.5pt、右缘 7pt | 四周 7pt + 8pt 间隙 | 中栏与 dock 改为 7.5/7 |
| 顶部行高 | 50pt | 44pt | 50pt |
| 分区头 | 14 空 + 28 行 + 4 空 | 14/4 压在 28 固定高度内 | 拆成三段 |
| 空态会话行 | 约 22pt 高 | 未渲染（渲染钩子用错键） | 修正展开键，行高 22pt |
| 空态文案 | 「还没有会话记录」 | 「没有会话记录。」 | 改为 Swift 文案 |
| 导航行内缩 | 行首 22pt、图标位 18、间隔 10 | 行首 12pt、间隔 12.5 | 改为 22 / 18 / 10 |
| 底栏图标起点 | 22.5pt | 18pt | 改为 16pt 内边距 |

行位置残差（GO − Swift，单位为 2 倍图像素）：`[0, -3, -1, -1, 0, 1, 0, 4]`，即除底栏差 4px（2pt）外均在 1.5pt 以内。

发现并记录的问题：

- `projectRow` / `sessionRows` 是死代码（无调用者），左栏实际走 `groupRow` / `groupSessions`。两处各有一份空态文案，已统一。建议后续删除死代码。
- `ExpandForRender` 曾把展开状态写进 `expanded[project.ID]`，而左栏读取的是 `expanded["p:"+id]`，导致渲染时项目永远不展开。已修正。

仍未对齐（下一步）：

- 中栏与 dock 之间的间隙：GO 6pt（resize 条宽度），Swift 约 8.5pt。
- 底栏整体比 Swift 低 2pt。
- 左栏图标仍是手绘 SVG 近似，与 SF Symbol 有可见差别（尤其「高级」的扳手）。
- 项目行的分支标签、运行中数量等行内信息未逐项比对。
- 深色模式未截图核对。

## 11. dock 与中栏（目视 + 数值复核）

本轮截图对比（`/tmp/go-window/cmp-dock-now.png`、`cmp-center-now.png`）确认并已修：

| 项 | Swift | GO 修正前 | 处理 |
|---|---|---|---|
| 面切换器文案 | 工作树 / 项目文件 / Git 变更 / 终端 | 树 / 文件 / Git / shell | 改为 Swift 文案 |
| dock 项目名 | 灰色常规字重 | 黑色粗体 | 灰色常规 |

目视确认仍未一致（待修）：

| 位置 | Swift | GO |
|---|---|---|
| dock 面数量 | 4 个 | 5 个（多「分支」） |
| dock 右上 | 只有「＋」 | 多一个「清理」按钮 |
| 工作区首行 | 「主工作区」纯行（无 chevron、无计数） | 「⌄ 主工作区  4 个子项目」 |
| 工作树行 | `⑂ 分支  目录名`（分支在前） | `目录名  ⑂ 分支`（名字在前） |
| 选中语义 | 选中「主工作区」 | 选中「keban（主工作区）」并带绿色「当前」 |
| 标签条 | 有「新会话 1 ×」标签 | 无标签，仅右侧四个图标 |
| 空页标题 | 「一张白纸，从哪儿下笔？」 | 「下午好，接着往下推。」 |
| 路径显示 | `~/VibeCodeProjects/…`（波浪号） | `/Users/wu/VibeCodeProjects/…`（绝对路径） |
| composer | 单个描边卡片：占位文字 + 底行（＋、Agent、✨、新建工作树、发送） | 三枚 chip 一行在上，输入框嵌套在下，另有一行 Agent 选择 |

## 12. dock 四面与空页（本轮）

| 项 | Swift | GO 修正前 | 处理 |
|---|---|---|---|
| dock 面数 | 4 | 5（含「分支」） | 收敛为 4；分支改为工作树行右键「分支…」弹出的 sheet |
| 「清理」按钮 | 无 | 头部常驻按钮 | 移除（功能未丢：仍可从 git 面板菜单触发） |
| 工作区首行 | 「主工作区」纯行 | 「⌄ 主工作区 N 个子项目」包装行 | 删除包装行，只留主工作区行 |
| 工作树行 | `⑂ 分支  目录名` | `目录名  ⑂ 分支` | 改为分支在前 |
| 主工作区标签 | 「主工作区」 | 「keban（主工作区）」+ 绿色「当前」 | 改为「主工作区」，去掉角标 |
| 重复行 | 无 | 仓库根重复出现一行 | 跳过仓库根（主工作区已代表它） |
| 折叠规则 | 组 = 多仓库同一分支 | 同父目录即折叠 | 收紧为「≥2 且分支相同」才折叠 |
| 空页标题 | 「一张白纸，从哪儿下笔？」 | 「下午好，接着往下推。」 | 改为 Swift 文案 |
| 路径显示 | `~/…` | `/Users/…` | 是渲染脚本改了 HOME 造成的假象；已加 `CODEBAY_DATA_DIR` 覆盖，渲染改用真实 HOME |

配套改动：`CODEBAY_DATA_DIR` 环境变量（隔离数据目录但保留真实 HOME）、`OpenBranchesForRender` / `CloseBranchesForRender`、测试改为打开分支 sheet、`cmd/render` 同步。

仍未对齐：

- **中栏没有默认标签**：Swift 启动即为当前项目建一个「新会话」空白标签，GO 的空页不属于任何标签，标签条是空的。这需要改标签模型（允许无进程的空白标签），属功能性改动，待定。
- **composer 结构**：GO 把「主工作区 / 仓库数 / 新建工作树」放成输入框上方的一行 chip，Swift 是单张卡片、这些控件在卡片底部一行。
- 工作树行的分支名截断方式不同（Swift 截分支中部，GO 截目录名）。

## 13. 标签条与 composer（本轮）

| 项 | Swift | GO 修正前 | 处理 |
|---|---|---|---|
| 启动标签 | 为当前项目开一张「新会话 1」 | 无标签，标签条空 | 新增空白标签（无进程），首帧即有；开新会话时替换它 |
| 标签选中态 | 灰色填充、不描边 | 白底 + 描边 | 改为灰色填充、无描边 |
| 标签图标 | 默认 Agent 的标记 | 空 | 空白标签显示默认 Agent 的标记 |
| 标签栏控件顺序 | 列表、＋、重启、面板 | ＋、文件夹、重启、面板 | 改为列表在前，图标改为列表 |
| composer 控件位置 | 卡片内：顶部工作区 pill，底行 ＋/Agent/✨/新建工作树/发送 | 三枚 chip 在卡外，输入框带描边 | chip 收进底行，输入框去描边，pill 改为浅底无描边 |
| 占位文字 | 「Claude Code 做点什么…」 | 「没有可用 Agent 做什么…」（fixture 未启用 Agent） | 非缺陷：对比数据目录启用 Claude 后一致 |

对比用的数据目录固定在 `/tmp/cb-parity-data`（配合 `CODEBAY_DATA_DIR`），其中的 `settings.json` 启用 Claude 并设默认 Agent，与 Swift harness 的初始状态一致。

至此左栏、dock 四面、标签条、空页与 composer 的主要可见差异已对齐。仍未覆盖：文件预览、Git 面、命令面板、设置页深色模式、悬浮窗。

## 14. 深色模式（本轮）

同一 fixture、1200×748、Swift harness `--appearance=dark` vs GO `appearance: dark` 截图比对：

| 项 | Swift 实测 | GO | 结果 |
|---|---|---|---|
| 窗口底色 | #262628 | #262628 | 一致 |
| 左栏底色 | #262628（同窗口底） | 同 | 一致 |
| 卡片 | #1C1C1E | #1C1C1E | 一致 |
| 中栏与 dock 间隙 | #262628 | 同 | 一致 |
| 选中项目行 | 填充 #3A3A3D + 描边 | 原为卡片色 #1C1C1E | 改为 `SelectedRow` + `Edge`，现一致 |
| 亮色选中行 | #FFFFFF | #FFFFFF | 未回归 |

顺带修掉一个由空白标签引入的缺陷：左栏把无进程的空白标签当作「运行中」列出（多一行「新会话 1 运行中」和多一个绿点）。`liveTabs` 与 `LiveCount` 现在都跳过 `Term() == nil` 的标签。

对比方法固定为：Swift `--appearance=dark` 生成参照，GO 用 `CODEBAY_DATA_DIR` 指向同一 fixture 数据目录渲染，避免读到用户真实配置。

## 15. 命令面板（本轮）

Swift 的 ⌘K 面板定义为「会话与文件」（菜单项 `Sessions and files (⌘K)`）。harness 的 `cmdkey` 在离屏窗口里触发不到菜单，因此改为核对实现参数：

| 项 | Swift（`CBLayout` / SearchPalette） | GO 修正前 | 处理 |
|---|---|---|---|
| 面板宽 | 680（最小 320，两侧各留 40） | 680 | 一致 |
| 搜索行高 | 52 | 52 | 一致 |
| 结果区高 | 424 | 424 | 一致 |
| 行高 | 34 | 34 | 一致 |
| 分组标题高 | 30 | 26 | 改为 30 |
| 面板圆角 | 12 | 14（卡片圆角） | 改为 12 |
| 面板结构 | 搜索行 + 分隔线 + 结果，**没有页脚** | 多一条「↑↓ 选择 · ↵ 打开 · Esc 关闭」页脚 | 移除页脚 |
| 搜索框 | 无边框的一行 | 带描边输入框 | 去描边 |
| 分组标题字号 | 12 | 10 | 改为 12 |

仍需人工确认：Swift 面板的实际渲染无法用 harness 截图（菜单快捷键在离屏窗口不生效），本项只做到了参数级一致。

## 16. Git 面与阅读布局（本轮）

比对方式：新建 `/tmp/parity-repo`（两个已修改文件 + 一个未跟踪文件），Swift 用 harness 场景（`sidebar files` → `file README.md` → `sidebar git`）截图，GO 用 `SetDockFaceForRender(2)` / `OpenFileForRender` 渲染同一仓库。

### 已修

| 项 | Swift | GO 修正前 | 处理 |
|---|---|---|---|
| 提交框位置 | 列表上方 | 列表下方 | 移到上方 |
| 面头 | 仓库摘要行 `仓库 · +N −M … ↻` | 标题行「Git 变更 N 个」 | 改为摘要行（含刷新） |
| 区块标题 | 「变更」 | 「未暂存」 | 改为「变更」 |
| 提交按钮 | 灰色、无暂存时禁用 | 蓝色主按钮、始终可点 | 改为普通按钮 + 禁用，并补「还没有暂存任何内容」提示 |
| 提交行 | 只有 ✨ 与 提交 | 多一个「暂存全部」 | 移除（保留区头批量） |

### 未修（已记录）

| 项 | Swift | GO |
|---|---|---|
| 变更行 | 状态徽章 + 文件类型图标 + 文件名 + **路径副标题** + 增删计数 | 状态字母 + 文件名 + 增删计数 |
| 区头批量按钮 | 悬停才出现 | 常驻 |
| 面头 | 还有「…」更多菜单 | 只有刷新 |
| 提交框 | 灰底输入区 | 白底描边 |
| **阅读布局** | 点文件后中栏让位：左侧文件树 + 右侧预览（dock 收起） | 预览占中栏，文件列表仍在右栏 dock |
| 预览语法色 | Markdown 标题蓝色 | 纯黑 |

阅读布局是结构性差异（需要新增一种窗口布局模式），不是样式微调，单独排期。

## 17. 阅读布局（本轮）

按 Swift 的 `ContentView+Columns` 实现对齐：

| 项 | Swift | GO 修正前 | 处理 |
|---|---|---|---|
| 布局 | 左侧 300pt 列表 + 右侧内容，**dock 让位** | 内容占中栏，文件列表仍在 dock | 新增 `readingActive`：读文件或补丁时中栏换成「列表 + 预览」，dock 隐藏 |
| 列表宽 | `CBLayout.readerListWidth` = 300 | — | 新增 `readerListWidth = 300` |
| 列表头 | 标题 + 「项目名 · N 个文件」+ 刷新 + 返回 | — | 同构（返回用 ×） |
| 列表来源 | 读文件 → 项目文件；看补丁 → Git 变更 | 只有文件 | 两种都支持 |
| 内容头 | 文件名 + 行数/字节 + 图标按钮 | 文字按钮「换行 / 搜索 / 关闭」 | 改为图标按钮 |
| 行数 | 7（结尾换行不算一行） | 8 | 显示层修正 |
| 退出 | 列表返回键 / 内容关闭 → 回到会话列 | — | `closeReading()` 同时清掉文件与补丁 |

交互一致性：点击列表里的文件在阅读布局内切换；点击变更行在布局内打开补丁；× 与关闭都退出阅读布局并恢复 dock。

仍未对齐：

- 内容区底色：GO 用 mygo 编辑器自绘的浅灰，Swift 是纯白（`editor.View` 不接受外部底色，需要编辑器层支持）。
- 文件列表：Swift 是带文件夹的树 + 搜索框；GO 是平铺列表（目录名作行尾后缀），没有搜索框。
- Markdown 语法着色：Swift 标题蓝色，GO 部分着色。

## 18. 文件列表：搜索框与目录树（本轮）

| 项 | Swift | GO 修正前 | 处理 |
|---|---|---|---|
| 搜索框 | 填充底 pill，放大镜在框内 | 无 | 新增 `fileSearchRow`，图标嵌在填充 pill 内，按文件名过滤 |
| 目录 | 可折叠的文件夹行，带文件数 | 平铺列表，目录名作行尾后缀 | 按一级目录折叠成文件夹行，默认折叠、点击展开；搜索时自动展开 |
| 当前文件 | 选中底色 | 无 | `previewPath` 对应的行加选中底色 |
| 返回 | 左箭头 | × | 换为 chevron-left |

搜索实现说明：GO 目前只按**路径匹配**过滤；Swift 的搜索同时匹配文件内容（命中行尾带放大镜）。内容搜索需要在 `internal/files` 上做全量读取，未实现。

仍未对齐：

- 内容区底色（mygo 编辑器自绘浅灰 vs Swift 纯白），需编辑器层支持。
- 文件夹图标配色（Swift 用绿色文件夹图标，GO 用统一灰色线性图标）。
- 内容搜索。

## 19. 设置页逐页核对：Agents / 通知

### Agents（已修）

| 项 | Swift | GO 修正前 | 处理 |
|---|---|---|---|
| 页头 | 「Agents」22pt + 副标题 + 工具栏 | 无 | 补齐标题、副标题 |
| 工具栏 | 搜索框 + 状态筛选 + 「＋ 添加 Agent」 | 无 | 补齐（按名字过滤、全部/已安装/未安装筛选、按钮打开 JSON 添加） |
| 行容器 | 一张卡片、行间发丝线 | 每行一张 `Raised` 卡片 | 改为同一张卡片 + 分隔线 |

### Agents（仍未对齐）

- Swift 行是「图标 + 名称 + 版本号 + 路径 + 开关 + ›」，点 › 进入子页编辑；GO 是「名称 + 已安装 + 路径 + 开关 + 行内可执行文件输入框」。**这是交互结构差异**：Swift 用子页面（`AgentEditorPage`），GO 用行内编辑。
- Swift 行显示 CLI 版本（`v2.1.292`），GO 只显示路径。
- Swift 自定义 Agent 与内置 Agent 同列在一条列表里；GO 分在下方「自定义 Agent」小节。

### 通知（未修，功能缺口）

Swift 有：会话停下时告诉我（开关）、静默阈值、等待标签着色、**播放提示音**、**Dock 图标弹跳**、**系统通知**（含「这个构建用不了」的提示）、以及两段页脚说明。
GO 只有前三项。缺的三项需要对应的行为实现（声音、Dock 徽标、UNUserNotification），不是纯样式，需单独立项。

## 20. 插件页的 AI 入口（本轮）

Swift 的插件页是一条「AI 写 → 检查 → 实测」的流水线；GO 只有「校验并测试 / 安装」，没有 AI 入口。后端其实早就支持（`aiapi` 的 `plugin` 模式 + `ai.PluginAuthorInstructions` / `PluginAuthorMessage`），缺的是界面。

已补：

| 控件 | 行为 |
|---|---|
| 需求输入框 | 「命令名或这个 Agent 做什么，例如 aider」 |
| **用内置 AI 写** | 有 API 密钥时出现：调 `plugin` 模式生成插件 JSON（去掉代码围栏），填入编辑框并**自动跑校验** |
| **复制提示词** | 无密钥时出现：把系统提示词 + 需求拼好写入剪贴板，供粘到任意外部 AI |
| **让 AI 修复** | 校验失败且配置了密钥时出现：把失败项拼进请求再生成一次 |
| **复制失败原因** | 校验失败且无密钥时出现：复制原始 JSON + 失败项 |

验证：用 `ui.Tester` 抓设置窗口的文本，确认无密钥时渲染「复制提示词」、有密钥（写入 `ai-key`）时渲染「用内置 AI 写」。

仍未对齐（Swift 有、GO 无）：

- Swift 会用本机证据喂给模型（跑 `--help`、探测会话目录、扫描 home 下的候选会话库）；GO 只把用户写的需求发过去，模型看不到本机事实。
- Swift 失败后自动把原因发回重写，最多 8 轮；GO 是手动点「让 AI 修复」。
- Swift 还有「…或者链接」的 https 导入与插件导出；GO 有 https 获取，没有导出。

## 21. 悬浮窗（本轮）

Swift 的悬浮窗是**独立面板**，harness 截不到、GO 的窗口也依赖真实窗口，因此先补了一个渲染钩子（`OpenFloatingForRender` / `FloatingViewForRender`），再用「Swift 代码结构 vs GO 渲染图」对照。

Swift 的 `FloatingRootView` 结构：`TopBar → [ProjectMenu] → HStack(Pane + [Drawer]) → [错误条] → StatusBar`，且**主题恒为 dark**。

| 项 | Swift | GO 修正前 | 处理 |
|---|---|---|---|
| 主题 | 恒为深色（面板是叠加层） | 跟随应用外观 | 渲染时切到深色调色板，退出时恢复 |
| composer 位置 | 面板内的空态（pane 内容） | 常驻底部一行 | 移到 pane 内，仅无会话时出现 |
| 底部 | `FloatingStatusBar`（状态点 + LIVE/IDLE + Agent + 项目 + 快捷键提示） | 无 | 新增状态栏 |
| composer 里的项目名 | 无（项目名在状态栏） | 有，重复 | 移除 |
| 渲染能力 | — | 无窗口时画不出来 | 加 `OpenFloatingForRender` / `CloseFloatingForRender` / `FloatingViewForRender` |

验证：渲染 760×460 面板，确认深色、顶栏、空态标题与 composer、状态栏（● IDLE · Claude Code · parity-repo · ⌘L 会话 · ⌘T 新建）都在位。

仍未对齐：

- Swift 的 `FloatingComposer` 是 489 行的完整卡片（附件、模型、多行）；GO 是单行输入 + Agent 选择 + 启动。
- 状态栏的「唤出热键」只在真实窗口注册后才有，headless 渲染里为空。
- Swift 的错误条（error banner）、项目菜单的上滑过渡动画未对齐。

## 22. 设置页深色 + AI 页 + 悬浮窗页（本轮）

### 深色模式：底色令牌

用 harness 的 `appearance dark` 生成 8 页参照，与 GO 深色渲染逐页比主色：

| 项 | Swift（暗） | GO 修正前 | 处理 |
|---|---|---|---|
| 设置窗口底色 | `#0D0D0F` | `#262628`（主窗口底色） | 新增 `Palette.SettingsGround`（亮 `#EFEFF0` / 暗 `#0D0D0F`） |
| 设置侧栏 | `#1C1C1E` | `#1C1C1E` | 新增 `Palette.SettingsSide` 固定它（亮 `#F5F5F7`） |
| 卡片 | `#1C1C1E` | 同 | 一致 |

修正后 8 页的侧栏与底色主色全部一致（含终端、Agents、通知、项目、高级）。

### AI 页（已修）

| 项 | Swift | GO 修正前 | 处理 |
|---|---|---|---|
| 顺序 | 服务器、模型、**API 密钥**、温度、回复上限 | 密钥在最后且不在卡片里 | 密钥并入卡片并移到模型之后 |
| 密钥控件 | 「保存在本机」+ 移除 | 状态点 + 输入 + 保存/清除 | 已配置时只留「移除」 |
| 测试连接 | 行内状态 + 「发一次」+ 两段页脚 | 独立区域、无页脚 | 改为设置行 + 页脚 |
| 「用于」区块 | 改写提示词 / 生成提交信息 两行 + 页脚 | 无 | 已补 |
| 页脚文案 | 三段说明 | 无 | 按 Swift 中文文案补齐 |

### 悬浮窗设置页（部分已修）

| 项 | Swift | GO 修正前 | 处理 |
|---|---|---|---|
| 行顺序 | 启用、快捷键、双击 ⌘、退出方式 → 毛玻璃、窗口暗度、终端不透明度 | 启用、快捷键、窗口不透明度、终端不透明度、玻璃效果 | 调整为 Swift 顺序 |
| 命名 | 毛玻璃 / 窗口暗度 / 快捷键 | 玻璃效果 / 窗口不透明度 / 热键 | 改为 Swift 用词 |
| 行布局 | 设置行（标题左、控件右） | 前两行用 `Field`（开关跑左、无标题） | 改为 `settingsRow` |
| 页脚 | 两段说明 | 无 | 已补 |

仍未对齐（需新行为，不是样式）：**双击 ⌘ 呼出**、**出现在哪个屏幕**、**覆盖菜单栏**、**打开时显示会话列表**。

### 附：一个既有缺陷

`TestDaemonTransportSpawnsAndReads` 偶发失败（5 次运行失败 1 次），该文件在本分支未改动，与本次对齐工作无关。

## 23. 文件内容搜索（本轮）

Swift 的文件搜索是「文件名 + 内容」，命中内容的行尾带一个放大镜；GO 之前只按路径过滤。

实际上 `internal/files` 早就实现了这套（`Service.Search`：先按名字匹配，其余**限次限大小**地读内容匹配，返回 `Name` / `Content` / `Truncated`），缺的是界面接线。

已接上：

- 搜索框内容变化时调用 `Service.Search`（8 秒超时、带代次号，结果过期即丢弃）
- 列表在有查询时改用搜索结果，而不是本地按路径过滤
- 内容命中的行尾显示放大镜图标

验证：新增 `TestFileSearchMatchesContent` —— 构造只出现在 README.md 正文里的关键词「twice」，断言只命中该文件且被标记为内容命中。

仍未对齐：Swift 会在内容命中时把文件夹自动展开并高亮到命中行；GO 只标出文件，不定位到行。

## 24. 内容命中定位到行（本轮）

上一轮接上内容搜索后，Swift 还有一半行为没对齐：从内容命中打开文件时，阅读器会落到命中行。GO 打开时总是从第 1 行开始。

已补：`fileRow` 点击内容命中时把查询记到 `previewFind`，预览加载完成后用 `firstMatchLine` 找到首个含该词的行并 `GoTo`（不区分大小写，忽略空查询），随后清空标记，避免重复跳转。

验证：新增 `TestFirstMatchLine`（三种情形：命中第 3 行、词不存在、空关键词），连同上一轮的 `TestFileSearchMatchesContent` 一起通过。

仍未对齐：

- Swift 的**内容命中会自动展开所在文件夹并高亮行**；GO 展开文件夹后跳到行，但没有行内高亮。
- **Agents 行的 CLI 版本号**（Swift 显示 `v2.1.292 · /path`）：GO 的 `internal/launch` 没有任何 `--version` 探测，需要新增探测（每个 Agent 起一个子进程，带上限与缓存）才能显示。

## 25. Agents 行的 CLI 版本号（本轮）

Swift 的 Agent 行是「名称 / `v2.1.292 · /opt/homebrew/bin/claude`」，版本来自跑一次 `--version`。GO 之前只显示「已安装 + 路径」。

已补：

- `internal/launch.Version`：跑 `<cli> --version`，3 秒上限；`ParseVersion` 取第一个像版本号的 token（支持 `2.1.292`、`v1.3.0`、`0.2.0-rc.2`）
- 设置页每次挂载时按 kind 各探一次（`sync.Map` 缓存 + 在途去重），答案落地后触发重绘
- 行内第二行改为 `版本 · 路径`；未安装显示琥珀色「未找到该命令」

验证：`TestParseVersion` 覆盖 5 种真实输出与 3 种无版本输出；渲染设置页确认 Claude Code `v2.1.292`、Codex `v0.164.0`、Pi `v1.4.0` 等与 Swift 一致。

已知差异：

- 探测失败（CLI 不认 `--version`，例如 OMP 的 shim）时不显示版本，Swift 那台机器上有 `v18.11.1`。
- 行的交互仍是「行内可执行文件输入框」，Swift 是「› 进入子页面」，这一条仍未对齐。

## 26. 菜单快捷键逐项核对（本轮）

把 Swift 的 `CodeBayApp.commands` 与 GO 的 `appMenuTemplate` 逐条对照，补齐缺口：

| 快捷键 | 动作 | 修正前 | 处理 |
|---|---|---|---|
| ⇧⌘N | 新建会话 | 有 | — |
| ⌘O | 添加项目 | 有 | — |
| ⌘W | 关闭标签 | 有 | — |
| **⇧⌘W** | **关闭窗口** | **缺** | 新增 File 项与 `closeWindow` |
| **⌘\** | **显示/隐藏左栏** | 菜单项无快捷键 | 补 `Cmd+\` |
| **⌘K** | **会话与文件（命令面板）** | 菜单无此项 | 新增 View 项与 `palette` |
| ⌥⌘R / ⌥⌘G / ⌥⌘T | 右栏 / Git 面 / 终端面 | 有 | — |
| ⇧⌘D | 亮暗切换 | 有 | — |
| ⇧⌘K / ⌘R / ⌘. | 清屏 / 重启 / 停止 | 有 | — |
| **⌘,** | **设置** | 菜单项无快捷键 | 补 `Cmd+,` |
| ⌘Q | 退出 | 有 | — |

配套：⌘\、⌘K、⌘, 原本也在视图层处理。菜单装上后同一次按键可能被处理两次（开关会翻两下），因此视图层现在只在菜单未安装时（`!a.platformReady`，含无头测试）才响应，真实应用交给菜单项。

验证：`TestAppMenuTemplate` 扩充为逐项断言快捷键与动作，并验证点击后动作被调用。

## 27. 通知渠道（本轮）

发现 schema 里早就有 `playsSound` / `usesNotificationCenter` 两个字段（沿用 Swift 的 settings.json 格式），但**没有任何代码读它们**：

- 系统通知一直在投递，用户却关不掉；
- 提示音从来没有响过。

已接上真实行为：

| 行 | 行为 |
|---|---|
| 播放提示音（`playsSound`） | 会话需要人时调用 `mygo.Shell.Beep()` |
| 系统通知（`usesNotificationCenter`） | 关掉后 `notify()` 直接返回，不再投递 |

顺带修了一个会在无头环境 panic 的问题：`mygo.NotificationsSupported()` 在 `App.Run` 之前调用会 panic（渲染设置页时就踩到了）。现在在 `SetupPlatform` 里取一次结果缓存到 `platform.notifyOK`，投递与提示文案都读缓存。

验证：`TestNotificationChannels` 覆盖默认开、显式关两种情形；渲染通知页确认 5 行按 Swift 顺序排列。

仍未对齐：**Dock 图标弹跳** —— mygo 只有 Dock 徽标与系统提示音，没有弹跳 API。要一致需要 mygo 增加该能力。

## 28. 阅读器底色与命中行高亮（本轮）

前几轮我把这两项记成「需要 mygo 编辑器层支持」，本轮查了 API，其实**已经支持**，只是没用：

- `editor.State.Theme *Theme`，且导出了 `editor.DefaultTheme(*ui.Theme)`；
- `editor.State.LineBackgrounds []LineBackground{First, Last int; Color ui.Color}`。

已实现：

| 项 | 做法 | 结果 |
|---|---|---|
| 阅读器底色 | `applyReaderTheme`：由窗口主题派生编辑器主题，把 Background 换成卡片色 | 采样代码区与行号槽，Swift/GO 均为 `(255,255,255)` |
| 内容命中高亮 | `applyReaderHighlight`：命中行写一条 `LineBackground`（琥珀 16%） | `TestReaderHighlightMarksTheMatchedLine` |

打开新文件时清掉上一条高亮（`previewMatchLine = -1`），避免标错行。

## 29. 悬浮窗设置项：出现在 / 打开时显示列表（本轮）

又是同一类问题：schema 里早有 `floating.appearsOn` 与 `floating.isDrawerOpen`（沿用 Swift 格式），代码没读。

| 项 | 之前 | 现在 |
|---|---|---|
| 出现在 | `placeFloating` 恒用鼠标所在屏幕，不可选 | 读 `appearsOn`：`mouseScreen` 跟随指针、`mainScreen` 用 `mygo.Screen.PrimaryDisplay()` |
| 打开时显示会话列表 | 抽屉状态与设置无关 | 面板出现时按 `isDrawerOpen` 决定抽屉是否展开 |

设置页补了两行（出现在 / 打开时显示会话列表），顺序与 Swift 一致；`TestFloatingScreenChoice` 覆盖三种取值。

### 剩下两项的可行性结论（已核实 API，不是推测）

| 项 | 结论 | 依据 |
|---|---|---|
| 双击 ⌘ 呼出 | **mygo 无法支持** | `mygo.GlobalShortcut` 只接受组合键（`Register(acc, fn)`），没有单独修饰键的全局监听 |
| 覆盖菜单栏 | **mygo 无法支持** | `WindowOptions` 只有 `AlwaysOnTop` 与 `AutoHideMenuBar`，没有高于菜单栏的窗口层级 |

这两项要一致，需要 mygo 侧新增能力；在 GO 仓库内无法实现。

## 30. 插件的本机证据与自动重写（本轮）

Swift 的插件流水线比 GO 之前强在两处，本轮都补上了：

### 30.1 本机证据

模型自己跑不了命令，所以要由应用把事实递过去：

| 事实 | 来源 |
|---|---|
| 可执行文件绝对路径 | `launch.Resolver().Resolve(name)`（找不到就明写 NOT INSTALLED） |
| 该命令自己的 flag 列表 | 新增 `launch.Help`：跑 `--help`，3 秒上限，取前 4000 字符 |
| 已存在的会话目录 | 只报 `~/.<name>`、`~/Library/Application Support/<name>`、`~/.config/<name>`、`~/.local/share/<name>` 里**确实存在**的 |

证据经 `ai.complete` 的 `evidence` 字段传到 `ai.PluginAuthorMessageWithEvidence`，并要求模型「只用这些事实，不要编造会话目录」。

### 30.2 自动重写

AI 写的插件校验不过时，不再只留着等用户点按钮：把失败项拼进请求、自动再生成一次，**最多 8 轮**（与 Swift 一致），到上限就停下并说明。手动粘贴的草稿不受影响（只有 `aiAuto` 的草稿会进入循环）。

验证：`TestPluginEvidenceLines`（证据渲染）、`TestPluginEvidenceListsOnlyRealStores`（临时 HOME，只报存在的目录、未安装不编造路径、空请求无证据）、`TestPluginRepairStopsWithoutAuto`（手动草稿/已通过/到上限三种不重写）。

## 31. Agents 子页（本轮）

Swift 的 Agent 行是「… 开关 ›」，点进去是那个 Agent 自己的页面（`AgentEditorPage`）；GO 之前把可执行文件输入框塞在行里。

本轮改成子页，且四个控件都对应**已有实现**的字段，不是空壳：

| 控件 | 存储字段 | 谁在用 |
|---|---|---|
| 启用 | `agents.<kind>.isEnabled` | `agentEnabled` → composer 与启动 |
| 可执行文件 | `executablePath` | `agentSettings` → 解析可执行文件 |
| 额外参数 | `extraArguments` | `agentSettings` → 启动参数 |
| 会话目录 | `sessionsDirectoryOverride` | `scan.go` → 会话扫描根 |

页头是「‹ Agent」返回、Agent 名称与版本/路径；底部一句说明「只影响这台机器上的这个 Agent，留空恢复默认」。

验证：`TestAgentDetailPageShowsTheOverrides`（子页五项文案齐全、返回清空状态）、渲染截图确认为卡片式四行。

## 32. 交付说明

### 32.1 这项工作做了什么

以 Swift 版 CodeBay 的**现行代码**为基准，把 CodeBay-GO 的外观与交互逐区域对齐，并在对齐过程中修掉若干真实缺陷（不是纯粹的样式调整）。

已完成区域见第 0 节「0.1 已对齐」表；每项都附了章节号、提交号或测试名。

顺带修掉的真实缺陷（都超出了「样式」范畴）：

| 缺陷 | 影响 |
|---|---|
| 终端颜色被界面色覆盖（`themeFor`） | 设置里选的终端主题从不生效 |
| 空态会话行文案与行高不一致 | 左栏多一种「没有记录」写法 |
| 仓库根在工作树列表里重复出现 | 同一检出显示两行 |
| 空白标签被算作「运行中」 | 左栏多一行、多一个绿点 |
| 通知的两个开关没有任何代码读取 | 系统通知关不掉、提示音从不响 |
| `mygo.NotificationsSupported()` 在 App.Run 前调用会 panic | 无头渲染崩溃 |
| `ExpandForRender` 写错展开键 | 渲染/诊断里项目永远不展开 |
| 菜单缺少 ⇧⌘W / ⌘\ / ⌘K / ⌘, | 快捷键与 Swift 不一致 |
| 菜单与视图层重复处理同一快捷键 | 一次按键可能翻两下 |
| `TestDaemonTransportSpawnsAndReads` 时序竞态 | 整包测试约 1/3 概率失败 |

### 32.2 验收步骤

```sh
cd /Users/wu/VibeCodeProjects/CodeBay-GO
go build ./... && go vet ./... && go test ./...
make build          # 产物：build/darwin-arm64/CodeBay Go.app 与 .dmg
```

截图对照（可选，需要本机装有 Xcode 与 Swift 版仓库）：

```sh
# 1) Swift 侧参照：在 /Users/wu/VibeCodeProjects/CodeBay 跑 UI harness
Scripts/run-ui-harness.sh settings --temp-storage
Scripts/run-ui-harness.sh /tmp/go-window/main-rail-scenario.txt --temp-storage
# 2) GO 侧渲染：写一个临时 main 调 state.SettingsViewForRender() / OpenFileForRender() 等钩子
#    （本工作期间用的脚本在 /tmp/go-window/ 与 /tmp/go-settings*/，未入库）
```

### 32.3 已知限制

1. **三项需要 mygo 侧新增能力**（已核实 API，不是推测）：Dock 图标弹跳、双击 ⌘ 呼出、覆盖菜单栏。
2. **允许的例外**：文字光栅化、原生控件（NSAlert/NSMenu/滚动条）、SF Symbols 手绘近似、命令面板无法实拍。
3. **未覆盖区域**：命令面板只做到参数级一致；Swift 的「分支」弹窗、工作树组对话框等细节未逐项比对。

### 32.4 合并

分支 `align/settings-window` 由 main 直出，可直接快进合并；合并后 main 上的验证命令同上。回滚只需 `git reset --hard 03544ec`（合并前 main 的位置）。

## 33. 左栏与中栏之间的那条线（本轮，用户反馈）

用户指出：Swift 版里这条线已经没有了，GO 还在。

### 查证

Swift 的 `ContentView.body` 是 `HStack(spacing: 0)` 直接拼 `projectRail` 与卡片栈，**两者之间没有任何分隔视图**；边界上那条线来自中栏卡片自己的 `.cbCard()` 描边（`edgeRest` 0.10、0.5pt）。

GO 的问题有两处叠加：

1. 我在左栏后面额外画了一条 `FillHeight` 的分隔线 —— **整窗高度**，而 Swift 的卡片描边只从卡片顶部（7.5pt 内缩处）开始，所以窗口顶部与底部本来不该有线；
2. 卡片描边用的是 `Border(1, Hairline)` —— 2 倍图下 2px、颜色 8%，而 Swift 是 `Border(0.5, edgeRest 10%)` → 1px、更明显但更细。

### 处理

| 改动 | 位置 |
|---|---|
| 删掉整高的分隔线 | `app.go` 根布局 |
| 卡片描边 1pt → 0.5pt | `rail.go` `card()` |
| 描边颜色 Hairline(8%) → 新增 `Palette.CardEdge`（亮/暗均 10%） | `theme.go` |

### 验证（采同一位置像素，2 倍图）

| y | Swift x=488 | GO x=488 |
|---|---|---|
| 10（卡片上方） | `(241,241,242)` 底色 | `(241,241,242)` 底色 |
| 200（卡片中段） | `(229,229,229)` 1px | `(229,229,229)` 1px |
| 1480（卡片下方） | `(241,241,242)` 底色 | `(241,241,242)` 底色 |

三者一致：卡片范围内一条 1px 的线，卡片上下为窗口底色，没有整高的分隔。
## 34. 多出来的几条线（本轮，用户反馈第二轮）

用户指出三处不该有的线，并说明「Swift 版里已经去掉了」。逐处查了 Swift 源码：

| 位置 | Swift | GO 修正前 | 处理 |
|---|---|---|---|
| 标签条与内容之间 | `TerminalAreaView` 是 `VStack(spacing: 0) { tabStrip; terminalSurface }`，**无分隔视图** | 多画了一条 `Box(1, Hairline)` | 删除 |
| 底栏（设置行）上方 | `ProjectRailView.footer` 只有 `HStack` + padding，**无上边线** | 多画了一条 `Box(1, Hairline)` | 删除 |
| 左栏右侧 | 卡片自带 0.5pt 描边（`cbCard`），栏与栏之间无额外分隔 | 描边在栏边读起来像「左栏的右边框」 | 用 0.5pt 的窗口底色盖住该处描边（`Left(railWidth)` 的 overlay），栏收起时不画 |

同时修掉本轮发现的三处相关差异：

1. **阅读布局**：Swift 是 `readerList.cbCard()` 与 `readerContent.cbCard()` 两张卡片、中间是窗口底色；GO 之前是一张卡片 + 1px 分隔线，已改为两张卡片。
2. **阅读器的当前行高亮**：只读预览不该有光标行底色，已把 `ActiveLine` / `Cursor` 设为卡片色（`Theme` 的零值表示「用默认」，不能用透明）。
3. **首行误高亮**：`previewMatchLine` 的 Go 零值是 0，直接打开文件会误标第 1 行；改为在 `loadPreview` 里置 -1。

验证（2 倍图采点）：

| 采样点 | 修正后 |
|---|---|
| 栏边界 x=488，y=200 / 1200 | `(241,241,242)` 窗口底色（无深色描边） |
| 栏边界 y=10 / 1480（卡片上下） | `(241,241,242)` 底色 |
| 标签条下方、底栏上方 | 无线条（此前分别在 y≈86、y≈1491 各有一条） |

> 说明：Swift 源码的卡片确实带 0.5pt 描边，harness 截图里这条描边也能量到（229）。按用户实机观感，GO 选择把这条缝盖掉；若要严格照源码保留，把 `app.go` 里那段 overlay 删掉即可。
## 35. 图标尺寸与字体（本轮，用户反馈）

### 35.1 图标偏小

采点（2 倍图，取墨迹包围盒）：

| 图标 | Swift | GO 修正前 |
|---|---|---|
| 搜索（放大镜） | 30×31 px | 24×24 px |
| 新建会话（画笔） | 31×31 px | 26×26 px |

原因：自绘 SVG 在 24 单位画布里留了 2 单位边距，按 16pt 绘制时墨迹只有 12–13pt，而 SF Symbols 接近满格。

处理：先用一个测量程序把每个图标的墨迹范围渲染出来，再把**块状图标**（folder / gear / search / cpu / terminal / panels / sidebar / macwindow / stack / refresh / moon / sun / pencil / bell / git-branch / wrench）的 `viewBox` 收紧到墨迹外框 + 0.6 单位；小箭头类（chevron / ellipsis / x / plus / check / list / arrow-up / sparkles）保持原样，避免过度放大。

复测：搜索 30×30、画笔 30×30（Swift 30×31 / 31×31），位置差 1–3px。

### 35.2 字体

Swift 的等宽字体栈是 `JetBrains Mono → SF Mono → Menlo`；GO 之前字体为空时直接用 mygo 的系统默认，没有这套回退。

改动：

1. `internal/app/fonts.go`：设计字体栈、按安装情况解析默认值、`ui.FontFamilies()` 过滤出等宽族并排序。
2. 终端字体：设置为空时按栈回退（装了 JetBrains Mono 就用它）。
3. 设置 → 终端 → 字体族：输入框可**筛选**，下方给出最多 6 个等宽族**芯片**，点一下即选中；第一个芯片「系统默认（<解析出的字体>）」用于清空。

验证：`TestFontStackResolves`（默认不为空、栈内成员识别、无匹配返回空）；设置页 tester 确认渲染出「字体族」「系统默认（…）」与 JetBrains 芯片。

## 36. Diff 行高（本轮，用户反馈）

编辑器默认行高是 1.5 倍字号（`view.setStyle` 里 `lineHeight <= 0 → 1.5`），补丁读起来偏挤。

按用户要求「稍微调高」：在 `diffViewer` 里显式设 `DiffState.LineHeight = 1.65`（常量 `diffLineHeight`），约比默认多 10%。

注：Swift 的补丁视图用的是终端行高（`settings.terminal.resolvedLineHeight`，默认 1.2），比 GO 现在更紧，这一处按用户实机感受取值，未跟随 Swift。

若还想更松/更紧，改 `internal/app/diff.go` 的 `diffLineHeight` 一个数即可。
## 37. Git 变更的闪烁与工具条（本轮，用户反馈）

### 37.1 切换文件时闪屏

原因：阅读布局是否成立由 `readingActive()` 判断，而它只看 `previewPath / diff / diffErr`。打开补丁时 `openDiff` 先把 `a.diff` 置空、再异步读，读的过程中三者都是空 → 布局判定为「不在阅读」，于是回到会话列；补丁到达后又切回阅读布局，看起来就是闪一下。

处理：新增 `diffPending`，在 `openDiff` 开始时置真、读到或出错时置假，`readingActive()` 一并计入；关闭补丁与 `closeReading` 也清掉它。切换文件时布局不再来回翻。

### 37.2 工具条文字按钮改图标

| 之前 | 现在 |
|---|---|
| ↑ / ↓ 文本 | chevron-up / chevron-down 图标 |
| 并排 / 统一 两个文字开关 | 一个布局图标：并排时为分栏图标、统一时为整块图标，点击切换 |
| 换行 文字 | wrap 图标（箭头折回） |
| 批注 文字 | note 图标；有批注时旁边显示条数 |
| 清空 文字 | trash 图标（仅在有条目时出现） |
| 关闭 文字 | x 图标 |

标题、增删行数（`+1 −1`）与改动计数（`0/1`）保持文字，与 Swift 的 `%1$ld of %2$ld` 一致。

验证：渲染确认头部为 `+1 −1 ⌃ ⌄ 0/1 [分栏] [换行] [批注] ×` 的图标串；闪烁为状态修正，无头渲染看不出来，靠 `readingActive` 的判定保证。
## 38. 收起左栏后的边距与红绿灯（本轮，用户反馈）

现象（收起左栏 + 阅读布局）：红绿灯压在「Git 变更」标题上；卡片贴住窗口左边，没有边距。

| 项 | 原因 | 处理 |
|---|---|---|
| 卡片没有左边距 | 根布局只加了上下/右内边距，左内边距固定为 0（左栏在那里时是对的） | 新增 `cardLeadingInset()`：左栏收起时返回 `cardInset` |
| 标题压红绿灯 | 阅读列表头部内距固定 12pt，卡片贴边时正好落在红绿灯下 | 左栏收起时头部内距改为 `railToggleLeading - cardInset`（与标签条同一基准） |
| 标签条位置 | 卡片左移了 `cardInset`，标签条会跟着右移 | 收起时同样减去 `cardInset`，保持绝对位置不变 |

验证：渲染「收起左栏 + 打开补丁」，头部标题起点在 85pt 处、卡片左侧留出 `cardInset`；再渲染「收起左栏 + 会话」，折叠按钮与标签从红绿灯右侧开始。
## 39. 文件搜索框改成单层面（本轮，用户反馈「突兀」）

之前是**两层表面**：灰色底槽里再放一个带描边的白色输入框，在白色卡片上读起来很吵。

Swift 的做法是一个面：`ProjectFilesPanel.searchField` —— `theme.chipOnPaper` 填充、`sidebarRowRadius` 圆角、高 `dockSearchHeight`=32、内部左右 9、外部 `hInset`=12，**没有描边**，注释写着「the fill is what says it is a field, which keeps the column's quietest control from being its loudest object」。

已改：

- 单一灰色药丸（Chip）高 32、左右内距 9、外部左右 12、圆角 8
- 输入框背景设为同色、描边设为同色（等于隐形），放大镜 11pt 在框内
- 有内容时右侧出现清空按钮（×）
- 底部留 7pt，与 Swift 的 `padding(.bottom, 7)` 一致

## 40. Agent 图标颜色（本轮，用户反馈）

两边的取色依据根本不同：

- **Swift**：`AgentKind.accent` 给每个 Agent 一套 `AgentAccent{base, soft, deep}`，且 `markStyle` 区分 `.color`（品牌原色画）/`.tile`（整块彩色）/`.tinted`（强调色染）。Claude / Codex / DeepSeek / Pi 是 `.color`，OMP 是 `.tile`，只有 OpenCode 是染的。
- **GO 之前**：把六个图标统统用**界面调色板的语义色**染色（Claude=Amber、Codex=Ink、OpenCode=Cyan、DeepSeek=Brand、OMP=Purple、Pi=Green）——这些颜色和品牌无关，所以看起来完全对不上。

已改为 Swift 的 `AgentAccent.base` 值：

| Agent | 颜色 |
|---|---|
| Claude Code | `D97757` |
| Codex | `10A37F` |
| OpenCode | `18181B`（暗色窗口用 `E4E4E7`，否则近黑看不见） |
| DeepSeek | `4D6BFE` |
| OMP | `F59E0B` |
| Pi | `F09082` |

验证：`TestAgentMarkColours` 逐项断言六个值，并断言 OpenCode 在暗色下不再是近黑。

仍存的差异：GO 的 Agent SVG 是**单色路径**，只能染一个颜色；Swift 的品牌图是多色原图（Claude 的橙、Pi 的多色），所以 GO 是「用品牌主色染的单色标」，观感比之前接近，但还到不了多色。要完全一致需要把品牌资产换成多色 SVG 并取消染色。
## 41. Agent 图标：改用 Swift 的品牌资产原色绘制（本轮）

上一轮只把染色换成了品牌主色，仍是「单色染」。这一轮查清了 Swift 的资产：

`Sources/CodeBay/Assets.xcassets/AgentIcons/*.imageset/*.svg` 里的六个 SVG **自带颜色**——Claude `#D97757`、Codex 渐变、DeepSeek `#4D6BFE`、OMP 深底 + 渐变、Pi 三色（`#4D9ABF` / `#F09082` / `#F1BE58`）、OpenCode 用 `currentColor`。

处理：

1. 把这六个 SVG 原样复制到 `internal/app/assets/agents/`（替换此前的手绘单色版）；
2. `AgentMark` 从 `ui.Icon`（按文字颜色染色）改成 `ui.Image`（按自身颜色绘制），`currentColor` 仍由 `TextColor` 注入——所以 OpenCode 在亮色下是深色块、暗色下是浅色块；
3. 渐变、多色都正常：渲染六个标记逐一核对，与 Swift 的品牌图一致。

验证：以 64pt 在亮/暗两种底色上渲染六个标记（`/tmp/go-window/marks-light.png`、套餐 `marks-dark.png`），并确认应用内标签上的 Claude 标记为橙色。
## 42. Agent 选择器带图标（本轮，用户反馈）

Swift 的 Agent 选择列表每一项前面有该 Agent 的标记；GO 之前是系统原生菜单，只有文字。

查证：mygo v0.7.4 的 `ui.MenuItem` 没有图标 API（`internal/platform.MenuItem` 有 `Icon` 字段，但没暴露到 `ui` 层），所以**原生菜单加不了图标**。

处理：用 `ui.Popover`（窗口内自绘、点外部或 Esc 关闭）替换那个原生菜单：

- 组合框：`composerAgentButton` → `agentPickerList` / `agentPickerRow`，每行 [标记 14pt][名称][选中打勾]，多选（组合框可以同时选多个 Agent）
- 悬浮窗：`floatingAgentButton` → `floatingAgentPickerList` / `floatingAgentPickerRow`，单选
- 新增 `OpenAgentPickerForRender`，无头渲染可核对这一层

验证：渲染确认六行分别带 Claude 橙太阳、Codex 蓝紫云、OpenCode 黑白块、DeepSeek 蓝鲸、OMP 深底紫 T、Pi 三色块，当前项右侧有勾。
## 43. Agent 管理页与自定义 Agent（本轮，用户反馈）

对照来源：Swift 的 `Scripts/run-ui-harness.sh settings --temp-storage`（场景里 `customagent Aider` 造了一个自定义 Agent），与 GO 同数据渲染逐项比对。

### 43.1 列表行

| 项 | Swift | GO 之前 | 现在 |
|---|---|---|---|
| 行首 | 强调色的**软色底圆角块** + Agent 标记 | 无图标，只有文字 | 26pt 软色块 + 标记（自定义 Agent 用其强调色 + 首字母） |
| 自定义 Agent | 与内置 Agent **同一个列表** | 单独一节、样式不同 | 并入同一张卡片，同一套行式样 |
| 命令缺失 | 行内「未找到该命令」+ ⚠ | 只在自定义节里一行小字 | 行内警告色文案 + ⚠ 图标 |
| 行尾箭头 | 纯 chevron | 带方框的按钮 | 纯 chevron（悬停才出现底色） |
| 未安装时的副行 | 版本 · 路径 | 只有路径 | 保持（版本探测在装了的时候才有） |

### 43.2 开关默认值

Swift 的 `AgentSettings.isEnabled` 默认 **false**（注释：没人装的 Agent 去扫描一个不存在的目录没有意义），并有一条「手工配置过的条目保留开启」的迁移。GO 之前默认 **true**。已改为同一套规则：`isEnabled` 显式为准则听它，否则只要用户配过可执行文件/会话目录/额外参数就算开启。

### 43.3 自定义 Agent 的编辑

GO 之前是「＋ 从 JSON 添加」弹一个 JSON 文本框；Swift 是**窗口内的第二层页**（`CustomAgentEditorPage`）。已改为：

- 「添加 Agent」「＋ 添加自定义 Agent」→ 打开编辑器页（新建）
- 自定义行尾的 chevron → 打开该定义的编辑器页
- 页内分组与 Swift 对齐：**身份**（名称、说明、强调色、官网）、**启动**（可执行文件、新会话参数、恢复参数）、**会话**（会话目录）
- 底部：移除（仅已有）、取消、保存；保存时按名字生成 id（`slug`），同名覆盖不新增

新增 `OpenCustomAgentEditorForRender` 供无头渲染核对这一页。

## 44. Agent 设置补齐（目标：全部补齐）

对照 `AddAgentPage.swift` 与 `CustomAgentEditorPage.swift` 逐项补：

### 44.1 自定义 Agent 编辑页

| 分组 | 字段 | 状态 |
|---|---|---|
| 身份 | 名称、说明、强调色、官网 | 已有 |
| 身份 | **图标选择器** | 本轮新增：10 个内置字形可选，选中项高亮；定义里存 `symbolName`，列表与选择器按它绘制（无则用首字母） |
| 启动 | 可执行文件、新会话参数、恢复参数 | 已有 |
| 会话 | **布局**（每项目一目录 / 共享） | 本轮新增，对应 `agentadapters.Scope` |
| 会话 | 会话目录 | 已有 |
| 会话 | **监视目录** | 本轮新增，逗号分隔，对应 `watchDirectories` |
| 会话数据库 | 数据库 / 表 / ID 列 / 标题列 / 时间列 / 项目列 | 本轮新增，**只读**——与 Swift 一致（这些名字来自插件，描述的是别人的 schema） |

### 44.2 添加 Agent 页

Swift 是三节（`official / custom / plugin`）的二级页。GO 之前点「添加 Agent」直接进编辑页。现在：

- 「添加 Agent」→ 二级页，顶部三个标签：**官方**（内置 Agent 的安装状态与版本）、**自定义**（说明 + 添加按钮）、**插件**（原有的 AI/JSON 插件流水线）
- 左上角「‹ Agent」返回列表

### 44.3 验证

- 渲染：编辑页显示 身份（含图标选择器）、启动、会话（布局/目录/监视目录）、会话数据库；添加入口页三个标签可切换
- `TestCustomAgentPieces`：slug 生成、逗号列表切分、参数切分、sqlite 块读取、强调色解析与回退

### 44.4 仍缺（明确记录）

| 项 | 原因 |
|---|---|
| ~~SQLite 会话扫描~~ | **已实现，先前误记**：GO 的 `agentadapters/customsqlite.go` + `internal/agentsqlite` 读只读库，`TestCustomReadsASQLiteStore` / `TestCustomFiltersByProject` / `TestCustomRefusesAnUnsafeIdentifier` 覆盖 |
| ~~内置 Agent 的安装命令提示~~ | 已在 §45 补齐 |

## 45. 内置 Agent 的安装指引（本轮）

对照 Swift 的 `AgentInstallPanel.swift` + `AgentInstallGuide.swift` 补齐：

### 45.1 数据

新增 `internal/app/agent_guides.go`，把六个内置 Agent 的指引按数据搬过来（与 Swift 逐条一致）：

| Agent | 最低版本 | 已适配 | 安装方式 |
|---|---|---|---|
| Claude Code | 2.0.0 | 2.1.292 | Homebrew / npm / 官方脚本 |
| Codex | 0.120.0 | 0.162.1 | Homebrew / npm / 官方脚本 |
| OpenCode | 1.0.0 | 2.0.32 | 四条 brew/npm/脚本（1.x 与 2.x 各一套） |
| DeepSeek | 0.2.0-rc.2 | 0.2.0-rc.2 | npm（含 dsh-tui profile 补充命令） |
| OMP | 18.1.20 | 18.11.1 | brew tap / bun / 官方脚本 |
| Pi | 1.0.0 | 1.3.0 | Homebrew / npm / 官方脚本 |

### 45.2 版本判定

`compareVersions` 比数字段，**预发布版低于同号正式版**（`0.2.0-rc.2 < 0.2.0`）；判定分四态：

- `missing`：命令解析不到 → 显示「安装方式」与全部命令
- `installed`：有路径但版本还没回来 → 「已安装，版本待确认 · 路径」
- `below`：低于最低版本 → 只给「升级方式」
- `supported`：符合 → 只显示版本

面板落在内置 Agent 的设置页底部：状态行、`需要的版本 ≥ x，已适配 y`、Swift 的 versionNote、可复制的命令块（Homebrew / Node.js·Bun / 官方安装脚本 三种标题）、DeepSeek 的 dsh-tui profile 命令、以及「打开文档」。

### 45.3 验证

- `TestAgentVersionVerdicts`：四个版本比较边界 + 三种判定 + 未知 Agent 无指引
- 渲染：未安装的 Agent 显示安装命令块，已安装的显示「已安装，版本待确认 · 路径」；版本探测会在打开该页时触发
## 46. 内置 Agent 的页面动作（本轮）

对照 Swift 的 `AgentSettingsRow`（展开态与动作菜单）补齐：

| 项 | Swift | GO |
|---|---|---|
| 打开官网 | 详情里一枚 `Open Website` | 已补：按 `AgentKind.homepageURL` 的六个地址 |
| 重置配置 | 动作菜单里的 `Reset Configuration` | 已补：清掉 `executablePath` / `extraArguments` / `sessionsDirectoryOverride` 三项覆盖 |
| 不可用的提示 | 行尾 ⚠（版本过低或缺失） | 已补：内置 Agent 在「已安装但版本不符」时显示 ⚠ |
| 编辑配置 / 打开配置文件夹 / 导出为插件 / 删除 | 自定义 Agent 的动作菜单 | 部分：编辑与删除在编辑页里；导出与打开文件夹未做 |

### 46.1 更正

§44.4 曾写「SQLite 会话扫描未实现」，**这是错的**——`internal/agentadapters/customsqlite.go` 早已实现只读扫描（含标识符校验、项目过滤、行数上限），并有三个测试覆盖。已在该处改正。

## 47. Agent 设置的剩余项（本轮续）

| 项 | 状态 |
|---|---|
| Agent 简介（`AgentKind.summary`） | 已补：六个内置 Agent 的中文简介显示在名字下 |
| 会话目录「选择…」 | 已补：系统目录选择框，选中即写入 `sessionsDirectoryOverride` |
| 自定义 Agent「导出为插件」 | 已补：把定义序列化为 JSON 复制到剪贴板 |
| 「打开配置文件夹」 | 已补：在 Finder 中显示 settings.json |
| 内置 Agent「完成」按钮 | GO 用页首「‹ Agent」返回，行为等价 |
| 图标选择器 | GO 用自绘字形集，Swift 用 SF Symbols；语义一致、字形集不同 |

至此 Agent 设置的字段与动作已与 Swift 对齐，差异只剩「字形集来源」这一条属于实现手段不同。
## 48. 设置窗口里的原生面板把主窗口顶到前面（本轮，用户反馈）

现象：在设置里点「选择…」选会话目录，面板关掉后回到的是**主窗口**，设置窗口落到后面。

### 48.1 原因

原生面板的 **parent** 参数写的是 `a.win`（主窗口）。macOS 把面板挂成主窗口的 sheet，主窗口因此成为活动窗口；面板关闭后焦点留在主窗口，设置窗口退到后面。

### 48.2 处理

| 项 | 改动 |
|---|---|
| 新增 `settingsDialogWindow()` | 设置窗口在用时返回它，否则退回主窗口 |
| 新增 `afterSettingsDialog()` | 面板关闭后把设置窗口重新前置 |
| 会话目录「选择…」 | 父窗口改设置窗口 + 关闭后前置 |
| 插件「选择文件」 | 同上；父窗口在 UI 线程取好再进 goroutine，避免跨线程读状态 |
| 新增 `openExternal()` | 「打开官网」「打开文档」之前误用了 `openLink`（那是会话深链解析器，非深链直接 return，等于点了没反应）；改为 `Shell.OpenExternal` 交给浏览器 |

### 48.3 同类风险排查

把设置窗口能触发的动作逐个过了一遍：

| 动作 | 是否可能切窗口 | 结论 |
|---|---|---|
| 选择会话目录（原生面板） | 是 | 已修 |
| 插件的选择文件（原生面板） | 是 | 已修 |
| 打开官网 / 打开文档 | 是（原来无效） | 已改为浏览器打开 |
| 导出为插件（剪贴板） | 否 | — |
| 打开配置文件夹（Finder） | 会让 Finder 前置 | 有意保留：这是用户要的结果 |
| 重置配置 / 保存 / 移除 / 开关 | 否 | — |
| 外观切换、语言切换 | 否（只换调色板） | — |
| AI 测试连接 | 否（网络） | — |
| 「添加项目」目录选择 | 只在主窗口的入口可达 | — |

## 49. 返回按钮与安装面板对齐（本轮，用户反馈）

| 问题 | 原因 | 处理 |
|---|---|---|
| 返回按钮像文字、高度不齐 | 用的是普通按钮里的 `‹` **字符** | 新增 `settingsBackButton`：12pt chevron-left 图标 + 文字同一命中区、垂直居中、悬停才有底色；三个二级页（Agent 详情、自定义编辑、添加 Agent）统一用它 |
| 安装面板左边缘没和卡片行对齐 | 面板与卡片行用了不同的内距 | 统一到 `agentPageInset`（14pt，与 `settingsRow` 的 PaddingStart 相同） |

验证（2 倍图逐行取左侧首个墨迹点）：卡片行 x=389，`已安装` / `需要的版本` / `versionNote` 三行同为 x=389–390，1px 差为字形左侧留白；按钮内的文字在 418（按钮自身内距），属预期。
## 50. 字符当图标的全库清理（本轮）

按要求把「用字符冒充图标」的地方全部换成绘制图标：

| 位置 | 之前 | 现在 |
|---|---|---|
| 设置行尾箭头（Agent 列表等） | `›` 字符 | `chevron-right` 图标（新增该图标） |
| 二级页返回 | `‹ 返回` | `chevron-left` 图标 + 文字（`settingsBackButton`） |
| 附件移除 | `×` | `x` 图标 |
| 文件搜索清空 | `×` | `x` 图标（`iconButton`） |
| 分支漂移 | `↑2↓1` 文本 | `arrow-up` / `arrow-down` 图标 + 数字（新增 `arrow-down`） |
| 插件校验结果 | `✓ / ✗` | `check` / `x` 图标 |
| 「新建工作树」「添加项目」 | `＋` 全角加号 | 新增 `addButton`：plus 图标 + 文字，一个命中区 |

保留的字符（不是图标）：

- `120×40` 的尺寸分隔符（终端行列数）
- `settings_state.go` 里的按键名称表（菜单快捷键）

测试影响：`TestBranchMeta` 的漂移用例改为「不产生文本」（由图标绘制），`TestDockFacesSmoke` 的断言改为检查两个计数与按钮文案。
## 51. 菜单栏（托盘）与 Swift 对齐（本轮，用户反馈）

对照 Swift 的 `DaemonMenuBarController` + `TrayMenu` + `TraySessionRow`：

| 项 | Swift | GO 之前 | 现在 |
|---|---|---|---|
| 顺序 | 会话 → 结束全部 → 分隔 → 打开 / 退出 | 显示窗口 / 悬浮窗 / 热键 → 分隔 → 会话 → 全部结束并退出 | 同 Swift |
| 会话区标题 | `会话 · N` | `会话列表 · N` | 同 Swift |
| 空态 | 置灰「没有活动的会话」 | 「没有打开的会话」 | 同 Swift |
| 会话行 | 图标 + 标题，悬停显示完整标题与路径，子菜单「打开 / 停止」 | 单选行、只有标题、点击切换 | 同 Swift（含 agent 图标、tooltip、子菜单） |
| 超过 8 个会话 | 「更多会话…」 | 无上限全列 | 同 Swift（8 行 + 更多会话…） |
| 结束全部 | 「结束全部会话…」，无会话时置灰 | 「全部结束并退出」直接退出 | 同 Swift，并加了确认框 |
| 打开 / 退出 | `Open`（⌘O）/ `Quit`（⌘Q） | 只有「显示窗口」 | 同 Swift，含快捷键 |
| 悬浮窗项 | 没有（由热键呼出） | 有「显示悬浮窗」与热键提示 | 已移除 |

实现要点：

- 会话行的图标是**运行时把 agent 的 SVG 画成 32×32 PNG** 再交给 `mygo.NewMenuIcon`（菜单项只收 PNG），每种 Agent 缓存一次；`TestTrayAgentIconRenders` 覆盖六个内置 Agent
- 子菜单「停止」走 `stopTab`（关闭该标签），「结束全部会话…」走 `confirmStopAll`（确认后逐个关闭）
- `TestTrayMenuTemplate` / `TestTrayMenuHasNoFloatingRow` 覆盖新结构与「托盘不再有悬浮窗项」
### 51.1 托盘图标的透明与模板（本轮续）

问题：会话行的图标带一块白色底。原因：无头渲染器把画面清成**不透明白**，单次渲染无法区分「白色像素」与「空白像素」。

处理：同一 SVG 分别画在白底与黑底上，逐像素解出 alpha 与真彩——

- `alpha = 1 - (白 - 黑)/255`（三通道平均）
- `颜色 = 黑底 / alpha`（黑底即「颜色 × 覆盖率」）

另：OpenCode 的素材是 `currentColor` 单色字形，Swift 以模板图渲染。GO 对这类标记用 `NewMenuIcon(…, template=true)`，让菜单按自身明暗上色；品牌多色标记保持原色。

验证：`TestTrayIconIsTransparent`（角落 alpha=0、非全透、非全覆盖），并把六个标记合成在深/浅两种底上目视确认。
### 51.2 菜单栏图标（本轮，用户反馈）

GO 之前自己画了一个「圆点 + 圆环」的图形当菜单栏图标，和 Swift 的形状无关。

Swift 用的是打包资产 `Assets.xcassets/menubarIcon.imageset`（18/36/54 三种尺寸，模板渲染意图 template）。

改法：把 Swift 的 `menubaricon-2x.png`（36×36，正好是 mygo 要求的 Retina 尺寸）复制进 `internal/app/assets/menubaricon@2x.png`，用 `go:embed` 嵌入，托盘直接用它，`IconIsTemplate` 保持 true 让系统按菜单栏明暗上色。

原来的绘制函数删除，避免两套图形并存。
## 52. 终端底色与卡片（本轮，用户两次反馈后定稿）

第一版按 Swift 的做法把终端背景强制成卡片色（" + BT + "applyTerminalGround" + BT + "），代价是终端主题自带的底色失效。
用户明确要求「主题要能带来自己的底色」，于是反过来做：

**卡片跟随主题的底色。**

- " + BT + "terminalOptions()" + BT + " 不再改写主题的 " + BT + "Background" + BT + "，终端按主题自己的底色画
- 新增 " + BT + "terminalGround()" + BT + "：按当前外观取所选主题的背景色（未选则用内置 light/dark 调色板的底色）
- 中栏卡片、空态 composer、悬浮窗根背景都改用 " + BT + "terminalGround()" + BT + "，于是「卡片 == 终端网格」始终成立
- 其他卡片（右栏、阅读布局）仍用 " + BT + "palette.Surface" + BT + "，主题只影响终端那一列

采点验证（2 倍图）：

| 外观 | 中栏卡片 | 终端/composer | 右栏卡片 | 窗口底色 |
|---|---|---|---|---|
| 亮 | " + BT + "(253,253,254)" + BT + " | 同左 | " + BT + "(255,255,255)" + BT + " | " + BT + "(241,241,242)" + BT + " |
| 暗 | " + BT + "(15,15,17)" + BT + " | 同左 | " + BT + "(28,28,30)" + BT + " | " + BT + "(38,38,40)" + BT + " |

测试：" + BT + "TestTerminalGroundFollowsTheTheme" + BT + " —— 亮/暗下 " + BT + "terminalGround()" + BT + " 都等于所选主题的 " + BT + "Background" + BT + "；把暗色主题换成 " + BT + "acrylic-dark" + BT + " 后，底色随之变成 " + BT + "202020" + BT + "。

> 与 Swift 的差异：Swift 让卡片决定终端底色，这里让终端主题决定卡片底色。二者都保证「没有接缝」，但谁做主不同——按用户要求取后者。

### 52.1 改主题后终端不变色（本轮，用户反馈）

现象：在设置里换终端主题，卡片底色变了，终端里的文字/背景没变。

原因：终端的主题只在**新建会话时**通过 `terminalOptions()` 交给终端；已经跑着的终端保留旧配色。卡片每帧按 `terminalGround()` 重算，所以只有卡片变。

改法：新增 `applyTerminalTheme()` —— 用当前设置重建两套主题，对每个运行中的终端调用 `Term().SetTheme(theme, darkTheme)`（悬浮窗的镜像视图一并处理），然后：

- 设置保存成功后调用（`settingsWrite`），换主题立刻生效
- 切换亮/暗外观后调用（`toggleAppearance`），主题跟着外观切换

验证：`TestTerminalThemeFollowsTheSetting`（设置里选 `acrylic-dark` 后 `terminalOptions().Theme.Background` 为 `202020`；无运行终端时 `applyTerminalTheme` 安全空转）。
### 52.2 字体族芯片压住下面的横线（本轮，用户反馈）

字体族那一行下面还有一排可选字体的芯片，芯片行与下一行的分隔线之间没有留白，看起来像横线压在了芯片上。

改法：芯片行之后补 10pt 的空白（`ui.Box(c).Height(10)`），与 `settingsRow` 的 `PaddingY(9)` 相当。

> 无头渲染只能画设置窗口的可视区域（720×640），字体族一行在主题卡片下方，需滚动才可见，这一处靠布局改动保证，请实机确认。
## 53. 暗色下设置页的输入框与按钮（本轮，用户反馈）

现象：暗色设置页里，输入框是白底、暗色字几乎看不见，「保存」「发一次」「重建」这些按钮也是白底。

### 53.1 根因

设置窗口**从来没有调用过 `c.SetTheme(...)`**。主窗口（app.go）与悬浮窗（floating.go）各自设了主题，唯独设置窗口没有——它里面的 `TextInput`、`Button`、数字步进器都用 mygo 的默认亮色主题绘制，而我们自己的文字颜色是暗色的，于是白底暗字。

### 53.2 处理

在 `settingsWindowView` 开头加 `c.SetTheme(p.Theme())`，一次覆盖全部八个页面以及页内的弹窗。

### 53.3 顺带修掉的一处

Agent 列表对「已安装但版本还在探测」的 Agent 也显示了 ⚠。改为只在**版本已知且低于最低版本**时才提示，避免每次打开都闪一下警告。

### 53.4 检查范围

逐页渲染暗色确认：通用、Agents、终端、悬浮窗、通知、AI、项目、高级——输入框、按钮、步进器、下拉均为暗色底 + 浅色字。
## 54. 左栏「项目」分区标题的两个图标（本轮，用户反馈）

### 54.1 图标尺寸",
"",
"之前用的是通用 " + BT + "chromeButton" + BT + "（22pt 命中区，图标按 0.52 倍绘制 → 实际 11.4pt），的确偏小。",
"",
"新增 " + BT + "headerButton" + BT + "：24pt 命中区、7pt 圆角、" + BT + "theme.label" + BT + " 取色、悬停才有底色；图标统一 **" + BT + "headerIconSize = 14" + BT + "**，与左栏底部「设置 / 主题切换」的控件同重（那几个是 " + BT + "chromeButton(26)" + BT + " → 13.5pt）。",
"",
"期间试过按 Swift 的 " + BT + "folder.badge.plus" + BT + " 墨迹（37px @2x）把文件夹图标放大到 18pt，用户反馈偏大，已回到 14pt 与全应用一致。",
"",
"复测：文件夹 28px、省略号跨度 24px（2 倍图）。",
"",
### 54.2 「更多」菜单的内容

Swift 的 `moreMenu` 只有一个「排序方式」分组，三选一：按名称 / 按最近使用 / 按活跃度，当前项带勾。GO 之前是「重新扫描全部项目 / 添加项目…」，与 Swift 不一致。

已改为同样的三项，并真正生效：

- 新增 `projectSort`（默认 `name`）与 `applyProjectSort()`：按名称（忽略大小写）/ 最近使用（`LastOpenedAt` 回退 `CreatedAt`）/ 活跃度（该项目运行中的会话数，相同则按名称）
- 加载项目后与菜单选择后各排序一次
- 「重新扫描」入口从该菜单移除（Swift 的标题栏里没有它）

验证：`TestProjectSortOrdersTheRail` 覆盖三种排序；渲染采点见 54.1。
### 54.3 「添加项目」的图标（本轮，用户反馈不好看）

14pt 下把候选逐个渲染比对（每种都画 14 / 16 / 22 三个尺寸）：

| 方案 | 14pt 观感 | 结论 |
|---|---|---|
| 文件夹内嵌加号（原） | 加号挤在文件夹肚子里，笔画打架 | 弃用 |
| 文件夹 + 右下角实心徽标（加号挖空） | 14pt 下徽标糊成一个点，挖空的加号看不见 | 弃用（这是 Swift `folder.badge.plus` 的形状，但我们的图标是单色描边，挖空后信息量不够） |
| 文件夹 + 右上角外挂加号 | 加号与文件夹轮廓相交，像画坏了 | 弃用 |
| 圆角方框内加号 | 清楚，但更像「新建文件」 | 备选 |
| **纯加号** | 与旁边的省略号同重，两个控件成对；左有「项目」二字，语义明确 | **采用** |

最终 `folder-plus.svg` 换成一个 2.1 描边的纯加号；图标名沿用，调用处不变。
## 55. 模态框打开时接缝处出现一条亮线（本轮，用户反馈）

现象：关闭标签的确认框打开后，左栏与中栏交界处有一条竖着的亮线。

原因：§33 里盖住卡片描边的那层是**窗口级 overlay**（`ui.Overlay`）。窗口级 overlay 在列构建完成之后才绘制，而模态蒙层是列内绘制时注册的——于是这层「窗口底色」画在了蒙层**之上**，蒙层压暗时它保持原色，就成了一条亮线。

改法：把这层遮盖移进**卡片内部**，作为卡片的第一个子元素（`Absolute().Left(-0.5)`，宽 0.5，窗口底色）：

- 卡片描边在子元素之前绘制，所以它照样被盖住（采点：x=488 为窗口底色 `(241,241,242)`，x=489 起为卡片色 `(253,253,254)`）
- 模态蒙层是卡片之后注册的，于是会把它一起压暗，不再露出亮线

顺带确认：负偏移 `-0.5` 在 `Absolute()` 下有效；用 `Left(0)` 时会被卡片的描边宽度推后一个像素，盖不住描边。
## 56. 主题底色覆盖全部卡片（本轮，用户反馈）

§52 只让**中栏**跟随终端主题。用户要求右栏、文件预览、diff 的卡片也一起跟随。

### 56.1 改动

| 位置 | 之前 | 现在 |
|---|---|---|
| 右栏（dock）卡片 | `palette.Surface` | `terminalGround()` |
| 阅读布局：列表卡片 / 内容卡片 | `palette.Surface` | `terminalGround()` |
| 文件预览的编辑器底色 | `palette.Surface` | `terminalGround()` |
| **diff 视图** | 没有主题，用编辑器默认底（窗口底色） | 新增 `cardEditorTheme()`，与阅读器共用 |

### 56.2 diff 的底色

顺带发现 diff 面板本身也在用「窗口底色」画，和卡片不一致（亮色下 241 vs 253）。把阅读器那套编辑器主题抽成 `cardEditorTheme()`，阅读器与补丁视图共用：底色取 `terminalGround()`，只读视图隐藏当前行与光标。

### 56.3 采点（2 倍图，同一行扫过去）

| 外观 | 窗口底色 | 列表卡片 | 内容卡片（diff） |
|---|---|---|---|
| 亮 | `(241,241,242)` | `(253,253,254)` | `(253,253,254)` |
| 暗 | `(38,38,40)` | `(15,15,17)` | `(15,15,17)` |

测试：`TestReaderThemePaintsTheCard` 由「等于 `Surface`」改为「等于 `terminalGround()`」。
## 57. 窗口底色与卡片同色时无法分辨（本轮，用户反馈）

§56 让卡片跟随主题后，界面底色仍是固定的 `palette.Canvas`。碰到底色接近该值的主题，卡片与桌面就会糊成一片。

### 57.1 改法

新增 `windowGround()`：**从卡片底色推导桌面颜色**，而不是用一个固定值——

- 卡片偏亮（感知亮度 > 128）→ 桌面 = 卡片混 5% 黑（桌面略深）
- 卡片偏暗 → 桌面 = 卡片混 10% 白（桌面略亮）

这正是 macOS 的层次模型：亮色下卡片浮在更深的桌面上，暗色下卡片比桌面更亮。因为是从卡片算出来的，**任何主题都保证有这一档差**。

三处使用：根背景、左栏背景、卡片左缘的接缝遮盖（三者必须是同一个颜色）。

### 57.2 采点（2 倍图）

| 外观 | 桌面 | 卡片 | 色差 |
|---|---|---|---|
| 亮 | `(240,240,241)` | `(253,253,254)` | 13 |
| 暗 | `(39,39,41)` | `(15,15,17)` | 24 |

测试：`TestWindowGroundStepsAwayFromTheCard` —— 亮色桌面必须比卡片暗、暗色桌面必须比卡片亮，并在换成 `acrylic-dark`（`202020`）后仍然成立。
## 58. 双击能缩放、但按住拖不动窗口（本轮，用户反馈）

### 58.1 根因

mygo 的拖动分支有前提：目标元素**只能**是拖动把手——

```
if target.flags&flagDragWindow != 0 && target.flags&(interactive&^flagDragWindow) == 0 { ... startDrag ... }
```

而 `dragBand` 上写着 `band.DoubleClicked()`（自己处理双击缩放）。这个调用把元素标成**可点击**，于是它同时带上了 `flagClickable`，拖动分支被跳过——所以双击有效、拖动没反应。

### 58.2 改法

`dragBand` 只保留 `DragWindow()`，去掉自己的双击处理：mygo 在拖动区域上的双击会转给平台，macOS 按系统偏好执行（默认缩放，可在系统设置里改成最小化），比我们写死「缩放」更正确。

覆盖到的地方：左栏顶部红绿灯右侧的空白、标签条右侧的空白。悬浮窗的标题条本来就是纯 `DragWindow()`，不受影响。

> 说明：拖动无法在无头渲染里验证，需要实机确认。
## 59. 「选中」底色在主题背景下过于突兀（本轮，用户反馈）

### 59.1 根因

控件里凡是「悬停 / 选中 / 芯片」的底色，用的都是**固定**的界面色 `palette.Chip` / `Hover` / `Selection`。主题把卡片刷成近黑之后，这些固定灰就成了一块亮方块。

### 59.2 改法

新增 `Palette.onGround(ground)`：把这四个填充色**从所处的地面推导**出来——

| 用途 | 取值 |
|---|---|
| `Chip`（选中/开启） | 地面混 10% 文字色 |
| `ChipHover` | 地面混 16% |
| `Hover`（悬停） | 地面混 6% |
| `Selection`（选中行） | 地面混 9% |

在每一处重建调色板的地方接上 `.onGround(a.terminalGround())`：加载、系统外观变化、切换外观、设置保存。因为改的是调色板本身，**所有**用到这几个色的控件一次性生效——标签条、左栏行、右栏行、文件列表、diff 工具条、composer、悬浮窗。

### 59.3 采点（2 倍图）

| 外观 | 卡片地面 | 选中芯片 | 差 |
|---|---|---|---|
| 亮 | `(253,253,254)` | `(240,240,241)` | 13 |
| 暗 | `(15,15,17)` | `(29,29,31)` | 14 |

两档都是「同一色系、差一档」的层次，不再出现与背景无关的亮块。
## 60. 重新打开多出空白标签、恢复的标签没有图标（本轮，用户反馈）

### 60.1 多出来的空白标签

`ensureBlankTab` 在 `Reload` 里就调用，而恢复标签是之后**异步**跑的（`go a.restoreTabs()`）。所以启动时先看到一张空白页，会话恢复回来后再追加——空白页没人收。

改法：恢复结束后，只要恢复出至少一个会话，就 `dropBlankTabs()` 并选中第一个恢复的标签；一个都没恢复时保留空白页（与之前一致）。

### 60.2 恢复的标签没有图标

标签的图标取自 `tab.AgentKind`，而 `terminal-tabs.json` 之前**不存 AgentKind**；恢复时靠会话自己报的 agent 反查，查不到就成了空。

改法：

- `tabs.Tab` 增加 `agentKind` 字段（JSON 追加字段，Swift 端读这个文件时忽略未知键，仍是双方可读的格式），保存时写入
- 恢复时按「会话自己报的 agent → 文件里记的 `agentKind`」依次取；名字同样回退，实在没有就用 kind 原文，保证标签一定有标记

### 60.3 composer 输入框底色

输入框 `TextArea` 的背景来自 ui 主题的 Surface，而 composer 卡片已经是主题底色，于是输入区比卡片浅一档。改为 `Background(ground)` + `Border(1, ground)`（同色即隐形），采点：卡片、卡片内输入区、栏目地面在暗色下都是 `(15,15,17)`。
## 61. 命令面板：长标题糊在一起、输入时闪屏（本轮，用户反馈）

### 61.1 标题糊在一起

会话标题里带换行和整段命令输出，而结果行的文字没有限制行数——`Ellipsis` 只截断不换行，标题于是折行铺满、压到下面几行上。

改法：

- 新增 `paletteLine`：把标题折成一行（所有空白折叠为单个空格），超过 `110` 个字符加省略号
- 结果行与副标题都加 `MaxLines(1)`，双重保险

### 61.2 闪屏

两处原因：

1. 列表高度按结果数量算，每敲一个字结果变化 → 面板高度跳动
2. 每次搜索开始就把旧结果清空（`st.sessions = nil`），列表先变空再填回来

改法：

- 有结果时列表高度固定为 `paletteListHeight`（由 424 收到 344，约 8 行），面板不再随结果缩放
- 搜索期间**保留旧结果**，新结果到达时整体替换（`gen` 计数已保证过期结果被丢弃）

验证：`TestPaletteLineFoldsLongTitles` 覆盖换行折叠、空白折叠与超长截断。

## 62. Agent 选择器悬停没有反应（本轮，用户反馈）

### 62.1 根因

选择器每一行的悬停底色用的是 `palette.Hover`。第 59 节把这几个填充色改成「从所在地面推导」（`Palette.onGround`），而窗口调色板是按**终端地面**推导的（亮色 `#FDFDFE`）；自绘弹出层的面板底却是 mygo 的 `theme.Background`，也就是 **canvas**（亮色 `#F1F1F2`）。

于是亮色下悬停色落在面板上只差一档：

| | 面板底 | 旧悬停 | 差 |
|---|---|---|---|
| 亮 | `(241,241,242)` | `(240,240,241)` | 1 |
| 暗 | `(38,38,40)` | `(29,29,31)` | 9（偏暗，不是浮起） |

1 个色阶的差肉眼看不出来，所以「鼠标移到 Agent 上没有任何反馈」。

### 62.2 改法

新增 `App.popoverPalette()`：`a.palette.onGround(a.palette.Canvas)`——弹出层里的悬停/选中色从**弹出层自己的地面**（canvas）推导，而不是页面地面。

用于两处自绘选择器：composer 的 `agentPickerList` / `agentPickerRow`，悬浮窗的 `floatingAgentPickerList` / `floatingAgentPickerRow`。

现在：

| | 面板底 | 新悬停 | 差 |
|---|---|---|---|
| 亮 | `(241,241,242)` | `(228,228,229)` | 13 |
| 暗 | `(38,38,40)` | `(50,50,52)` | 12 |

两档都是「离开面板一档」的浮起感，与暗色下其余行的悬停一致。

### 62.3 验证

- `TestAgentPickerRowHoverPaints`：无头渲染把指针移到 `Codex` 行上，断言行内像素变化 ≥ 8 个色阶；把该行改回旧写法时实测失败（`light: hovering the row moved it by 1 levels`）
- `TestAgentPickerHoverClearsThePopoverFill`：遍历全部 27 个终端主题 × 亮/暗两档调色板，断言悬停色与弹出层底色的差距 ≥ 6 阶
## 63. 输入框焦点边框是蓝的，和主题不搭（本轮，用户反馈）

### 63.1 根因

mygo 的文本框聚焦时把边框画成 **主题的 Accent**（`ui/form.go` 的 `inputBorder`），光标也用 Accent；而 `Palette.Theme()` 里把 mygo 的 Accent 映射成了**品牌蓝** `p.Brand`：

| 调色板 | 旧 Accent（= Brand） | 新 Accent（调色板自带的石墨） |
|---|---|---|
| 亮 | `#0066CC (0,102,204)` | `#3A3A40 (58,58,64)` |
| 暗 | `#0071E3 (0,113,227)` | `#D8D8DE (216,216,222)` |

于是每个输入框（composer、设置页、命令面板、重命名框……）一聚焦就多出一圈蓝边；composer 因为自动聚焦，蓝边一直挂着，最显眼。键盘 Tab 的焦点环同理，用的是 `p.Ring`（也是品牌蓝）。

### 63.2 改法

- `Theme()`：`t.Accent` 改为调色板自带的 `p.Accent`（设计令牌里的石墨色），并补上 `AccentHover`/`AccentPressed`（原先没设，还是 mygo 默认的蓝）与 `AccentText = p.OnInk`
- `Light()` / `Dark()` 的 `Ring` 从品牌蓝改为石墨：亮 `#3A3A40 @ 55%`、暗 `#D8D8DE @ 55%`

品牌蓝 `p.Brand` 仍留给链接（「显示更多」）、拖放高亮、选中的终端主题卡。附带地，开关、复选框、主按钮、自绘菜单的高亮也一起变成石墨——即 macOS 的「石墨」外观，和这套中性界面一致。

采点（2 倍图，输入框聚焦后的边框像素）：

| 外观 | 之前 | 现在 |
|---|---|---|
| 亮 | `(0,102,204)` | `(58,58,64)` |
| 暗 | `(0,113,227)` | `(216,216,222)` |

### 63.3 验证

- `TestThemeAccentIsTheChromesGraphite`：断言两套调色板的 `Theme().Accent` 是 `p.Accent` 而不是 `p.Brand`、`AccentText` 是 `OnInk`、`Focus` 是 `Ring` 且为中性色
- `TestFocusedFieldRingsInTheChromesInk`：无头渲染一个聚焦的文本框，取离底色最远的像素——即焦点边框——断言它是中性色；改回 `p.Brand` 时实测失败（`light: the focused field's border is {0 102 204}`）
- 渲染核对：composer 聚焦、通知设置页（开关）、自绘菜单高亮、Tab 焦点环，亮/暗各一遍，画面里不再有蓝色

## 64. 悬浮窗看不清、布局不对（本轮，用户反馈）

### 64.1 为什么看不清

面板用了系统的毛玻璃材质（`VibrancyHUD`），而这个材质**跟随应用的亮暗外观**——应用是亮色时它就是浅色的，深色界面的文字于是全糊在浅灰上。Swift 的对应做法是把面板外观固定成 darkAqua，mygo 没有这个 API。

改法：**面板自己画底色**——去掉毛玻璃，`floatingView` 的根背景用暗色 Surface。代价是没有系统模糊，但文字清晰、任何时候都一样。

### 64.2 会话抽屉关不掉

`applyFloatingPlan` 每次应用计划都按设置 `floating.isDrawerOpen` 把抽屉**强制打开**，关掉后下一帧又被打开。改为只在面板**从隐藏到显示**时播种一次。

### 64.3 新会话布局

- composer 原来是单行 `[输入框 | Agent | 启动]`，抽屉一开面板变窄，输入框被挤到只剩几个字。改为**两行卡片**：输入框一行，Agent 与「启动」一行
- 抽屉本身是面板的一列，所以打开时**面板加宽** `floatingDrawerWidth`、关闭时收窄（不低于最小宽度），与 Swift「抽屉切换改变面板宽度」一致

### 64.4 项目看不到

同样是 62.1 的连因：浅色材质上的浅色文字。面板改自绘暗底后，项目名（folder 图标 + 名称 + 下箭头）恢复可读。

### 64.5 当前效果

- 顶栏：项目（图标+名称+展开箭头）｜标签｜＋ / 抽屉 / ×
- 主体：终端；没有会话时是空态（标题+副标题+两行 composer）
- 抽屉：最近会话标题 + 列表；空态一句话
- 底栏：IDLE · Agent · 项目，右侧快捷键提示

## 63. 最后三个问题（本轮）

### 63.1 空白页刷新会多出一个终端

标签条的刷新按钮无条件显示，空白页（没有终端的标签）上按它就会启动一个空会话。改为：活动标签没有终端时不显示该按钮。

### 63.2 悬浮窗改宽度卡顿

上一轮让抽屉开合改变面板宽度（`SetSize`），实测有卡顿。按用户意见取「宽度不变」：抽屉改为占面板内的一列，面板尺寸不再变。

### 63.3 终端字符显示为方框

终端字体设置只给了一个族（Menlo 等），缺字形的 Powerline / Nerd Font 图标就成了方框。

mygo 的 `terminal.Font.Family` 支持**逗号分隔的族列表**，于是改为一条回退链：

- 用户选的族（或默认解析出的族）排第一
- 之后依次追加本机确实安装了的**等宽** Nerd Font / 符号字体：JetBrainsMonoNL Nerd Font Mono、JetBrainsMono Nerd Font Mono、Sarasa Term SC Nerd、FiraCode Nerd Font Mono、Hack Nerd Font Mono、Symbols Nerd Font Mono、Apple Symbols
- 只收等宽族：比例字体的回退字形会把单元格撑宽、破坏网格

本机实测：链为 `Menlo, JetBrainsMonoNL Nerd Font Mono, JetBrainsMono Nerd Font Mono, Sarasa Term SC Nerd, Apple Symbols`。

验证：`TestMonoFamilyChainKeepsTheChosenFontFirst`（首项是所选族、其余都确实安装、不重复、空设置也有结果）。
### 63.4 面板里的终端看不见

现象：有会话在跑（底栏 LIVE），但面板里看到的却是主窗口的空白页。

原因：窗口级 `Opacity` 被设成了「窗口暗度」设置值（用户这里是 0.65）。整个窗口只有 65% 不透明，终端画得再对也会透出后面的主窗口。这条在还有毛玻璃的时候说得通，现在面板自绘底色，它只会让内容透出去。

改法：

- 窗口 `Opacity` 固定为 1（面板不透明）
- 「窗口暗度」改为**调暗面板自己的底色**：底色 = Surface 向黑混合 `(1 - 窗口暗度) × 50%`（用户 0.65 → 深 17.5%）
- 「终端不透明度」仍然作用在终端绘制上（用户这里是 1，等效不透明）

## 64. 文件列表的悬停/选中底色占满整行（本轮，用户反馈）

右栏的文件行有自己的圆角与 `Padding(0, 6)`，但所在的滚动区没有留边距——行的底色于是从卡片左边缘铺到右边缘，看起来像整列被选中，而不是一行。左栏的项目行因为滚动区有 `Padding(5, 8)` 才不会这样。

改法：给右栏两处列表（项目文件 / 阅读布局的文件列表、Git 变更）的滚动区加 `Padding(4, dockGutter)`（`dockGutter = 8`），行底色于是两侧各缩进 8pt；行首的行内边距保持 6pt，图标位置不变。

### 63.5 面板里的终端只有一行

现象：面板里终端只画出最后一行（Claude Code 的状态行），其余是空的，光标在左边。

原因：面板主体是一个 `Row`，子元素（终端列与抽屉）**没有纵向拉伸**——Row 的交叉轴默认按内容高度排。终端列因此只拿到内容高度，网格算出来就是 1 行，终端把这一行居中画在中间。主窗口那条路径是层层 `Column`（默认拉伸），所以不出问题。

改法：给该 Row 加 `AlignItems(ui.Stretch)`。抽屉列本来就有 `FillHeight()`，一并受此影响。

> 终端渲染无法无头验证，需实机确认：面板里应当铺满顶栏与底栏之间的整块区域。
## 65. 纯终端标签的图标是一个灰块（本轮，用户反馈）

`AgentMark` 在找不到该 agent 的标记时，会画一个**纯色的圆角方块**。纯终端会话（`AgentKind` 为空）正好走到这条分支，于是标签上是一个灰块，看不出是什么。

改法：没有 agent 的会话改用 `terminal` 图标（`>_` 字形），颜色仍取原来的淡色。这样标签在「Claude Code 的橙色太阳」旁边也能一眼区分开。

### 63.6 抽屉收起后终端不跟着变、滚动会压住输入区

根因是**镜像视图的尺寸**：面板显示的是`MirrorView`，而`mirror.go` 的采样循环把镜像的网格**设成主窗口终端的大小**——

```go
if c, r := src.Size(); c != cols || r != rows {
    v.term.Resize(cols, rows)   // 108×38，主窗口的网格
}
```

于是无论面板多宽、抽屉开合与否，镜像永远是主窗口那个网格（108×38），画在面板里就会溢出：抽屉收起后不会重排，滚动时内容压到输入区上。

改法（两层）：

1. **面板改成「第二个客户端」**：会话在后台守护进程里时，`attachPanelView` 用 `daemon.attach` 再连一次该会话，新建一个以 `ResizeByConn` 的终端——它的网格由面板自己的视图决定（`prepare(term)` 绑定屏幕），抽屉开合与窗口缩放都会真正重排。本地会话（没有守护进程）退回镜像。
2. **镜像路径加 `Clip()`**：即使退回镜像、网格比面板大，也不会画到状态栏或输入区上。

> 需要实机验证：抽屉开合后终端应重新排版；终端里滚动不应压住底部状态栏。
### 63.7 抽屉总是自动打开、面板底色与终端不一致

**抽屉**：唤出面板时按设置 `floating.isDrawerOpen` 播种，而该值一直是 true。改为**每次唤出都收起**；开关状态写回设置（供设置页显示），设置页那一行也改成如实的描述「面板唤出时总是收起」。

**底色**：面板根背景用的是 `palette.Surface`，而终端画的是**终端主题自己的底色**（`#0F0F11`），两者差一档。

改法：新增 `floatingGround()` = 暗色终端主题的底色，再按「窗口暗度」调暗；根背景、终端视图（两个 attach 路径）都取它，于是顶栏、抽屉、终端、状态栏是一块颜色。

采点：面板顶栏 / 主体 / 底栏都是 `(11,11,12)`。
> **回退记录（§63.6 的第 1 条）**：把面板做成「守护进程的第二个客户端」那次改动，导致**从历史恢复终端失效**——二次 `attach` 没能拿到这个会话的画面（守护进程没有为第二个客户端出快照）。已回退，面板恢复用镜像视图，并保留 `Clip()` 与同色底色。
>
> 结论：镜像视图的网格永远等于主窗口的网格，这是当前架构的硬限制——面板只能裁切显示，不能按自身尺寸重排。要真正解决，需要守护进程支持**每个客户端各自的快照尺寸**，那是另一件工程。
### 63.8 抽屉一碰鼠标就自己收起

§63.7 让「唤出时收起抽屉」写成了在 `applyFloatingPlan` 里无条件置 false。而这个函数**每秒的 sync 都会调用一次**（`syncPlatform`），于是抽屉刚打开就被下一次 tick 关掉——表现就是「鼠标一动就自动隐藏」。

改法：只在面板**从隐藏到显示**的那一次（`!wasOpen`）收起抽屉。
### 63.9 切换项目回来标签没了 / 滚动后看不到输入行（本轮）

**标签丢失**：`switchFloatingProject` 里调用了 `model.reset()`，把面板的标签列表整个清空——切走再切回来自然就没有了。改为保留列表，只把选中项换成新项目里最后一个；面板的标签条本来就该记住它开过的会话。

**看不到输入行**：镜像的网格恒等于主窗口（108×38），面板装不下 38 行时，最后几行（包括 CLI 的输入行）落在可见区之下，被裁剪。在网格不能重排的前提下，唯一能让整屏可见的办法是**缩小字号**：新增 `floatingFitFont`，按面板可用宽高与网格行列数反算字号（下限 6pt、不超过正常字号），在镜像挂上、抽屉开合时应用。

> 代价：面板里字会明显变小。这是镜像架构的直接后果——要既不缩小又不裁剪，需要守护进程按客户端出快照。
### 63.10 让面板去适应网格，而不是把字缩小

上一版用缩小字号来让 108×38 的网格塞进 460pt 高的面板。改为**把面板做大**：

- 镜像挂上时 `sizePanelForGrid()` 按网格行列数与字号算出面板需要的宽高（单元格约 0.6/1.2 倍字号），并 `SetSize`；上限 1180×900，下限仍是最小宽高。
- `floatingFitFont` 保留为**兜底**：若网格大到超过上限，才按真实窗口尺寸缩小字号。

以 108×38、13pt 为例：面板约 882×680，字号保持 13pt，输入行完整可见。
### 63.11 不再跟着网格改窗口，改成一个更高的最小尺寸

上一版让面板按镜像网格自动定尺寸——用户实测更差（窗口被窗口管理器挤小、内容还是不动）。改为：

| 项 | 之前 | 现在 |
|---|---|---|
| 默认尺寸 | 760×460 | **900×700** |
| 最小尺寸 | 420×240 | **560×480** |
| 跟随网格自动改尺寸 | 有 | **删除** |

另外把 `fitFloatingFont` 挂到 `win.OnResize`：用户手动拖动窗口大小后，按新尺寸重算字号——窗口变大时字号回到正常值，变小时等比缩小，输入行始终留在可见区内。

> 镜像不能重排，所以「窗口变大 → 显示更多行列」做不到；能保证的是「窗口里的内容始终完整可见」。
### 63.12 面板跟着网格的宽高走，字号一律不动

用户明确了两件事：**不准缩小字体**、**窗口要跟着网格的宽高变**。于是删掉字号缩放，改成面板适配网格：

- `sizePanelToGrid()`：按网格行列数 × 字号单元格（0.6 / 1.2 倍）算出面板宽高，夹在最小 560×480 与最大 1800×1200 之间后 `SetSize`。
- 触发时机：镜像挂上时一次；镜像检测到网格变化时（主窗口改大小）再一次——`MirrorView.onSize` 回调经 `post` 回到主线程。
- `floatingFitFont` 与 `OnResize` 里的字号重算**全部删除**，字体始终是设置里的字号。

> 代价：主窗口的网格变了，面板窗口会跟着跳尺寸。这是「不缩放字号」与「镜像不能重排」两个约束下唯一自洽的做法。
## 64. 悬浮窗整体移除

悬浮窗（floating panel）在多次调整后仍达不到可用标准：镜像视图的网格受主窗口约束、面板尺寸与网格互相反推导致输入框被裁切、拖动窗口后内容不重排。经确认后**彻底移除该功能**，而不是继续打补丁。

删除内容：

- 源码：`internal/app/floating.go`、`floating_model.go` 及其测试；镜像视图 `mirror.go`、`mirror_options.go`、`mirror_test.go`（此前仅为面板服务）。
- 设置：`settingsPages` 去掉「悬浮窗」页（8 页 → 7 页）、`schema.go` 的 `floating` 分组与 `hotkeyFields`、`settingsFloatingPage` 与 `settingsPageBody` 的分支。
- 运行时：全局热键注册、`setupFloating`/`teardownFloating`、`syncPlatform` 里的面板跟随、托盘签名里的面板状态。
- 标签系统：`Tab.Surface == "floating"` 的所有过滤分支恢复为单一主窗口语义；`startFloatingSessionTab` 与渲染钩子 `OpenFloatingForRender` / `FloatingViewForRender` 一并删除。
- 测试：`TestFloating*` 删除；页数与冒烟测试的期望值改为 7 页；`cmd/render` 不再渲染面板截图。

保留：`floating-card` 只是终端配色主题名，与悬浮窗功能无关，继续保留。

> 旧的 `settings.json` 里残留的 `floating` 键会被设置加载器忽略——schema 里没有这个分组，不再写入也不再读取。


## 65. Agent 悬浮窗（按要求重做）

上一轮的悬浮窗被移除后，这一轮按「手机比例的 Agent 悬浮窗」需求从零重做：不再是主窗口的镜像视图，而是**一个独立面板**，直接复用现有会话的终端。

### 65.1 框架能力调研（MyGo v0.7.4）

| 需求 | API |
|---|---|
| 多窗口、无边框、透明圆角 | `WindowOptions{Frameless, Transparent, CornerRadius}` |
| 毛玻璃 | `Vibrancy`（macOS 走 NSVisualEffectView），窗口透明时内容画在材质之上 |
| 浮在所有 App / Space / 全屏之上 | `WindowOptions{Panel: true}`：macOS 上是非激活 NSPanel，`CanJoinAllSpaces + FullScreenAuxiliary`，并停在 floating window level |
| 位置与大小 | `Bounds / Position / SetBounds`，`OnMove` 只在移动后触发（无原因，用 `ignoreMove` 标志忽略自身写入） |
| 拖拽 | `ui.Element.HandleInput` 的 `InputPointerDown/Move/Up`（本地坐标），或 `DragWindow()` 交给系统 |
| 多显示器 | `mygo.Screen.Displays()/DisplayMatching`，每个 display 有 `Bounds`（含菜单栏）与 `WorkArea` |
| 全局快捷键 | `mygo.GlobalShortcut.Register("Alt+Space", fn)`，失败返回错误 |
| 窗口内快捷键 | `ui.Context.Shortcut(ui.Cmd, ui.KeyLeft)`，终端对 `ui.Super` 组合键**不消费**，交回应用 |

**缺失**：没有「只有一侧无圆角」的窗口级裁切，`CornerRadius` 四角同时裁。与用户确认后取方案 A：胶囊保持对称 22 圆角。

### 65.2 状态机与纯函数

```
Collapsed ──click──▶ Expanded ──drag bar──▶ Dragging ──release──▶ Snapped(edge)
   ▲                    │                      │                     │
   └────collapse────────┴──────────────────────┴──click──▶ Expanded ─┘
```

- `floating_geometry.go`：全部是纯函数——`snapEdgeFor`（四边判定，指针与窗体各测一次、并列时垂直边优先）、`capsuleRect`（半嵌入、沿边夹取）、`expandedRect`（原地放大并夹在工作区内）、`displayForRect`、`clampToDisplay`、`collapseTo`、`expandFrom`。
- 尺寸常量集中在一处：卡片 380×720、圆角 30、胶囊高 44、吸附阈值 48。

### 65.3 视图与数据

- 卡片：拖拽条 → 项目·分支胶囊 + 置顶/折叠/关闭 → `‹ Agent名 1/3 ›` 与分页点 → 会话行 → 提示气泡 → **终端视图**（`terminal.View`，与主窗口同一终端，不另起 PTY）→ 输入框（`Send` 写 stdin）→ 模型·effort·权限 → ⌘ 快捷键提示。
- 胶囊：Agent 色点 + 名称 + 状态（运行中 12s / 已完成 / 待确认 / 已退出），完成或待确认时变色；悬停时把状态换成最新一条输出（`previewLine`，去 ANSI）。
- 提醒样式抽成 `reminderStyle` 枚举：`none / tint / pulse / bubble`，`bubble` 预留给后续气泡实现。
- 深色版自行推导：glass `#1C1C1E`、选区底取强调色 22% 混色、次级文字 `#8E8E93`（对比度 ≥4.5:1）。

### 65.4 快捷键

- 面板内（仅面板持有键盘时）：⌘← / ⌘→ 切 Agent，⌘↑ / ⌘↓ 切会话，⌘Esc 收起。终端拿到 `⌘` 组合键会直接交回应用，所以不会和终端快捷键冲突。
- 全局唤起：`Alt+Space`（⌥Space），注册失败在设置页与菜单处给出原因；菜单「视图 → Agent 悬浮窗」是快捷键被占用时的兜底。

### 65.5 持久化

`settings.json` 的 `floating` 分组：`isEnabled / summonShortcut / edge / x / y / isCollapsed / isPinned / currentAgent / currentTab`。

- 位置按卡片矩形记忆（展开后的位置），胶囊半嵌屏幕时回溯到对应卡片再写入，因此下次展开落在同一处。
- 旧版残留的 `floating.hotkey`（对象）与 schema 冲突会让加载器判定文件损坏，所以新键改为字符串 `summonShortcut`，旧键原样保留不动。


## 66. 悬浮窗胶囊只留 Agent 图标（本轮，用户反馈）

用户贴出旧胶囊的截图（「● Clau… ⏵⏵ bypass… ‹」）说：不要显示那么多内容，只显示一个
Agent 对应的图标，小胶囊形态。折叠态据此重做：

- **内容**：胶囊上只画当前 Agent 的品牌图标（`AgentMark`，与标签栏、最近会话、Agent 选择器
  同一套 SVG），不再画名称、状态文字和展开箭头，也不再在悬停时把状态换成最新一条输出。
  名称与状态仍写进可访问性 `Label` 和原生 Tooltip：读屏与悬停提示还能拿到，但不占胶囊的版面。
- **尺寸**：由原来按文字伸长的宽条（上限 320×44）改成固定的小胶囊 60×36，圆角 18（高度一半）。
  常量集中在 `floating_geometry.go`：`floatingCapsuleWidth / Height / Corner / Mark`；
  `capsuleWidth(name, status)` 连同按字宽估算的 `textEstimate`、`isWide` 一并删除，宽度不再随文字变化。
- **状态**：改由胶囊底板表达。待确认（`reminderPulse`）= 红色描边 + 极淡红底；已完成
  （`reminderTint`）= Agent 自己的浅色底板；其余是玻璃底 + 细描边，指针悬停时底色略深。
  原来的色点、状态文字、红色文字等绘制代码与 `statusColor` / `reminderColor` / `reminderOutline` 删除。
- **吸附位置**：胶囊不再半嵌在屏幕外。半嵌时 60 宽的胶囊只剩 30 宽，图标会被切掉一半；
  现在完整落在工作区内、贴住吸附边（`capsuleRect`）。`capsuleRect`、收起/展开、拖拽落点的
  单测期望值同步更新（原先断言「半嵌」的 `capsule_shape`、`geometry`、`expand` 测试改为断言贴边且在屏内）。
- **交互不变**：整颗胶囊仍是拖拽把手，按下不移动即展开卡片；光标与悬停底色仍是可点的提示。
- **删除**：`floating_preview.go` 与其单测（`previewLine` / `stripANSI`）——胶囊不再预览输出行，
  这段代码没有别的调用方。`floating.dragBarWidth` 这个只写不读的字段一并删掉。

截图：`/tmp/codebay-go-floating-capsule-claude.png`（Claude，常规态，测试产出）、
`/tmp/codebay-go-floating-capsule-waiting.png`（DeepSeek，待确认，测试产出）、
`/tmp/codebay-go-floating-capsule.png` 与 `-dark.png`（`make render` 产出；渲染器里的悬浮窗
只有纯终端会话，所以胶囊上画的是终端图标）。

## 67. 退出确认：按钮顺序与文案（本轮，用户反馈）

用户贴出退出确认框的截图，说「按钮顺序很奇怪，而且内容太长」，并给出想要的顺序：

1. 取消　2. 后台运行　3. 退出

- **顺序**：`quitAlert.buttons` 现在是「取消 / 后台运行（有 daemon 时）/ 退出」。原来的顺序是
  「全部结束并退出 / 保留会话并退出 / 取消」，把最危险的一项放在最上面、取消放在最后。
- **文案**：原来标题「还有会话在运行」+ 正文「N 个会话正在运行。退出会结束它们。」都在说同一件事。
  现在只剩一行「N 个会话正在运行」，标题改成「退出 CodeBay」（macOS 上正文即粗体那一行，标题不进弹窗）。
  具体后果交给按钮本身表达：「后台运行」保留会话、「退出」结束会话。
- **默认按钮（回车）**：取第一个「离开」的按钮——有 daemon 时是「后台运行」，没有时是「退出」。
  取消永远是第 1 个但不是默认：历史反馈里「默认取消 + 回车」让用户觉得「点了退出没反应」，所以回车必须
  真的退出；同时把回车放在「后台运行」上，误按回车也不会结束正在跑的会话。
- **破坏性按钮**：只有「退出」标为 destructive（macOS 上标红），且只在有 daemon 时可选；无 daemon 时
  只有「取消 / 退出」两项。macOS 可能让回车不触发破坏性按钮，所以默认从不指向「退出」。
- **可测**：布局抽成 `quitAlert` 结构与 `quitAlertFor(keep, live)`，`TestQuitAlertLayout`、
  `TestQuitAlertChoice`、`TestQuitAlertTextIsShort` 覆盖按钮顺序、默认、破坏性、选择结果与文案长度。

## 68. 悬浮窗去掉吸附（本轮，用户反馈）

用户说「吸附的效果去掉，不喜欢吸附的这个效果」。折叠胶囊不再贴屏幕边、拖拽也不在四边附近自动
吸附，改成完全自由浮动：

- **拖拽**：胶囊跟着指针走，松开就停在原地（只夹在工作区内，不会拖出屏幕）；不再判断最近边、
  不再吸附。拖拽时的边缘高亮/描边反馈一并删除——它提示的正是「松开后会吸附到哪」。
- **收起/展开**：卡片收起成胶囊时在原地缩小（胶囊居中于卡片），展开再把卡片放回胶囊的位置；
  胶囊不再跳到最近的屏幕边。
- **删除的代码**：`floatingEdge` 类型与四边常量、`snapCandidate`、`snapEdgeFor`、`snapTarget`、
  `nearestEdge`、`snapHighlight`、`floatingSnapThreshold`、`floatingCapsuleCorners`；
  `capsuleRect` 化简为「以给定点居中 + 夹在工作区内」；`floatingState.edge`、`floatingSettings.edge`
  字段与 `persistFloating` 里的 `edge` 键删除；设置页「当前状态」不再显示「贴在屏幕边缘 · 右侧」，
  「重置位置」只忘掉屏幕位置。`phaseSnapped` 更名为 `phaseSettled`（现在只表示「拖拽落下后」）。
- **兼容**：settings.json 里遗留的 `floating.edge` 不再读取，schema 里也已移除——加载器对未知键
  「原样保留、不报错」，所以带旧键的文件照常启动，只是那个键不再有用。
- **单测**：吸附判定、贴边落点、胶囊四角形状等测试随代码删除（`floating_snap_test.go`、
  `floating_capsule_shape_test.go`）；几何测试改为断言「居中 + 夹在工作区内」与「收起/展开互为逆操作」。

## 69. 退出确认改成自绘卡片（本轮，用户设计稿）

用户给了完整的 macOS 风格设计稿（宽 440pt、圆角 22、左侧 48pt 圆形心跳图标、标题 17pt 半粗、
说明 13pt 次级灰、复选框、44pt 按钮行），要求按稿重做退出弹窗。原来的 `mygo.Dialog.Message`
（系统 NSAlert）无法满足，改成用 `ui` 自绘的独立小窗口：

- **窗口**：frameless + transparent + 固定尺寸（卡片 440×236 加四周 48pt 的阴影留白，窗口
  536×332），系统阴影关掉、由卡片自己 `Shadow` 绘制；打开时居中在主窗口上（主窗口隐藏时
  居中在屏幕工作区），`mygo.App.Focus()` + `win.Focus()` 取键盘。
- **卡片内容**（`quit_dialog.go`）：左侧 48pt 圆（浅蓝底 #E8F1FF + 蓝色心跳折线，深色改用
  #12305C / #6FB0FF）；右侧标题「N 个会话仍在运行」17pt 半粗，说明 13pt（单复数、有无 daemon
  各一版文案）；复选框「记住我的选择，下次不再询问」；按钮行：最左「退出」红字红描边透明底
  （不加粗）、右侧「取消」白底灰描边带 `esc` 键帽、最右「后台运行」实心 #0061E0 白字带 `⏎`
  键帽，为默认按钮。没有 daemon 时不给「后台运行」，只剩「退出 / 取消」。
- **键盘**：Return = 默认按钮（有 daemon 时后台运行，没有时退出）；Esc = 取消；Tab / ⇧Tab 在
  复选框与三个按钮间移动焦点，Space 触发聚焦控件。聚焦环用 `FocusVisible()` 判断，只在键盘
  导航时画，鼠标点击不出现。
- **对比度**：正文、标题、破坏性文字、主按钮文字在两种外观下都 ≥ 4.5:1，由
  `TestQuitDialogContrast` 用 WCAG 公式守住；破坏性按钮的描边单独断言「看得见」，
  避免看起来像禁用态。
- **英文**：标题按单复数分「%d session still running / %d sessions still running」，按钮用短词
  （Quit / Cancel / Leave Running）：卡片宽度固定 440，长标签会把按钮行顶出卡片（第一版
  「Keep in Background」就是这样溢出的）。
- **透明背景**：native UI 的根节点默认画主题背景色，而窗口比卡片大一圈（阴影留白），于是卡片外
  会露出一块矩形底色（用户截图里深色那片）。视图把主题的 `Background` 换成 `ui.Transparent`，
  根节点不再填充，窗口只显示卡片和它自己的阴影；`quit_test` 断言窗口四角像素 alpha 为 0。
  `make render` 的截图由 `quitFrame` 自己铺一块桌面灰，否则 PNG 只有透明底、看不出弹窗样子。
- **记住选择**：勾选后按下的答案写进 settings.json 的 `quit` 组（`asks: false` +
  `choice: "background"|"end"`），下次退出直接按记住的方式走、不再弹窗；设置页「通用」里
  新增「退出前确认」开关可重新打开询问。旧文件没有 `quit` 组时默认「询问」。
- **删除**：`quitAlert` / `quitAlertFor` / `quitAlertChoice` 与原生 `Dialog.Message` 调用，
  以及只测按钮索引的旧测试；新的 `quit_test.go` 覆盖渲染、Return/Esc、Tab+Space、无 daemon
  分支、记住选择的持久化、对比度。
- **截图**：`make render` 现在输出 `/tmp/codebay-go-quit-dialog.png` 与
  `/tmp/codebay-go-quit-dialog-dark.png`（`cmd/render` 的 `quitFrames`）。

## 70. 终端光标不会闪动（本轮，用户反馈）

用户说「发现了一个问题，终端渲染的光标不会闪动」。查下来是三件事叠在一起，都不是插件业务问题，
而是「谁给终端焦点、光标样式从哪来」：

- **终端从来没有焦点，光标按设计不闪**：插件的 `view.build` 只在 `v.focused` 时每 600ms 安排一帧
  闪烁（`c.After`），没聚焦就画成非聚焦光标（方块为空心、竖线不闪）。Swift 版每个终端面都会主动
  「抢」焦点：`TerminalHostView.makeNSView`（会话开始或切换标签时重建）调 `viewModel.focus()`，
  `TerminalAreaView` / `FloatingTerminalPane` 在 `isLive` 时 `terminal.focus()`，注释写得很直白：
  「a terminal needing a click before it accepts typing is the one thing a terminal panel must not do」。
  GO 版一直是「点一下才聚焦」，于是主窗口、悬浮窗里的光标都停着，改之前打字也必须先点一下终端。
- **pi 自己画假光标**：pi 的 TUI 默认把光标位置写成一个反色空格（`\x1b[7m` 包住），再用
  `\x1b[?25l` 把真光标藏起来（`resolveFakeCursors`），反色格子当然不会闪；它有一个文档化开关
  `PI_HARDWARE_CURSOR=1`（也写进它自己的 settings：`showHardwareCursor`），打开后就用真光标。
  它不是终端能画的，所以必须由启动环境告诉它。
- **设置不热应用，而且映射错一半**：`terminalOptions()` 只在 `terminal.New` 时读，设置页把「光标」
  从方块改到闪烁竖线，已开的终端不变（要新开标签或重启）；另外 `bar` / `underline`（应当不闪）也
  落到了会闪的分支，和设置页文案正好相反。

改动：

- **焦点跟随会话**：`App.focusedTerm` 与 `floating.focusedTerm` 记住「已把键盘交给哪个终端」。
  主窗口在会话出现/切换标签/从阅读器返回时对终端调用 `Focus()`，悬浮窗卡片展开或切换会话时同样；
  之后不再每帧抢焦点（用户点去别处、点悬浮窗输入框都不会被拽回来）。等价于 Swift 版
  「makeNSView 时 focus、updateNSView 不 focus」的规则。命令面板与终端搜索栏关闭时把「已交付
  的终端」清空，下一帧焦点回到终端——否则键盘停在一个已经消失的输入框上，打字没有反应。
- **热应用光标设置**：插件新增 `Terminal.SetCursor(style, blink)`（改 options 里的默认光标并重绘，
  程序自己用 DECSCUSR 选的光标仍归程序）；app 新增 `applyTerminalCursor()`，在 `settingsWrite`
  里和主题一起发给所有已开终端。
- **映射修正**：`terminalCursorStyle(name)` 统一表：`block/bar/underline` 不闪，`blinkBlock/
  blinkBar/blinkUnderline` 闪，缺省/未知按 `blinkBlock`。
- **pi 用真光标**：`buildEnvironment` 增加 `PI_HARDWARE_CURSOR=1`，和既有的 `FORCE_HYPERLINK`、
  `PI_FORCE_HYPERLINKS` 一样是「终端支持的文档化开关」，不冒充别的终端。已由 daemon 启动的
  pi 会话沿用启动时的环境，重启会话后生效。

验证：

- `internal/app`: `TestSessionTakesTheKeyboard`（主窗口）、`TestFloatingCardTakesTheKeyboard`
  （悬浮窗）用一个记录写出的管道终端断言「不点终端，按键也真的到达程序」；
  `TestTerminalCursorStyle`、`TestApplyTerminalCursor`（改设置后光标由方块变细竖线）。
- `third_party/mygo/plugins/terminal`: `TestFocusedCursorBlinkBuildsFrames`（聚焦闪、不聚焦/不闪的
  光标不排帧）、`TestSetCursorChangesTheOpenTerminal`（运行中换形状/闪烁立刻生效）。
- 实机探针：用隔离 HOME 起 pi 并加 `PI_HARDWARE_CURSOR=1`，插件画出的光标是一块 2×17px 的竖线，
  两帧相差的像素正好落在这块上（会闪），pi 界面本身没有出现标记字符。
- `make render`：`/tmp/codebay-go-tab.png` 里 shell 标签的终端光标画出来了（渲染器里终端现在也有焦点）。

## 71. 侧边栏同一会话出现两条（本轮，用户反馈）

用户恢复一条历史会话后，侧栏同时出现「π - 你好问候　运行中」（绿点）和「你好问候　39分钟前」两条，
并问：为什么不在原记录上显示？一个会话不该被恢复多次。

- **根因一：运行和历史的列表互不相识。** 侧栏先画「正在运行的 tab」再画「索引里的历史会话」，同一
  条对话自然各出现一次；tab 的标题来自终端标题、历史行来自索引，看起来还像两条不同的记录。
- **根因二：恢复不看是否已经在跑。** 点历史行直接 `launch.Resume` + 新开 tab，没有先看这条对话是不是
  已经 live 在某个 tab 里——同一条对话会起第二个 agent。Swift 版在这里有明确规则（`resume` 里先
  `tabRunning(session)`，注释是「one transcript never has two agents」），GO 版漏了。
- **根因三（顺带）：** 侧栏的运行列表把 Agent 悬浮窗的会话也算了进来，点它会把主窗口切到一个它自己的
  tab 条并不持有、且属于面板的 tab。

改动：

- **一行一个会话**：新增 `planRailSessions`，把运行中的 tab 并进历史行——会话在历史里显示时只有一行，
  行尾是绿点 +「运行中」，点击回到那个 tab；历史还没扫到的新会话（`SessionID` 为空）、或被折叠挡住
  的历史（超过 12 条）仍保留独立的运行行，运行中的东西不会从侧栏消失。
- **不重复恢复**：`openSession` 先查 `runningTabForSession`（同项目、主窗口、未退出），命中就切过去，
  不再 `launch.Resume`；命令面板、最近会话、侧栏都走这一个入口。
- **只算主窗口**：`liveTabs` 过滤 `tabOnSurface(tab, "main")`，面板的会话由面板自己显示（它们本来就是
  面板里新开的会话，不落 `terminal-tabs.json`）。
- **选中态**：正在跑的那一行（合并后的历史行或独立的运行行）用项目行同款选中底色。
- **删掉死代码**：`projectRow` / `sessionRows` 没有任何调用方（`groupRow` / `groupSessions` 早就是唯一
  的绘制路径），合并逻辑只留在 `groupSessions` 一处；运行行的「归档会话」菜单项不再对运行中的行提供。

验证：

- `TestPlanRailSessionsMergesRunningIntoHistory`：合并、折叠（被 limit 挡住的运行会话仍单独成行）、
  新会话（无 SessionID）单独成行。
- `TestResumeRunningSessionActivatesItsTab`：恢复一条已在跑的对话只切 tab，不新开、不二次启动。
- `TestRailDrawsRunningSessionOnce`：直接渲染侧栏——历史标题只出现一次、没有多余的独立运行行、
  「运行中」只出现一次；另有一条无索引记录的新会话仍画出自己的运行行。

## 72. 卡片底色统一回终端主题（含封面页）；水墨改成透明纸（本轮，用户反馈）

用户发来会话页截图：「原来的卡片颜色是和终端的背景色是一致的，改了之后就不一样了」；随后又强调
「之前统一了主页面的卡片都是使用终端的背景色啊，你看看，别搞错了」。

- **根因**：重做首页时把中栏主卡从 `terminalGround()` 换成了 `palette.Surface`（规格里的白面板），
  但终端仍按终端主题画自己的底色，于是卡片与终端之间露出一圈白边（solarized-light 下尤其明显）。
- **改法**：中栏主卡、阅读态两张卡全部恢复 `a.card(ui.Column(c), a.terminalGround())`；封面页也一
  样跟随终端主题，首页不再有自己的一套面板底色，`homeTokens.Panel` 一并删除。
- **右栏**：用户随后指出「右侧的卡片没有跟着变色」——工作树卡片仍在用 `palette.Surface`，改为
  `terminalGround()` 后三栏卡片与终端同色。
- **水墨适配**：`ink-light.jpg` 自带白纸、`ink-dark.jpg` 自带近黑纸，直接贴在米黄或主题色卡上会
  留下一块矩形。改为加载时把画作转成「透明纸」：每个像素保留画出来的墨色，alpha 取它与纸底的距离
  （`homeInkArt` / `homeInkAlpha`，深色纸底 `homeInkPaperDark = 0x15`），于是同一张画能落在白面板、
  solarized-light 的米黄或任意深色主题上；雾化与淡出也改为填充 `terminalGround()` 而不是面板色。

验证：

- `TestMiddleCardKeepsTheTerminalThemesGround`：把亮色终端主题设为 `solarized-light` 后渲染封面，
  取中栏状态栏空白处与右栏空白处的像素——都等于 `#FDF6E3`，且不等于 `palette.Surface`。
- `TestHomeInkOnlyOnTheBlankPageAndFadesWithTheDraft`：浅色下墨迹存在、输入后淡出为卡片底色；深色
  下白墨存在、同样淡出为深色卡片底色。
- `make render`：`/tmp/codebay-go-empty.png`、`/tmp/codebay-go-tab.png` 里卡片与终端内容同色，
  水墨贴在主题底色上，无白边/黑边。

## 73. 中栏与右栏合并成一张卡（本轮，用户反馈）

用户看过三栏同色的截图后提出：

> 中间和右侧的卡片，中间如果不要边距，合在一起，然后只保留一个分割线，对应侧的圆角也去掉。

- **布局**：`app.go` 的 `View` 里，原先「中栏一张卡 + 8 宽间隔 + 右栏一张卡」改成一张 `ui.Row` 卡：左半边是工作区（`Grow(1)`，放置 `terminalView`），右半边是 dock，两者之间只有 8 宽的分割条（命中区），条中间画 1px 规则线，颜色 `palette.Separator`（悬停/拖拽时换成 `palette.Faint`，保留原来的拖拽调宽手势）。由于是同一张卡，接缝两侧没有圆角，只有整卡四角是 `cardRadius = 14`。
- **dock 拆分**：`dockView` 拆成 `dockSeam`（规则线 + 拖拽、保存宽度）和 `dockBody`（face 切换 + 内容，`Width(resolvedDockWidth())`，不再自建卡片、不再有 `Surface` 底色）；dock 折叠时只剩左半边，仍是四角圆润的单卡。
- **水墨**：画作从卡片层挪到工作区列的 `Draw` 层（`main.Draw`），因此只铺在左半边、不进入 dock；它的裁切半径仍与卡片一致，贴左上角。
- **未改动**：打开文件/差异的阅读态仍是「列表卡 + 8 间隔 + 内容卡」两张卡（那个布局没有 dock，用户本轮未提）；如果要同样合并再说一声。

验证：

- `TestWorkspaceAndDockShareOneCard`：渲染 1280×820——接缝条在 y=120/400/700 三处都不再露出窗口底色（证明是一张卡），且条内最暗像素等于 `palette.Separator`（证明是一条规则线）。
- `TestMiddleCardKeepsTheTerminalThemesGround`：右半边仍取到终端主题底色 `#FDF6E3`。
- `make render`：`/tmp/codebay-go-empty.png`、`/tmp/codebay-go-tab.png` 中栏与右栏连成一张卡，中间一条分割线。
## 74. 分割线不再被拖走（本轮，用户反馈）

用户拖右侧栏的分割线后报：

> 右侧的侧边栏拖动的线，可以拖到其他地方去，我记得mygo有自己的Split view吧

- **根因**：第 73 节用的是 `ui.Draggable`。它的语义是「元素本身跟着指针走」——`Rigid` 只把位移限制在 `Bounds` 里，没给 `Bounds` 时就自由移动。于是分割条同时被两件事移动：dock 宽度变化让它在布局里左移、`DragOffset` 又让它再跟指针左移一遍（双重位移）；更糟的是 dock 宽度到 `dockMaxWidth = 560` 后被 clamp，元素却继续跟指针走，线就脱离 dock 边缘、停在指针处（截图里那条 ~#9A9AA0 的杂线就是悬停高亮状态的它）。
- **为什么没有直接用 `ui.Split`**：`ui.Split(c, &size, first, second)` 的语义是「first 固定 `*size`、second 占满剩余空间」，而我们需要的是「右侧 dock 固定宽度、左侧工作区占满」，直接用会把尺寸语义反过来（dock 随窗口伸缩）。所以只复用了它的分割线机制、没有用它的布局：`Dragged()` 读的是**每帧指针位移**（元素本身不动），把它累加到 dock 宽度上；并照它补了 `Focusable().Role(ui.RoleSplitter).Label(...)`、←/→ 每步 8 调整宽度、悬停/拖拽/键盘聚焦时线变 `palette.Faint`。
- **改法**：`internal/app/dock.go` 的 `dockSeam` 删掉 `ui.Draggable` / `ui.Local` 的双位移逻辑，改为 `dx, _, held := seam.Dragged()`（按住时 `seam.Focus()`，`a.dockWidth = dockWidthClamp(a.resolvedDockWidth() - dx)`），松手或键盘步进后由新助手 `saveDockWidth()` 落盘；规则线改由 `seam.Draw` 直接画在 8 宽命中条的中间（原来是一个 1px 子 Box，现在整条都能按下）；新增 `dockResizeStep = 8` 与 `dockUI.resizing` / `dockUI.resized`。
- **回归测试**：`TestDockSeamStaysOnTheDockEdge`——按住分割条向左拖 400（超过最宽限制）：dock 宽度停在 `dockMaxWidth`、规则线仍在新的 dock 边缘 `x = 704..712`、指针所在的 `x ≈ 307` 没有线；松手后按 →，宽度按 8 步进。把规则线故意改成「跟指针一起位移」时该测试会失败（已实测），确认它能挡住这个回归。

验证：`make test`、`make build`、`make render`（见本轮回复）。


## 75. footer 收紧凑；水墨裁掉画作自带的白边（本轮，用户反馈）

用户看过宽屏截图后说：

> 1、这个中间区域的footer，我感觉还有有点高，可以紧凑一点 2、还有中间区域的图片背景有一圈白色空白区域，特别是左右，没有填满，现在这样应该可以铺满。

- **footer**：`internal/app/theme.go` 的 `statusBarHeight` 40 → 32，`homeFooterFont` 12 → 11，左右内边距与间隔保持 16 / 8。中栏与右栏共用同一个状态栏，会话页也一起变紧凑。
- **白边的根因**：不是绘制位置错了——水墨本来就铺满卡片宽度，但 `ink-light.jpg` / `ink-dark.jpg` 的构图本身就是「四周渐隐到纸白」的暗角：实测浅色图左右各 240px 的 alpha p90 只有 35–61、上下边缘 mean ≈ 1–5，贴到卡片上看起来就是一圈白。
- **改法**：加载时先裁掉画作四周的空白纸边再缩放（`homeInkCropSide = 0.16`、`homeInkCropTop = 0.10`、`homeInkCropBottom = 0.22`；2400×1200 → 1632×816 仍是 2:1，不变形），墨就落到了卡片左右边缘；裁切后底部是硬边，再在绘制端做 `homeInkFeather = 0.34` 的羽毛——把最后 34% 的高度分 24 条递增 alpha 的底色带盖上去，让画作自己化进卡片底色。
- **踩到的坑**：羽毛一开始用 `ui.Painter.FillGradient(LinearGradient{From: veilOf(0), To: veilOf(1), Angle: 90})`，渲染出来是一条硬横线——该引擎的渐变把 alpha 为 0 的 `From` 当不透明色处理，从渐变起点整块盖住了画面。改成 24 条 `p.Fill` 色带（alpha 按平方递增）后过渡平滑；`ui.Color` 本身支持 alpha，不可靠的是这条渐变路径。
- 裁切把山体放大约 1.47 倍（2400 / 1632），所以宽屏下水墨看起来比之前更近、更满；窄卡片仍由原有的雾化（`homeInkVeil`，卡片宽 < 900 起效）压回去。

验证：

- 渲染 1643×963 与 1280×820 的浅色/深色四张：水墨都从卡片左边缘铺到右边缘，底部渐隐为卡片底色；沿竖直方向逐像素采样（深色 x=300、y=460..596，浅色 x=250、y=230..318）每 4px 的颜色变化不超过 6，没有硬边。
- 标题、路径与 composer 卡仍在水墨之上，浅深两色都可读；footer 由 40/12 收到 32/11。
- `make test`、`make build`、`make render`。


## 76. 分割线改用 ui.Split；水墨裁切加深（本轮，用户反馈）

用户两条反馈：

> 右侧的侧边栏拖动的线，可以拖到其他地方去，我记得mygo有自己的Split view吧

> 我指的是这个地方，有点空白，你看看是不是理解错了（红箭头指向中栏右侧、水墨带的右下）

### 分割线：自绘 seam → 框架 ui.Split

- **做法**：`internal/app/dock.go` 删掉 `dockSeam`，新增 `dockSplit(c, workspace)`：

  ```go
  ui.Row(c).Direction(ui.RightToLeft).Grow(1).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
      ui.Split(c, &a.dockWidth, func() { a.dockBody(c) }, workspace).Grow(1).MinWidth(0)
  })
  ```

  用 `RightToLeft` 让 dock 当 split 的第一个 pane，`*size` 于是仍是 dock 自己的宽度，持久化的 `ui.dockWidth` 语义不变（220–560）。水墨仍挂在工作区列的 `Draw` 上；`app.go` 里把「main 列 + seam + dock」换成闭包 `workspace` 后交给 split。
- **踩到的两个坑**（都跟 `ui.Split` 的构建顺序有关）：
  1. split 根元素没有 `Grow`/`Fill` 时会按内容尺寸收缩，卡片右侧空出一大块——目录里唯一的例子 `ui.Split(...).Fill()` 才是对的；这里显式写的 `.Grow(1).MinWidth(0)`。
  2. `Direction` 必须在 split **构建之前**给：split 在构建期就 `div.arrows()`、`handle.rtl()` 读方向，之后再 `.Direction()` 只改布局，读过的方向不会更新（框架文档原话「what read the old direction keeps it」）。所以方向给在外层 Row 上，先建 Row 再建 split；否则线在右边、拖拽方向却是反的（往左拖 dock 变窄）。
- **行为差异**（有意保留框架语义）：线宽 8 → 1；悬停或拖拽时线是 `palette.Accent`（蓝），静止时是 `palette.Separator`；←/→ 每步 10（`theme.Space(2.5)` × `Spacing = 4`，原来是自绘的 8）；宽度在拖停 150ms 后落盘一次（`dockSaveDelay`），不再每帧写设置；两侧最小 40 DIP 由框架保证，用户可拖的上下限仍是 220/560（视图每帧 clamp）。
- **回归测试**：`TestWorkspaceAndDockShareOneCard`（分割线是 1 DIP 的 `palette.Separator`，两侧都是卡片底色而非窗口底色，旧接缝的 8 DIP 窗口底色条已不存在）、`TestDockSeamStaysOnTheDockEdge`（按住线向左拖 400：dock 宽度停在 560、线在新的 dock 边缘 x≈710、指针落点 x≈606 没有线；松手后按 →，宽度减 10）。测试里必须**先松手再比颜色**——拖拽中框架把线画成 Accent，拿 Separator 去比会一直失败。

### 水墨：继续裁深一点

- 第 75 节的裁切参数被替换：`homeInkCropSide` 0.16 → **0.22**、`homeInkCropBottom` 0.22 → **0.34**、`homeInkFeather` 0.34 → **0.22**（`homeInkCropTop` 仍 0.10）。2400×1200 裁成 1344×672，仍精确 2:1，绘制端 `H = (r.W - 2*border) / 2` 不用改。
- 原因：原画内容只到 y≈62%（底下 38% 是白纸），旧参数保留行里还有约 16% 是纯白，再被 34% 的羽毛盖住——用户看到的「右下那块空白」就是它。加深裁切 + 缩短羽毛后，墨带向下多铺了约 60 DIP，右下不再有大片留白。

验证：`make test`（含上面两条回归）、`make build`、`make render`；`/tmp/codebay-go-empty.png`、`/tmp/codebay-go-dark.png`、`/tmp/codebay-go-tab.png` 中栏与右栏之间只有一条 1 DIP 分割线，水墨左右到边。
