# CodeBay Go Git 工作台实施计划

> 目标：把 CodeBay Go 的 Git 体验对齐 detachhead/rebased（JetBrains IDE 的 Git 交互模式），支持在一个窗口里管理多个项目、多个仓库的 Git。
> 状态：调研完成，计划待评审；本文只描述设计与实施，不改业务代码。
> 参考：/tmp/rebased-git-ui-report.md（Rebased/IntelliJ 交互规格）、/tmp/codebay-git-audit.md（CodeBay 现状审计）。

---

## 0. 一页结论

1. Rebased 没有重写 Git UI：它是 IntelliJ Community 去掉非 Git 插件后的产品。Git 变更、提交、Log 图谱、Diff、三方合并、交互式 rebase 全部来自 IntelliJ 平台模块。我们要复刻的是交互形状，不是 JetBrains 的实现。
2. 产品形态选「Git 工作台」模式：在现有 rail 右侧、工作区位置打开一个三栏工作台——左 Commit 面板、中 Log 图谱、右提交详情/内嵌 diff。它替代「终端 + 右栏」成为中间区域，关闭后回到原工作区。这样最接近 Rebased 截图，也不必把 Log 塞进终端标签页。
3. 多项目 = 多仓库集合：沿用现有 projects.Project 与 GroupPath（工作区组）模型，按 checkout 路径去重得到仓库行；不需要新增「仓库」实体。范围三档：当前项目 / 当前工作区组 / 所有项目。
4. 提交以 Git 暂存区为准：CodeBay 已有 staged/unstaged/conflicted/untracked 模型。工作台把勾选框映射为「暂存/取消暂存」，多仓库提交时逐仓库提交并汇总结果；不引入 changelist 概念。这是与 IntelliJ 默认模式的唯一实质差异，换来的是与现有后端零冲突。
5. 先做「能看能提交」的 MVP，再做历史改写：M0 骨架、M1 多仓提交 + 多文件 diff、M2 Log/图谱/详情、M3 网络操作、M4 冲突与 hunk 暂存、M5 交互式 rebase 与历史操作、M6 协议与打磨。MVP（M0–M2）就能覆盖「git diff 对齐 + 多项目 Git 管理」的主诉求。
6. 硬骨头按顺序拆：Log/图谱分页与 lane 计算、网络操作超时/凭据、冲突三栏、hunk 级暂存、多仓提交的部分失败。每一项都在本文有明确边界与降级方案。

---

## 1. 目标、范围与非目标

### 1.1 目标

- 一个窗口管理多个项目/仓库的 Git：仓库列表、分支、变更、提交、日志、拉取/推送。
- Diff 体验对齐 JetBrains：并排/统一、词级高亮、折叠未变更、上/下一个差异、上/下一个文件、忽略空白、hunk 级暂存、冲突三方查看。
- Log 对齐 JetBrains：提交图谱、过滤条、分支侧栏、提交详情 + 变更文件树 + 内嵌 diff。
- 提交面板对齐 JetBrains：变更树分组、逐文件包含、提交信息、amend、sign-off、Commit / Commit and Push、逐仓库结果。
- 交互式 rebase 对齐 IntelliJ：pick/reword/edit/squash/fixup/drop、拖拽/上下移动、查看 git 命令、开始前确认、冲突时继续/中止。
- 所有新增 UI 走 t("中文", "English")，暗色/亮色、中文/英文都要能渲染验收。

### 1.2 非目标（本期不做）

- 不做 IntelliJ 的 changelist、Shelf、Commit Checks、索引/代码洞察。
- 不做完整的三方合并编辑器（先做「采用我方/对方 + 编辑 + 标记已解决」，三栏查看在 M4 后半）。
- 不做多窗口同时编辑同一仓库的协同；单窗口内多项目。
- 不做 submodule、LFS、hooks 管理界面、签名提交（GPG）UI。
- 不做跨仓库的拓扑图谱（多仓聚合日志只按时间排序，不画 lane）。
- 不做完整的 blame 注解 UI（能力层预留，UI 后置）。

### 1.3 验收口径

- make build 通过，build/<os>-<arch>/ 是最新包。
- make test 全绿；新增包有表驱动单测；关键流程有临时仓库集成测试。
- make render 产出新增场景截图，人工核对中英文、明暗两套。
- 不破坏 docs/ui-parity.md 已对齐的右栏 Git 面与阅读布局。

---

## 2. 现状与差距

### 2.1 已有能力（可直接复用）

| 层 | 已有 | 位置 |
|---|---|---|
| git 执行 | 非交互 Runner、超时、输出上限、无凭据提示 | internal/gitx/gitx.go |
| 只读 | status（porcelain v2）、单文件 patch、分支表、worktree 表、整 index patch | internal/gitread/ |
| 写 | stage/unstage/commit（仅 index）/discard(plan)/branch CRUD/checkout/FF merge/fetch/worktree 组 | internal/gitwrite/ |
| 两阶段 | Plan + token + Impact + 确认框 | internal/gitwrite/plan.go、internal/app/dock.go |
| UI | 右栏 Git 面、阅读列 diff、分支面板、工作树组 | internal/app/dock.go、diff.go、branches.go、worktrees.go |
| 控件 | List/Table/Tree/Split/Scroll/ContextMenu/Canvas/Painter/editor.DiffState | third_party/mygo/ui |
| 渲染 | cmd/render + *ForRender 钩子 | cmd/render/main.go、internal/app/probe_spec.go |

### 2.2 缺口

| 能力 | 现状 | 计划 |
|---|---|---|
| log/提交详情/文件列表 | 无 | 新包 internal/gitlog |
| 图谱 lane | 无 | 新包 internal/gitgraph（纯函数） |
| 多仓库聚合 | 无 | App 层仓库集合 |
| amend/sign-off | 无 | gitwrite.CommitWith |
| push/pull | 无（只有 fetch） | gitwrite 网络操作 |
| 冲突解决 | 只识别/分组 | gitread.ConflictVersions + gitwrite.ResolveConflict |
| hunk/行级暂存 | 无（editor 有内存级 Revert/Keep） | gitwrite.StagePatch |
| 交互式 rebase | 无 | internal/giteditor + gitwrite.InteractiveRebase |
| reset/uncommit/reword/squash/drop/cherry-pick/revert/stash/tag | 无 | M5 |
| 远端分支 UI | 被过滤掉 | 分支面板扩展 |
| 多文件 diff 链 | 无 | diffChain |
| 忽略空白/空白显示 | 无 | FilePatchWith |

### 2.3 与 Rebased 的关键差异（有意为之）

| 主题 | Rebased/IntelliJ | 本计划 | 理由 |
|---|---|---|---|
| 变更模型 | changelist（可跨仓库），另有 staging area 模式 | Git 暂存区 | 后端已有 index 模型，避免两套真相 |
| Log 位置 | 主编辑区 tab，可多开 | 工作台中间栏，单实例 | 不扩 TabKind；先保证主流程 |
| 多仓图谱 | 多 root 聚合，每 root 颜色 | 单仓画 lane；多仓按时间列表 + Root 列 | 跨仓拓扑无唯一父链，先不做伪图谱 |
| 提交检查 | Commit Checks | 不做 | CodeBay 不是 IDE |
| AI 提交信息 | 无 | 保留 ✨ | CodeBay 已有能力 |

补充（来自 Rebased 源码的细节，设计时遵循）：
- Diff 没有「忽略大小写」开关；只有 IgnorePolicy（空白/格式）与 HighlightPolicy（行/词/字符）。本计划的「忽略空白」对应 IgnorePolicy.whitespace，不做大小写。
- Log 的 diff 预览不切页：选中提交即在右栏更新；「走到最后一个差异自动进入下一个文件」是默认行为，我们的 diffChain 默认开启。
- 提交选项是齿轮弹层，最小宽度 300；不做常驻选项面板。
- 交互式 rebase 的动作是封闭枚举 pick/edit/drop/reword/squash/fixup/update-ref，Go 侧用字符串常量映射，不用自由文本。

---

## 3. 信息架构

### 3.1 入口与模式

- 打开：
  - 右栏 Git 面标题行新增「展开」图标按钮（gitSummaryRow）。
  - 命令面板新增「打开 Git 工作台 / Open Git Workbench」。
  - 快捷键 ⌘⇧G（Windows/Linux Ctrl+Shift+G）。
- 关闭：顶栏 ✕、⌘⇧G、命令面板。
- 模式关系：
  - 工作台打开时，中间区域不再渲染 workspace + dockSplit，也不渲染阅读列；rail 保留。
  - 工作台内「打开完整 diff」进入现有阅读模式，并记录 returnToWorkbench；关闭阅读后回到工作台。
  - 设置、命令面板、确认框、Toast 仍然覆盖在最上层。
- 不做：不把工作台做成终端标签页；不新增 TabKind；不持久化打开状态（本期）。

### 3.2 三栏布局

    ┌──────────┬──────────────────────────────────────────────────────────────────────────────┐
    │  rail    │ 顶栏 44                                                                      │
    │  项目/   │ [范围: 当前项目 ▾] [仓库: 全部 ▾] [⎇ main ↑2 ↓0]  [Fetch] [Pull] [Push] [⟳] [✕] │
    │  会话    ├──────────────────────┬──────────────────────────────────┬────────────────────┤
    │          │ Commit 300           │ Log（弹性，最小 420）             │ 详情 360            │
    │          │ ┌──────────────────┐ │ ┌──────────────────────────────┐ │ ┌────────────────┐ │
    │          │ │ 仓库 2       ⟳ ⚙ │ │ │ 过滤条                        │ │ │ 提交详情        │ │
    │          │ │ ● CodeBay  3     │ │ ├──────────────────────────────┤ │ │ hash/作者/时间   │ │
    │          │ │ ○ api      1     │ │ │ ●─┐ feat: ...    detachhead  │ │ │ 消息 / refs     │ │
    │          │ ├──────────────────┤ │ │ │ ├─ fix: ...     ...         │ │ ├────────────────┤ │
    │          │ │ 冲突 1           │ │ │ ●─┘ Merge ...                │ │ │ 文件树 3        │ │
    │          │ │ 已暂存 2         │ │ │ ...                          │ │ │ ▸ src/...       │ │
    │          │ │ 变更 4           │ │ │                              │ │ ├────────────────┤ │
    │          │ │ 未跟踪 1         │ │ │                              │ │ │ 内嵌 diff       │ │
    │          │ ├──────────────────┤ │ │                              │ │ │ +... -...       │ │
    │          │ │ 提交信息          │ │ │                              │ │ │                │ │
    │          │ │ ☐ Amend ☐ Sign-off│ │ │                              │ │ │                │ │
    │          │ │ [提交] [提交并推送]│ │ │                              │ │ └────────────────┘ │
    │          │ └──────────────────┘ │ └──────────────────────────────┘ │                    │
    └──────────┴──────────────────────┴──────────────────────────────────┴────────────────────┘

- 三栏都放在现有 a.card(...) 卡片里，卡片之间用 cardInset 的窗口底色隔开，与阅读列一致。
- 左/右栏可拖拽改宽：Commit 240–420，详情 300–520；默认 300/360。宽度写 settings。
- 详情栏可折叠（顶栏「眼睛」按钮或 ⌘⌥D）；折叠后中栏占满。
- 窗口宽度 < 1100 时自动折叠详情；< 900 时 Commit 折叠为 48px 图标条（仓库/提交按钮），由 ui.Split 的最小宽度控制。
- 顶栏、三栏各自独立滚动；Log 行虚拟化。

### 3.3 多项目/多仓库模型

范围（scope）：

| 值 | 含义 | 仓库集合 |
|---|---|---|
| current | 当前项目 | 当前项目路径对应的 checkout |
| group | 当前工作区组 | 组文件夹项目 + GroupPath == 文件夹.Path 的子项目 |
| all | 所有项目 | projectList 全部项目 |

仓库行（repoRow）：

- 身份键 = checkout 的绝对路径（不是仓库根）。同一仓库的多个 worktree 是不同 checkout，分别一行，标签带分支名。
- 去重：绝对路径 filepath.Clean 后比较；同一路径只保留一个项目（优先当前项目）。
- 字段：Key（路径）、Label（项目名或目录名）、ProjectID、Path、RepoRoot（git rev-parse --show-toplevel）、Branch、Ahead/Behind、Changes、Loading/Err、Gen。
- 组内仓库排序：组文件夹项目在前，其余按项目名；current 只有一个。
- 顶栏「仓库」下拉：单仓时显示仓库名；多仓时「全部仓库」+ 每个仓库；选择「全部仓库」时 Commit 面板按仓库分组，Log 显示聚合列表。
- 仓库行徽标：分支名、↑n ↓n、变更数、冲突红点、加载转圈、错误 !。
- 复用 worktreeGroupChildren（internal/app/worktrees.go）取组子项目，不新建实体。

### 3.4 视觉令牌

只使用 internal/app/theme.go 的 Palette，不新增颜色常量：

| 用途 | 令牌 |
|---|---|
| 页面/卡片 | Canvas / Surface / Raised |
| 分隔线 | Separator / Hairline / CardEdge |
| 正文/次要/弱化 | Ink / Muted / Faint |
| 选中/悬停 | Selection / Hover |
| 品牌/强调 | Brand / Accent |
| 状态 | Green（已暂存/新增）、Amber（未暂存/落后）、Red（冲突/删除）、Purple/Cyan/Gold（图谱 lane） |

尺寸：顶栏 44；行高 24（提交）、22（文件）、26（区头）、26（仓库）；字号 11/12/13；圆角 6；内边距 6/10。沿用 dock 的 dockRowHeight、rowRadius、dockGutter 语义。

---

## 4. 界面设计

### 4.1 顶栏

    [范围: 当前项目 ▾] [仓库: 全部仓库 ▾] [⎇ main ↑2 ↓0 ▾]        [Fetch] [Pull] [Push] [⟳] [☰] [✕]

- 范围下拉：当前项目 / 当前工作区组 / 所有项目。切换后重建仓库集合，保留当前仓库（若仍存在）。
- 仓库下拉：单仓时显示「项目名 · 分支」；多仓时列表带状态点。
- 分支 chip：点击弹出分支菜单（检出、新建、重命名、删除、合并、变基、设为上游）；↑n ↓n 来自 upstream tracking。
- Fetch/Pull/Push：M3 前禁用并带 tooltip「即将支持」；M3 后打开确认/进度。
- 刷新：刷新所有仓库 status + 当前 Log 第一页；⌘R。
- 菜单 ☰：显示/隐藏详情、分组方式（按仓库/按目录）、忽略空白、设置。
- 关闭 ✕：⌘⇧G。
- 忙碌时顶栏右侧显示 12px spinner + 当前动作文案（「正在提交 api-service…」），不阻塞其他面板。

### 4.2 左侧 Commit 面板

    ┌ Commit ─────────────────────────────┐
    │ 仓库范围 [全部仓库 ▾]        ⟳  ⚙  │
    │ ● CodeBay-GO  main ↑2 ↓0  +12 −3   │
    │ ○ api-service feat/x      +4  −0   │
    ├─────────────────────────────────────┤
    │ ▾ 冲突 1                            │
    │   ! src/app.go            ours/theirs│
    │ ▾ 已暂存 2                [全部取消] │
    │   ☑ M internal/app/dock.go  +12 −3  │
    │   ☑ A internal/app/gitlog.go +80 −0 │
    │ ▾ 变更 3                 [全部暂存]  │
    │   ☐ M internal/app/app.go   +4 −1   │
    │ ▾ 未跟踪 1               [全部暂存]  │
    │   ☐ ? notes.md                      │
    ├─────────────────────────────────────┤
    │ [提交信息                          ]│
    │ [                                  ]│
    │ ☐ Amend last commit   ☐ Sign-off   │
    │ 已暂存 2 个文件 · 2 个仓库          │
    │              [✨] [提交 2 个仓库]    │
    └─────────────────────────────────────┘

结构：

1. 仓库条：多仓时显示；单仓时省略，省出空间。
2. 变更树：区头顺序固定 冲突 → 已暂存 → 变更 → 未跟踪；每区可折叠，区头显示数量与批量按钮。
3. 文件行：
   - 复选框：已暂存 = 勾选；变更/未跟踪 = 未勾选。点击立即执行 stage/unstage（异步，行内 spinner，失败回滚勾选并 toast）。
   - 状态字母：M/A/D/R/?/!，颜色按现有 markOf/colorOf。
   - 文件名 + +N −N；重命名显示 old → new；冲突行右侧显示「我方 / 对方」小按钮（M4）。
   - 单击选中；双击/回车打开 diff（内嵌详情栏或完整阅读列，取决于设置）；右键菜单：打开差异、在文件管理器中显示、暂存/取消暂存、暂存全部、取消暂存全部、丢弃改动…（plan 确认，保留现有）、复制路径、查看文件历史（M2）、注解（M5）。
4. 提交信息：
   - 多行 TextArea，高 76–120；placeholder t("提交信息", "Commit Message")。
   - 历史补全（最近 20 条提交信息）在 M2 后加；⌘↑/⌘↓ 翻历史。
   - 字数/空行提示：subject > 72 字符时显示计数（不阻止提交）。
5. 选项：
   - Amend last commit：仅单仓且 HEAD 存在时可用；开启时预填 HEAD 的提交信息，按钮文案变「Amend Commit」。多仓时禁用并 tooltip 说明。
   - Sign-off：写 Signed-off-by:；默认读 settings。
   - 齿轮弹层：作者（只读显示当前 user.name <email>）、提交后清空信息、关闭时保留草稿。M1 只做前两项。
6. 底部状态：
   - 已暂存 N 个文件 · M 个仓库；无暂存时「还没有暂存任何内容」。
   - 主按钮：单仓「提交」/「Amend Commit」；多仓「提交 M 个仓库」。
   - 次按钮：「提交并推送…」（M3；打开推送预览，确认后提交→推送）。
   - ✨ AI 生成提交信息：沿用现有 generateCommitMessage，多仓时用当前仓库的 staged patch；生成中禁用。
   - ⌘Enter 提交；⌘⇧Enter 提交并推送。
7. 空态：「工作区干净。」+ 刷新按钮；多仓全部干净时显示「所有仓库都干净。」。
8. 加载/错误：骨架行（3 行 22px）+「读取中…」；单仓失败行内显示「! 读取失败：<git 文本>」+ 重试；不阻塞其他仓库。

勾选语义（重要）：

- 勾选 = 该文件在 index 中（会被本次提交带走）；不勾选 = 不在 index。
- 变更区的勾选动作 = git add -- <path>；已暂存区取消 = git reset HEAD -- <path>。
- 未跟踪文件勾选 = git add（与 IntelliJ 的 Unversioned Files 勾选提交一致）。
- 删除文件的「变更」行勾选 = git add -A -- <path>（暂存删除）。
- 冲突文件不可勾选，必须先解决。
- 这个语义不引入额外选择状态，避免「勾选但没暂存」的二义性；代价是与 IntelliJ changelist 的「勾选不等于 stage」不同，在 UI 上以「已暂存/变更」区头明确表达。

多仓提交：

- 前置校验：每个仓库至少有 1 个暂存文件；有冲突则阻止并定位到冲突仓库。
- 确认框（仅多仓时）：列出仓库、分支、暂存文件数、提交信息首行；警告「逐仓库提交，任一失败不回滚已成功的仓库」。
- 执行：按仓库顺序串行（每个仓库的 gate 已串行），逐仓库 Commit；每完成一个更新状态与 Log；全部完成后清空信息、刷新。
- 结果：
  - 全部成功：toast「已提交 M 个仓库：abc1234, def5678」。
  - 部分失败：顶部红色 banner「2 个成功，1 个失败：api-service — <git 文本>」；保留信息与暂存；提供「重试失败仓库」。
  - 全部失败：toast + 详情弹层（可滚动 git stderr）。
- 不自动 push；「提交并推送」才走网络。

### 4.3 中间 Log

    过滤: [Text or hash        ] [Cc] [.*]  [Branch: HEAD ×] [User ▾] [Date ▾] [Paths ▾] [⟳] [☰]
    ┌──────┬──────────────────────────────────────────────┬────────────────┬────────────┐
    │  ●   │ feat: add git workbench                      │ detachhead     │ 11/23 6:56 │
    │  │   │ fix: ...                                     │ ...            │ ...        │
    │  ●─┐ │ Merge branch 'x'                             │ ...            │ ...        │
    │    │ │ ...                                          │ ...            │ ...        │
    └──────┴──────────────────────────────────────────────┴────────────────┴────────────┘
                              [加载更多]  已加载 200 / 约 1.2 万

布局：

- 顶部过滤条 36px；下方可选警告条（正在变基 / detached HEAD / 索引损坏）。
- 左侧 Branches 折叠侧栏（宽 180，可收起）：HEAD、本地分支、远程分支、标签；点击 = 过滤到该 ref；多选 = 并集；带搜索框。
- 提交表列：Graph（宽 = lane 数 × 12 + 8）、Subject（弹性）、Author（120）、Date（110）；多仓时增加 Root 列（90，带仓库色点）。
- 行高 24；选中行 Selection + 左侧 2px Brand 竖条；悬停 Hover。
- 底部：「加载更多」按钮 + 「已加载 N」；滚动到最后一页时自动加载下一页（M2 可先手动）。
- 空态：「没有匹配的提交。」+ 清除过滤；加载：骨架 8 行；错误：「读取日志失败：<git 文本>」+ 重试。
- 双击/回车：详情栏聚焦；双击文件：打开 diff。

过滤条：

| 控件 | 行为 | git 参数 |
|---|---|---|
| 文本/哈希 | 150ms 防抖；输入 4+ 位十六进制时同时按 hash 前缀匹配 | --grep（默认 fixed-strings）；hash 前缀在结果中过滤/单独查询 |
| Cc | 大小写敏感开关 | --regexp-ignore-case 取反 |
| .* | 正则开关 | 去掉 --fixed-strings |
| Branch chip | 单选/多选树；HEAD/本地/远程/标签 | revision 列表 |
| User | 多选作者 | --author |
| Date | 预设（今天/7 天/30 天/今年）+ 自定义 | --since / --until |
| Paths | 文件/目录选择器 | -- <paths> |
| 眼睛 | 显示/隐藏详情栏 | 无 |
| ☰ | 排序（拓扑/日期）、隐藏 merge、长边显示、列显示 | --topo-order / --date-order / --no-merges |

- 过滤条件在 logPanel 内保存；切换仓库时按仓库保留（内存）。
- 分支/路径/作者/日期/merge 过滤走服务端 git 参数；文本过滤也走 --grep，避免只过滤已加载页造成「搜不到」。
- 过滤变化时取消旧请求（generation guard），清空并重新加载第一页。

图谱：

- 纯函数 gitgraph.Lanes(commits []gitlog.Commit) []Row，输入新→旧，输出每行：
  - NodeLane int：提交节点所在 lane。
  - LaneCount int：本行 lane 总数（用于列宽）。
  - Through []int：贯穿本行的 lane（竖线）。
  - Edges []Edge{FromLane, ToLane int; Kind EdgeKind}：从节点到父提交的边（直线/曲线/合并）。
  - ColorKey string：lane 的稳定颜色键（ref 名优先，其次继承 lane 的键）。
- 算法：
  1. 维护 lanes []lane{expectHash, colorKey}，表示「下一行期待出现的提交」。
  2. 每行找 commit.Hash 所在 lane；找不到则在该行新建 lane（新分支 tip），插到最左。
  3. 节点 lane 记录为本行 NodeLane；其他 lane 记入 Through。
  4. 第一父提交占用节点 lane；其余父提交：若已在某 lane，画合并边到该 lane；否则在节点右侧插入新 lane。
  5. 已被合并的 lane 在下一行移除；空 lane 压缩，保持颜色键随父链继承。
  6. 行末输出 lane 数量与底边 stub，供下一行衔接。
- 颜色：colorKey 的稳定 hash 映射到 [Brand, Purple, Cyan, Gold, Green, Amber, Red]；HEAD 分支优先 Brand。暗色下同一组颜色已满足对比度；不新增令牌。
- 绘制：每行一个 ui.Canvas（或行内 Draw），Painter 画竖线、圆角折线、三次贝塞尔合并曲线、节点圆点（半径 3，选中 4 + 外环）。lane 宽 12；超过 12 条 lane 时右侧显示 +N，不横向滚动。
- 性能：只画可视行；ui.List 虚拟化；每页 200 条；加载更多时重算全部已加载行的 lane（O(n·lanes)，2000 行内可接受）。

提交行右键菜单（按里程碑逐项启用）：

- 复制 hash / 复制 subject
- 在详情中打开、显示文件历史（M2）
- 检出此提交（detach，确认）
- 从此新建分支…、新建标签…（M2）
- Cherry-Pick（M5）
- Revert Commit…（M5，plan 确认）
- Reset Current Branch to Here…（M5，soft/mixed/hard，plan 确认）
- Uncommit（M5，plan 确认）
- Reword Commit…（M5）
- Squash Commits… / Drop Commits… / Interactive Rebase…（M5）
- Push All up to Here… / Push Selected Commits…（M3/M5）
- Pull / Fetch（M3）

### 4.4 右侧详情 + 内嵌 diff

    ┌ 提交详情 ────────────────────────────┐
    │ fixes from merge                      │
    │ c1c9c29  detachhead <detachhead@...>  │
    │ 2026/11/23 11:31 · committed 4:11     │
    │ In 12 branches: HEAD, master… Show all│
    ├──────────────────────────────────────┤
    │ 文件 16            [展开] [折叠]      │
    │ ▾ src/ 7                              │
    │   M app.go                  +4 −1     │
    │   A gitlog.go               +80 −0    │
    ├──────────────────────────────────────┤
    │ diff: app.go  [并排|统一] [忽略空白]  │
    │ ...                                   │
    └──────────────────────────────────────┘

- 头部：subject、短 hash（点击复制）、作者/邮箱、作者时间/提交时间、refs（超过 3 个显示 Show all 弹层）。
- 文件树：按目录分组，目录行显示文件数；状态字母与计数；单击选中文件，双击打开完整 diff；右键「复制路径 / 打开文件 / 文件历史」。
- 内嵌 diff：复用 editor.DiffState，只读，默认统一视图，高度自适应（FitContent 或固定 260 + 滚动）；选中文件时异步读取 patch；并排/统一、忽略空白、换行与主 diff 共享设置。
- 无选中提交时显示空态：「选择一个提交查看详情。」；多仓聚合时显示仓库名。
- 变更文件超过 200 个时只显示前 200 + 「显示全部」按钮，避免一次渲染过多。

### 4.5 全屏 diff 阅读

- 工作台内双击文件/按 ⌘D 打开现有阅读模式，但左侧文件列表换成「本次 diff 的文件链」：
  - 标题 diff: app.go；副标题 仓库 · 分支 · 3/12。
  - 头部：+N −N、◀ 上一个文件、下一个文件 ▶、上/下一个差异、当前 hunk 2/7、并排/统一、换行、忽略空白、空白字符、批注、关闭。
  - 键盘：⌥⌘←/→ 上/下一个文件；F7/F8 上/下一个差异（若与 mygo keymap 冲突，用 ⌘[ / ⌘] 兜底）；⌘W 关闭。
- 文件链来源：
  - 工作区变更：当前区（冲突/已暂存/变更/未跟踪）的全部文件，或当前仓库全部文件。
  - 提交：该提交的变更文件列表。
- 关闭后：若从工作台打开，回到工作台原选中提交/文件；否则回原工作区。
- 现有单文件 openDiff 保留，作为右栏入口的快捷路径；工作台统一走 diffChain。

### 4.6 分支/仓库选择器

- 顶栏分支 chip 点击打开 popover（宽 360，最大高 420）：搜索框、当前分支（绿点）、本地分支（ahead/behind、上游、已检出）、远程分支（origin/main，可检出为本地）、标签；底部：新建分支、Fetch、推送、拉取。
- 行为与现有 branchesFace 一致；新增远程分支与「检出为本地分支」。
- 仓库下拉只切换工作台上下文，不切换 App 的 activeProject；关闭工作台后保持原项目不变（避免副作用）。若用户在仓库行双击，才切换项目。

### 4.7 冲突解决（M4）

最小版（M4a）：

    ┌ 合并进行中 · main ← origin/main ─────────────────────────────┐
    │ 3 个冲突文件                              [继续合并] [中止]   │
    ├──────────────────────────────────────────────────────────────┤
    │ ! src/app.go        [采用我方] [采用对方] [打开编辑] [标记解决]│
    │ ! internal/x.go     ...                                      │
    └──────────────────────────────────────────────────────────────┘

- 顶部 banner 常驻（Log 上方），显示操作类型（merge/rebase/cherry-pick/revert）与进度（rebase 2/5）。
- 冲突行按钮：
  - 采用我方 = git checkout --ours -- path + git add -- path
  - 采用对方 = git checkout --theirs -- path + git add -- path
  - 打开编辑 = 阅读列打开工作区文件；保存后点「标记解决」= git add
- 继续/中止：git merge --continue / git rebase --continue / --abort；用 GIT_EDITOR=true 避免编辑器阻塞。
- 有未解决冲突时禁用提交并提示。

三栏版（M4b，可选）：

- 独立 overlay 1200×700：我方 | 基线 | 对方 | 结果 四列（结果列可编辑）。
- 逐冲突块导航；每块「采用左/右/两者」；「全部采用左/右」；保存写回工作区，git add。
- 复用 gitread.ConflictVersions（:1:/:2:/:3:）与现有 editor；不做自动合并算法，避免错误合并。
- 明确边界：二进制冲突只提供「采用我方/对方」；重命名冲突走命令行提示。

### 4.8 交互式 rebase（M5）

    ┌ 交互式变基 · feature → main ──────────────────────────────────┐
    │ 将重写 5 个提交，起点 abc1234（不含）                          │
    ├──────────────────────────────────────┬────────────────────────┤
    │ 动作 ▾  Hash     Subject             │ 提交详情 / 文件         │
    │ pick    a1b2c3   feat: ...           │ ...                    │
    │ reword  d4e5f6   fix: ...            │                        │
    │ squash  789abc   test: ...           │                        │
    │ drop    0def12   wip                 │                        │
    ├──────────────────────────────────────┴────────────────────────┤
    │ [↑] [↓] [重置]  [查看 Git 命令]          [取消] [开始变基]     │
    └───────────────────────────────────────────────────────────────┘

- 入口：Log 右键「交互式变基…」（选中提交 = base，编辑 base..HEAD）；分支菜单「交互式变基」。
- 表格列：动作下拉（pick/reword/edit/squash/fixup/drop）、hash、subject；支持拖拽改序（M5 先做上/下按钮，拖拽可选）。
- 规则：
  - 第一个提交不能 squash/fixup；drop 后不能紧跟 squash/fixup；自动纠正并提示。
  - reword 双击 subject 内联编辑提交信息。
  - edit 会在该提交停下，banner 提供继续/中止。
  - 「重置」恢复打开时的动作与顺序。
  - 「查看 Git 命令」展开生成的 todo 文本（只读）。
- 开始前确认：列出将被重写的提交数、base、当前分支；工作区必须干净（否则提示先提交/暂存；--autostash 后置）。
- 执行：git rebase -i <base>，通过 GIT_SEQUENCE_EDITOR/GIT_EDITOR 助手写回预置 todo 与消息；失败/冲突进入 banner 流程。
- 中止/继续/跳过：git rebase --abort/--continue/--skip；continue 用 GIT_EDITOR=true。
- 边界：merge 提交默认不编辑（--no-rebase-merges）；需要保留 merge 时提示暂不支持。

### 4.9 状态：空/加载/错误/忙碌/横幅

| 状态 | 表现 |
|---|---|
| 无仓库 | 中间空态：「这个范围里没有 Git 仓库。」+ 切换范围/添加项目 |
| 仓库读取中 | 仓库行 spinner；变更树骨架；提交按钮禁用 |
| 单仓读取失败 | 行内红色 ! + 错误文本 + 重试；其他仓库照常 |
| Log 空 | 「没有匹配的提交。」+ 清除过滤 |
| Log 加载 | 8 行骨架；底部 spinner |
| Log 错误 | 错误文本 + 重试；保留过滤 |
| diff 加载 | 「读取差异…」；二进制/超限/无文本变化有专门文案 |
| 提交中 | 按钮 spinner + 顶栏动作文案；面板仍可滚动，但不接受第二次提交 |
| 网络中 | 顶栏 spinner + 已用时间；禁用同类网络按钮；可取消（M3 后） |
| 冲突/变基进行中 | 顶部 banner，常驻直到继续/中止 |
| 部分提交失败 | 红色 banner + 详情弹层；保留草稿 |
| git 缺失 | 工作台空态：「未找到 git。」+ 打开设置/重试；不崩溃 |

### 4.10 暗色/亮色/窄窗口/英文

- 所有颜色来自 Palette；图谱 lane 在暗色下用同一组色，节点加 Surface 描边保证可见。
- 窄窗口：详情折叠、Commit 最小 240、Log 最小 420；ui.Split 的 min 约束保证不重叠。
- 英文：按钮文案用最短英文；Commit and Push… 等长文案用 tooltip 补全；渲染验收包含 en 场景。
- 文案表（节选，全部走 t）：

| 中文 | English |
|---|---|
| Git 工作台 | Git Workbench |
| 当前项目 / 当前工作区组 / 所有项目 | Current Project / Workspace Group / All Projects |
| 全部仓库 | All Repositories |
| 冲突 / 已暂存 / 变更 / 未跟踪 | Conflicts / Staged / Changes / Untracked |
| 提交信息 | Commit Message |
| Amend last commit | Amend last commit |
| 提交 / 提交并推送 | Commit / Commit and Push |
| 提交 N 个仓库 | Commit N Repositories |
| 交互式变基 | Interactive Rebase |
| 采用我方 / 采用对方 | Accept Ours / Accept Theirs |
| 标记已解决 | Mark Resolved |
| 继续 / 中止 | Continue / Abort |
| 忽略空白 | Ignore Whitespace |
| 加载更多 | Load More |

---

## 5. 交互规格

### 5.1 鼠标

- 单击仓库行：切换上下文（Commit/Log/详情都跟随），不切换 App 项目。
- 双击仓库行：切换 App 项目并聚焦该仓库（可选）。
- 单击变更行：选中；单击复选框：stage/unstage；双击行：打开 diff。
- 右键变更行/提交行/分支行：上下文菜单。
- 拖拽分隔条：改宽度，松手 150ms 后写 settings（复用 dock 的写法）。
- 拖拽 rebase 行：改顺序（M5 可选）。
- 悬停：行 Hover；图标按钮 tooltip；长文本 ellipsis + tooltip。

### 5.2 键盘与快捷键

| 快捷键 | 作用 | 范围 |
|---|---|---|
| ⌘⇧G | 打开/关闭 Git 工作台 | 全局 |
| ⌘R | 刷新当前仓库/日志 | 工作台 |
| ⌘Enter | 提交 | 工作台，焦点不在多行输入时 |
| ⌘⇧Enter | 提交并推送 | M3 |
| ⌘⇧K | 推送 | M3 |
| ⌘⇧T | 拉取 | M3 |
| ⌘⌥F | Fetch | M3 |
| ⌘F | 聚焦 Log 过滤框 | 工作台 |
| ⌘⌥D | 显示/隐藏详情栏 | 工作台 |
| ↑/↓ | 选择提交 | Log |
| Enter | 打开选中提交详情 | Log |
| Space | 预览选中提交的第一个文件 | Log |
| ⌘C | 复制选中提交 hash | Log |
| ⌥⌘←/→ | 上一个/下一个文件 | Diff |
| F7/F8 | 上一个/下一个差异 | Diff（与 editor 一致） |
| ⌘[ / ⌘] | 上一个/下一个差异（兜底） | Diff |
| Esc | 关闭 popover/确认框；不清空选择 | 工作台 |

- 工作台打开时，⌘1..9 的终端标签切换不生效（在 tabShortcuts 前判断）。
- 输入框聚焦时，除 ⌘Enter 外的单键快捷键不拦截。
- 快捷键实现位置：App.View 顶部统一处理（gitWorkbenchShortcuts(c)），避免散落。

### 5.3 选择与焦点

- 焦点顺序：顶栏 → Commit 面板（仓库 → 变更树 → 信息框 → 按钮）→ Log（过滤 → 分支侧栏 → 表格）→ 详情（文件树 → diff）。
- 选中状态：当前仓库（一个）；当前变更文件（可空）；当前提交（可空）；当前详情文件（可空）。
- 切换仓库时清空提交选择，保留 Log 过滤。
- 切换范围时尽量保留同路径仓库。
- 键盘选择提交时，详情异步加载；快速移动用 generation guard，最后一次生效。

### 5.4 危险操作确认

沿用 dockConfirm 的视觉与 token 机制，新增 action：

| 操作 | 确认文案要点 | 机制 |
|---|---|---|
| 丢弃改动 | 路径、将回到 HEAD、不可撤销 | 现有 PlanDiscard |
| Reset（hard/mixed/soft） | 目标提交、将移动分支、hard 会丢工作区 | 新 PlanReset |
| Uncommit | 将撤销最后一次提交，改动回到暂存区 | 新 PlanUncommit |
| Drop commits | 列出提交 hash/subject、不可恢复（reflog 除外） | 交互式 rebase 前确认 |
| 强制推送 | 远端、分支、--force-with-lease、影响提交范围 | 独立确认，禁止 --force |
| 删除分支/远端分支 | 分支名、是否已合并、worktree 占用 | 现有 PlanDeleteBranch |
| 删除 worktree | 路径、分支、未提交数、运行中会话 | 现有 plan |
| 中止 merge/rebase | 将回到操作前状态，冲突解决进度丢失 | 二次确认 |

- 所有确认框：默认焦点在「取消」，红色按钮在右；回车不默认确认；Esc 取消。
- 失败后不自动重试；plan token 一次性，失败需重新生成。

### 5.5 可撤销与恢复

- 提交后：⌘Z 不撤销提交；提供 toast「已提交 abc1234 · 撤销」→ 执行 git reset --soft HEAD^（仅当 HEAD 仍是该提交；M5）。
- 丢弃改动：不可撤销，确认框写明。
- reset/rebase：依赖 git reflog；UI 只提供「复制原 HEAD」与提示，不内建 reflog 浏览器（后置）。
- 冲突解决：保存前可关闭不写；写回后依赖 git index，无额外备份。

---

## 6. 数据与状态设计

### 6.1 App 状态树

    // internal/app/gitworkbench.go
    type gitWorkbench struct {
        scope      int          // current / group / all
        repoKey    string       // "" = 全部仓库
        repos      []*repoRow
        reposGen   int
        commit     commitPanel
        log        logPanel
        details    detailsPanel
        widthCommit, widthDetails float32
        detailsOpen bool
        busy       workbenchBusy // kind + label + started
        banner     workbenchBanner
        returnTo   bool          // 从阅读列返回
    }

    type repoRow struct {
        Key, Label, ProjectID, Path, RepoRoot, Branch string
        Ahead, Behind int
        Changes []gitread.FileChange
        Loading bool
        Err string
        Gen int
    }

    type commitPanel struct {
        message string
        amend, signOff bool
        staged map[string]bool // repoKey+"\x00"+path，仅用于行 spinner/勾选态
        busy bool
        status string
        failures []repoFailure
    }

- 放在 App 字段 workbench *gitWorkbench；nil = 关闭。
- 不放进 daemon；沿用 App 进程内直读 git。
- 包级 globals 迁移：groupForm、groupRemoval（internal/app/worktrees.go）、diffNotes*（internal/app/diff.go）在 M0 移入 App/dockUI，否则多项目/多窗口会串。这是多仓前置条件。

### 6.2 状态机

工作台：

    closed --open--> loadingRepos --ok--> ready --close--> closed
                                      \--empty--> empty
                                      \--error--> error
    ready --refresh--> refreshing --ok--> ready

单仓库刷新：

    idle --ensure--> loading --ok--> ready
                            \--err--> failed --retry--> loading

提交：

    idle --click--> validating --ok--> confirming(多仓) --ok--> committing --ok--> done
                         \--err--> blocked(冲突/无暂存/无身份)          \--partial--> partial
                                                                        \--err--> failed

Log：

    idle --load--> loading --ok--> ready --loadMore--> loadingMore --ok--> ready
                        \--empty--> empty
                        \--err--> failed --retry--> loading

网络：

    idle --push/pull/fetch--> running --ok--> done --refresh--> idle
                                    \--err--> failed

冲突/变基 banner：

    none --operation detected--> active --continue/abort--> none
    active --resolve all--> readyToContinue --continue--> none

### 6.3 并发与刷新

- 所有 git 调用在 goroutine 中执行，结果经 a.post 回主线程；View 绝不同步跑 git。
- 每个面板一个 gen int；请求带上 gen，回填时丢弃过期结果。
- 仓库刷新：sync.WaitGroup + 信号量，最多 4 个并发 git 进程；每个 20s context；总预算 30s。
- 写操作：沿用 gitwrite 的 per-repo gate；UI 侧同一时刻只允许一个提交/网络动作（workbench.busy）。
- 提交/网络完成后：刷新所有仓库 status + 当前 Log 第一页 + 分支 chip；保留选中提交（若仍存在）。
- 文件系统变化不自动轮询；提供 ⌘R 与窗口重新聚焦时刷新（后置）。
- 网络操作与写操作：网络使用独立 gate 键（repoRoot + ":network"），不长时间占用 stage/commit 的 gate；网络完成后刷新。并发风险在 M3 文档中注明。

### 6.4 缓存键

- 仓库：filepath.Clean(checkoutPath)。
- 日志：repoRoot + "\x00" + filterKey + "\x00" + pageSize；filterKey 由 revision/paths/author/date/noMerges/text 组成。
- diff：repoRoot + "\x00" + revision + "\x00" + path + "\x00" + options。
- 详情：repoRoot + "\x00" + hash。
- 不跨项目复用 projectID 作为 key；worktree 组用 checkout 路径区分。

---

## 7. 能力层设计

### 7.1 internal/gitlog（新，只读）

    type Commit struct {
        Hash string
        Parents []string
        AuthorName, AuthorEmail string
        AuthoredAt time.Time
        CommitterName, CommitterEmail string
        CommittedAt time.Time
        Subject, Body string
        Refs []string // %D，逗号分隔
    }

    type Options struct {
        Revision string   // "" 或 "HEAD"；分支名；"--all"
        Limit, Skip int
        Paths []string
        Author string
        Grep string
        Since, Until time.Time
        NoMerges bool
        Regex, IgnoreCase bool
        Topo bool
    }

    type Page struct {
        Commits []Commit
        HasMore bool
        Truncated bool
    }

    type Reader struct{ Runner gitx.Runner }

    func (r Reader) Log(ctx context.Context, repoRoot string, opt Options) (Page, error)
    func (r Reader) Show(ctx context.Context, repoRoot, hash string) (Commit, error)
    func (r Reader) FileHistory(ctx context.Context, repoRoot, path string, limit int) ([]Commit, error)

- 格式：git log --no-color --topo-order --format=%H%x1f%P%x1f%an%x1f%ae%x1f%aI%x1f%cn%x1f%ce%x1f%cI%x1f%D%x1f%s%x1f%b%x1e --max-count=N+1 --skip=S ... 
- 解析：按 \x1e 分记录，按 \x1f 分字段；字段数不足的记录丢弃并计数（不 panic）；%D 按逗号拆分并去空白。
- 分页：请求 Limit+1 判断 HasMore；下一页 Skip += Limit。--skip 对大仓库是 O(n)，先用 200/页，后续可换游标（--max-count + --boundary 或 --since）。
- 上限：LogLimit = 4MiB stdout；超过时截断并返回 Truncated。
- 过滤器：--author、--grep（--fixed-strings 或 --regexp-ignore-case）、--since、--until、--no-merges、-- <paths>；路径用 --literal-pathspecs。
- Show 复用 git show -s --format=...；FileHistory 复用 Log + --follow -- <path>（--follow 只支持单路径）。

测试：临时仓库造 3 条分支 + merge + 多行 body + 非 ASCII 路径；断言字段、顺序、分页、过滤、空仓库、根提交。

### 7.2 internal/gitgraph（新，纯函数）

    type EdgeKind int // Line, Merge
    type Edge struct { FromLane, ToLane int; Kind EdgeKind }
    type Row struct {
        NodeLane int
        LaneCount int
        Through []int
        Edges []Edge
        ColorKey string
    }
    func Lanes(commits []gitlog.Commit) []Row

- 不依赖 UI/git；只吃 Hash/Parents/Refs。
- 测试：线性、双分支、merge、octopus（3 父）、根提交、断链（父不在页内）、lane 复用、颜色稳定。
- 上限：MaxLanes = 16；超过时把多出的 lane 合并到最右并标记 Overflow（Row 加字段），UI 显示 +N。

### 7.3 gitread 增补

    type CommitFile struct {
        Path, OriginalPath string
        Status ChangeKind
        Added, Removed *int
        Binary bool
    }
    type FilePatchOptions struct { IgnoreWhitespace bool; ContextLines int }
    type Remote struct { Name, URL string }
    type Tag struct { Name, Hash, Message string; Annotated bool }
    type ConflictVersions struct {
        Path string
        Base, Ours, Theirs []byte // 缺失的一侧为 nil
    }
    type Operation struct {
        Kind string // merge/rebase/cherry-pick/revert
        InProgress bool
        Step, Total int // rebase 进度，0 表示未知
    }

    func (r Reader) CommitFiles(ctx, repoRoot, hash string) ([]CommitFile, error)
    func (r Reader) CommitPatch(ctx, repoRoot, hash, path string) (gitdiff.Patch, error)
    func (r Reader) FilePatchWith(ctx, dir string, change FileChange, opt FilePatchOptions) (gitdiff.Patch, error)
    func (r Reader) Remotes(ctx, repoRoot string) ([]Remote, error)
    func (r Reader) Tags(ctx, repoRoot string) ([]Tag, error)
    func (r Reader) ConflictVersions(ctx, repoRoot, path string) (ConflictVersions, error)
    func (r Reader) Operation(ctx, repoRoot string) (Operation, error)

- FilePatch 保留为 FilePatchWith(..., FilePatchOptions{}) 的包装，避免改所有调用点。
- CommitFiles：git diff-tree --no-commit-id --name-status -r -z --root <hash>；merge 用 --first-parent 并标注「与第一父提交比较」。
- CommitPatch：git diff <hash>^ <hash> -- <path>；根提交用 git show <hash> -- <path>。
- ConflictVersions：git show :1:<path> / :2: / :3:；不存在的一侧返回 nil，不报错。
- Operation：读 .git 下的 MERGE_HEAD、rebase-merge/、rebase-apply/、CHERRY_PICK_HEAD、REVERT_HEAD；rebase 进度读 msgnum/end。
- 错误：新增 ErrNoCommit、ErrNotMerge、ErrUnsupported。

### 7.4 gitwrite 增补

    type CommitOptions struct { Message string; Amend, SignOff, AllowEmpty bool }
    type PushOptions struct {
        Remote, Branch string
        SetUpstream bool
        ForceWithLease bool
        Tags bool
    }
    type PullOptions struct { Remote, Branch string; Rebase bool; Autostash bool }
    type ConflictSide int // Ours, Theirs
    type RebaseEntry struct { Action string; Hash, Subject, Message string }

    func (w *Writer) CommitWith(ctx, dir string, opt CommitOptions) (Commit, error)
    func (w *Writer) Push(ctx, dir string, opt PushOptions) (Result, error)
    func (w *Writer) Pull(ctx, dir string, opt PullOptions) (Result, error)
    func (w *Writer) StagePatch(ctx, dir string, patch []byte, reverse bool) error
    func (w *Writer) ResolveConflict(ctx, dir, path string, side ConflictSide) error
    func (w *Writer) OperationContinue/Abort/Skip(ctx, dir string) (Result, error)
    func (w *Writer) InteractiveRebase(ctx, dir, base string, entries []RebaseEntry) error
    func (w *Writer) PlanReset(ctx, dir, rev string, mode ResetMode) (Plan, error)
    func (w *Writer) PlanUncommit(ctx, dir string) (Plan, error)
    func (w *Writer) CherryPick(ctx, dir, hash string) (Result, error)
    func (w *Writer) PlanRevert(ctx, dir, hash string) (Plan, error)
    func (w *Writer) StashPush/Pop/List(...)
    func (w *Writer) CreateTag/DeleteTag(...)

- CommitWith：git commit（--amend、--signoff、--allow-empty）；先 checkIdentity；返回 hash/summary；空消息仍拒绝。
- Push：git push [--set-upstream] [--force-with-lease] <remote> <branch>；禁止裸 --force；网络超时独立。
- Pull：git pull --no-rebase|--rebase [--autostash] <remote> <branch>；脏工作区且不 autostash 时返回 ErrDirtyWorktree。
- StagePatch：写临时 patch 文件，git apply --cached [--reverse] --whitespace=nowarn；失败清理；只允许文本、单文件、非 rename/binary。
- ResolveConflict：checkout --ours/--theirs -- path + add -- path；冲突未解决时不误标。
- OperationContinue：merge/rebase/cherry-pick/revert 的 continue；GIT_EDITOR=true 防阻塞；abort 对应命令。
- InteractiveRebase：见 7.5。
- PlanReset/PlanUncommit：走现有 plan/token；Impact 列出将移动的分支、丢失的提交数；hard 模式 Destructive=true。
- CherryPick/PlanRevert：冲突时返回 ErrConflicted 与冲突文件，不吞掉。
- Stash/Tag：M5，非破坏性直接执行；drop stash 走 plan。

gate 与超时：

- 现有 gateTable 按仓库串行；网络操作使用独立 key，避免 fetch/push 长时间占住 stage/commit。
- 网络超时默认 300s（settings），普通写 60s，读 20s。
- gitx.Options 增加 Env []string（与 Runner.Env 合并），供编辑器助手与 GIT_EDITOR=true 使用；gitEnv 保持 GIT_TERMINAL_PROMPT=0。

### 7.5 编辑器助手（交互式 rebase 的关键）

- cmd/codebay/main.go 在启动 App 前分流：

    if len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "--git-") {
        os.Exit(giteditor.Run(os.Args[1:], os.Environ()))
    }

- internal/giteditor：
  - --git-sequence-editor：从环境变量 CODEBAY_GIT_TODO 读预置 todo 文件，覆盖 git 传入的路径，退出 0。
  - --git-message-editor：从 CODEBAY_GIT_MESSAGES 读消息队列目录，按 index 文件取下一个消息，写入 git 传入的路径；index 自增。
- gitwrite.InteractiveRebase：
  1. 校验工作区干净、base 存在、entries 非空。
  2. 在 os.MkdirTemp 写 todo 与 messages/0..n + messages/index。
  3. 构造 GIT_SEQUENCE_EDITOR、GIT_EDITOR：<exe> --git-sequence-editor / <exe> --git-message-editor；路径按平台引用（Unix 单引号，Windows 双引号），有单测。
  4. git -c core.editor=... rebase -i <base>，env 注入；超时 120s（rebase 可能较慢）。
  5. 失败/冲突：清理临时目录，返回 *Error；成功清理。
- 安全：助手只读写 git 传入的路径与环境变量指定的临时文件；不执行任意命令。
- 跨平台：Windows 下 os.Executable() 可能带空格；用双引号并测试。

### 7.6 错误模型

- 新增 sentinel（只在 UI 需要分支时加）：
  - ErrNoUpstream、ErrNonFastForward、ErrAuthFailed（由 stderr 关键词映射，如 Authentication failed、could not read Username）、ErrNetwork、ErrRebaseConflict、ErrMergeConflict、ErrNothingToCommit。
- 其余保持 *Error 原文；UI 显示 git 文本，附「复制错误」按钮。
- 所有错误不吞：提交/网络/冲突的结果必须回到 UI，写日志（logLevel）。

---

## 8. App/UI 层文件级改动

### 8.1 新增文件

| 文件 | 内容 |
|---|---|
| internal/app/gitworkbench.go | 工作台状态、打开/关闭、范围/仓库切换、顶栏、快捷键、刷新调度 |
| internal/app/gitworkbench_view.go | 三栏 View、空/错/加载态、卡片与分隔条 |
| internal/app/repos.go | 范围解析、仓库发现/去重、并行 status、分支/ahead-behind |
| internal/app/gitcommit.go | Commit 面板、勾选 stage/unstage、多仓提交、amend/sign-off |
| internal/app/gitdiffchain.go | 多文件 diff 链、上/下一个文件、忽略空白 |
| internal/app/gitlog.go | Log 状态、过滤、分页、选择、详情加载 |
| internal/app/gitlog_view.go | 过滤条、分支侧栏、提交表、详情栏、内嵌 diff |
| internal/app/gitgraph.go | 图谱绘制（Canvas/Painter） |
| internal/app/gitnetwork.go | Fetch/Pull/Push、分支 chip、网络进度（M3） |
| internal/app/gitconflict.go | 冲突 banner、文件行动作、三栏 overlay（M4） |
| internal/app/gitdiffhunks.go | hunk 级暂存/取消暂存（M4） |
| internal/app/gitrebase.go | 交互式 rebase 对话框/overlay、动作校验、执行（M5） |
| internal/app/githistory.go | reset/uncommit/reword/squash/drop/cherry-pick/revert/stash/tag（M5） |
| internal/app/gitsettings.go | Git 设置页（M6） |
| internal/gitlog/log.go / parse.go / detail.go | Log/Show/FileHistory + 解析 |
| internal/gitgraph/graph.go | lane 纯函数 |
| internal/giteditor/editor.go | 隐藏的 git 编辑器助手 |
| internal/gitread/commits.go / remotes.go / conflicts.go / operation.go | 只读增补 |
| internal/gitwrite/commit_options.go / network.go / patch.go / conflicts.go / rebase.go / history.go / stash.go / tags.go | 写增补 |

### 8.2 修改文件

| 文件 | 改动 |
|---|---|
| internal/app/app.go | App 加 workbench *gitWorkbench、workbenchReturn bool；View 分支；快捷键；关闭阅读返回工作台 |
| internal/app/dock.go | gitSummaryRow 加「展开工作台」按钮；readingActive 与工作台互斥；确认框复用 |
| internal/app/diff.go | diffView 头部加文件链/忽略空白；openDiff 支持 diffChain；hunk actions（M4） |
| internal/app/branches.go | 远程分支、分支 chip 菜单、检出远程、merge/rebase 入口（M3） |
| internal/app/panels.go | 多仓 status 复用；避免与工作台重复刷新 |
| internal/app/worktrees.go | groupForm/groupRemoval 迁入 App（M0） |
| internal/app/settings_view.go | Git 设置页（M6） |
| internal/settings/schema.go | 新增 git 组字段（M0/M3/M6） |
| internal/gitread/read.go | FilePatchWith、新只读方法 |
| internal/gitread/refs.go | 远程分支、upstream |
| internal/gitwrite/gitwrite.go | Options.Env、网络 gate、错误 sentinel |
| internal/gitwrite/changes.go | CommitWith |
| internal/gitx/gitx.go | Options.Env 合并 |
| internal/protocol/methods.go | 方法常量（M6） |
| internal/gitapi/service.go / internal/gitwriteapi/service.go | RPC 包装（M6） |
| internal/daemoncmd/run.go | 注册新方法 + capabilities（M6） |
| cmd/codebay/main.go | 隐藏助手分流 |
| cmd/render/main.go | 工作台渲染场景 |
| docs/ui-parity.md | 新增工作台章节 |

### 8.3 View 接线

    // app.go View，rail 之后
    if a.workbench != nil {
        a.gitWorkbenchView(c)
    } else if a.readingActive() {
        // 现有阅读列
    } else {
        // 现有 workspace + dockSplit
    }

- readingActive() 增加 && a.workbench == nil 的条件，避免工作台与阅读列同时出现。
- 从工作台打开 diff：a.openDiffChain(...) 设置 workbenchReturn=true，然后 readingActive 生效；closeReading 时若 workbenchReturn 则恢复工作台。
- 打开工作台时记录 a.workbenchReturn 的初始值，关闭时还原；不改变 activeProject。
- 工作台打开时 dockCollapsed 状态不变，关闭后恢复原样。

---

## 9. 协议与 daemon（M6，外部客户端）

- App 不通过 RPC 读 git；协议层是给外部客户端/未来拆分用的，不阻塞 UI。
- 先补齐现有字面量方法常量：git.plan.apply、git.discard.plan、workspaces.create、workspaces.remove.plan、branches.create、branches.fastForward。
- 新增：

| 方法 | 参数 | 返回 |
|---|---|---|
| git.log | repoRoot, revision, limit, skip, filters | commits, hasMore |
| git.show | repoRoot, hash | commit + files |
| git.fileHistory | repoRoot, path, limit | commits |
| git.blame | repoRoot, path, range | lines |
| git.stagePatch | dir, patch, reverse | ok |
| git.push / git.pull | dir, remote, branch, options | result |
| git.reset.plan / git.uncommit.plan | dir, rev, mode | plan |
| git.merge / git.conflict.resolve / git.operation | dir, ... | result |
| git.rebase.interactive | dir, base, entries | result |
| git.cherryPick / git.revert | dir, hash | result |
| git.tag.list / git.tag.create / git.stash.list / git.stash.push | ... | ... |

- DescribeResult.Capabilities 增加：git.log、git.graph、git.conflict、git.network、git.rebase。
- 响应上限 4MiB：Log 分页 200 条；diff 仍 2MiB；超过返回截断标志。
- 错误映射：沿用 gitwriteapi.writeError，新增 sentinel 映射；网络错误保留 git 文本。

---

## 10. 设置项

internal/settings/schema.go 新增 git 组（未知键透传，兼容 Swift 客户端）：

    var gitFields = map[string]*field{
        "commitWidth":           {kind: kindNumber, def: 300.0},
        "detailsWidth":          {kind: kindNumber, def: 360.0},
        "detailsVisible":        {kind: kindBool, def: true},
        "logPageSize":           {kind: kindInteger, def: 200},
        "ignoreWhitespace":      {kind: kindBool, def: false},
        "pullMode":              {kind: kindString, def: "merge"}, // merge|rebase
        "signOff":               {kind: kindBool, def: false},
        "networkTimeoutSeconds": {kind: kindInteger, def: 300},
        "autoFetchMinutes":      {kind: kindInteger, def: 0}, // 0 = 关闭
    }

- 读取方式与 ui.dockWidth 一致：启动时读，改动后 Patch 写回。
- M0 只加 commitWidth/detailsWidth/detailsVisible；其余按里程碑加。
- 设置页（M6）新增「Git」分组：默认拉取方式、忽略空白、网络超时、自动 fetch；附「打开 Git 工作台」快捷入口。
- 不把 Log 过滤条件写进 settings（会话内保留即可），避免 schema 膨胀。

---

## 11. 分阶段里程碑

> 估算是单人、含测试与渲染验收；可并行时以依赖为准。每个里程碑结束都必须 make build、make test、make render。

### M0 骨架（1–2 天）

- 迁移包级 globals：groupForm、groupRemoval、diffNotes* → App/dockUI。
- gitWorkbench 状态、View 分支、顶栏、三栏空壳、范围/仓库集合、并行 status、入口按钮/快捷键、关闭。
- git 设置组（宽度/详情开关）。
- 渲染：/tmp/codebay-go-workbench-empty.png、-workbench.png；中英文/明暗。
- 测试：范围解析、去重、空态、入口/关闭。
- 验收：能打开/关闭，看到多仓列表与空三栏；不影响现有布局。

### M1 多仓提交 + 多文件 diff（3–4 天）

- Commit 面板：分组、勾选 stage/unstage、提交信息、amend、sign-off、单仓/多仓提交、部分失败汇总。
- CommitWith、FilePatchWith、diffChain、文件链导航、忽略空白。
- 内嵌详情栏先放「变更文件列表 + diff」（详情栏的提交详情在 M2）。
- 渲染：-workbench-commit.png、-workbench-diff.png、-workbench-multi.png。
- 测试：临时双仓库提交、部分失败、amend、勾选语义、diff 链切换。
- 验收：多项目下能逐仓暂存并一次提交；diff 能连续翻文件、忽略空白。

### M2 Log/图谱/详情（4–6 天）

- internal/gitlog、internal/gitgraph、CommitFiles/CommitPatch/Remotes/Tags/Operation。
- Log 列表、分页、过滤条、分支侧栏、图谱绘制、提交详情、文件树、内嵌 diff、右键基础动作（复制/检出/新建分支/标签）。
- 多仓聚合：按时间排序 + Root 列，不画跨仓 lane。
- 渲染：-workbench-log.png、-workbench-log-detail.png、-workbench-log-filter.png、-workbench-log-multi.png。
- 测试：日志解析/分页/过滤、lane 算法、详情文件、选择与详情联动。
- 验收：10k 提交仓库首屏 < 300ms；200 条/页；图谱在分支/merge 上正确。

### M3 网络与分支（3–5 天）

- Push/Pull/Fetch、独立网络 gate/超时、错误提示、分支 chip、远程分支、upstream、推送预览/确认。
- 提交并推送、Push up to Here（M5 可先不做）。
- 渲染：-workbench-push.png、-workbench-branch-menu.png、-workbench-network-error.png。
- 测试：本地 bare remote 的 push/pull/fetch、非快进拒绝、无 upstream、认证失败文案。
- 验收：不阻塞 stage/commit；超时可取消/报错；force 只允许 --force-with-lease。

### M4 冲突与 hunk 暂存（4–6 天）

- ConflictVersions、ResolveConflict、OperationContinue/Abort/Skip、banner、冲突行动作。
- StagePatch、hunk 级暂存/取消暂存、diff 头部按钮。
- 三栏 overlay（可选，M4b）。
- 渲染：-workbench-conflict.png、-workbench-conflict-three.png、-workbench-hunk.png。
- 测试：merge/rebase 冲突接受/编辑/标记、continue/abort、hunk 暂存后 index 内容。
- 验收：冲突解决后能继续/中止；hunk 暂存不破坏上下文/CRLF。

### M5 历史改写（4–6 天）

- giteditor 助手、InteractiveRebase、rebase 对话框、todo 校验、reword 消息、edit/冲突流程。
- reset/uncommit/reword/squash/drop/cherry-pick/revert/stash/tag；危险操作 plan。
- 渲染：-workbench-rebase.png、-workbench-reset.png、-workbench-history.png。
- 测试：todo 生成、reword、squash/fixup、drop、edit+continue、冲突+abort、reset 三模式。
- 验收：交互式 rebase 在临时仓库完整跑通；失败可中止；不破坏 reflog。

### M6 协议与打磨（2–3 天）

- protocol/RPC/capabilities、设置页 Git 分组、docs/ui-parity.md 新章节、性能/无障碍/英文长文案。
- 渲染：全部工作台场景 × 明暗 × 中英。
- 测试：RPC 方法表、Describe 能力、设置 schema 默认值。
- 验收：make build/make test/make render 全绿；包可直接验收。

---

## 12. 测试计划

### 12.1 单元测试

- internal/gitlog：字段解析（含多行 body、非 ASCII、refs、空 body）、分页 HasMore、过滤参数、根提交、坏记录丢弃。
- internal/gitgraph：线性、分支、merge、octopus、根、断链、lane 复用、颜色稳定、MaxLanes。
- internal/gitread：CommitFiles 状态解析、ConflictVersions 缺失侧、Operation 检测、FilePatchWith 忽略空白。
- internal/gitwrite：CommitWith amend/sign-off、StagePatch 正/反向、ResolveConflict、OperationContinue 命令、rebase todo 生成/校验、plan Impact。
- internal/app：范围/去重、勾选语义、diff 链、日志过滤状态机、多仓提交结果汇总、状态机转移。
- internal/settings：git 组默认值/类型校验。

### 12.2 集成测试（临时仓库）

- 造仓助手：t.TempDir() + git init + 配置 user + 提交；需要网络时 git init --bare 作 remote。
- 场景：
  1. 双仓库各自有 staged，工作台一次提交；断言两个 HEAD 都前进、消息一致。
  2. 一个仓库成功、一个失败（hook 拒绝/无身份）；断言部分失败汇总、成功仓库不回滚。
  3. amend 单仓；断言 HEAD 替换、消息更新。
  4. log 过滤：作者/日期/路径/文本/无 merge/分支。
  5. merge 冲突 → 采用我方 → add → continue；断言结果。
  6. rebase 冲突 → abort；断言回到原 HEAD。
  7. 交互式 rebase：pick/reword/squash/drop 各一组；断言最终历史。
  8. hunk 暂存：只暂存一个 hunk；断言 index 与工作区差异。
  9. push 到 bare remote、非快进拒绝、pull rebase/merge。
- 所有异步断言用轮询（dockWait 模式），不用固定 sleep。

### 12.3 UI 测试

- ui.NewTester(state.View, 1280, 820)；*ForRender 钩子设置状态；断言 HasText/Texts/Click。
- 新增钩子：OpenGitWorkbenchForRender()、SelectWorkbenchRepoForRender(key)、SelectLogCommitForRender(hash)、SetWorkbenchFilterForRender(...)、OpenRebaseForRender()、OpenConflictForRender(path)。
- 断言：空态、仓库行、区头、提交按钮禁用/启用、Log 行、详情标题、diff 标题、英文文案。

### 12.4 渲染验收

- 新增截图（每张都要明暗/中英中至少一组）：
  - codebay-go-workbench-empty.png
  - codebay-go-workbench.png（多仓 + 变更）
  - codebay-go-workbench-commit.png（提交信息/amend）
  - codebay-go-workbench-diff.png（内嵌/全屏）
  - codebay-go-workbench-log.png（图谱）
  - codebay-go-workbench-log-detail.png
  - codebay-go-workbench-log-multi.png
  - codebay-go-workbench-conflict.png
  - codebay-go-workbench-rebase.png
  - codebay-go-workbench-en.png
  - codebay-go-workbench-dark.png
- 核对：不重叠、不溢出、长英文不截断关键按钮、暗色 lane 可见、行高一致。

---

## 13. 性能与上限

| 项 | 预算 | 降级 |
|---|---|---|
| 工作台首帧 | < 100ms（不跑 git） | 先画骨架 |
| 仓库 status | 每仓 20s；最多 4 并发 | 单仓失败不阻塞 |
| Log 首页 | 200 条；10k 仓 < 300ms | 骨架 + 加载更多 |
| Log 内存 | 最多 5000 条；超过提示 | 清空重载 |
| 图谱 | 每行 O(lanes)，lanes ≤ 16 | +N 折叠 |
| diff | 2MiB 截断 | 明确提示 |
| 详情文件 | 200 个上限 | 「显示全部」 |
| 网络 | 300s 默认 | 取消/超时提示 |
| 提交 | 60s/仓 | 超时报告，不重试 |
| 渲染行 | 只画可视行 | List 虚拟化 |

- 不在 View 中同步执行 git。
- 不一次性 git log 全量；不解析 ASCII graph。
- 不在内存缓存完整 patch（只缓存当前详情/当前 diff）。

---

## 14. 风险与取舍

| 风险 | 影响 | 缓解 |
|---|---|---|
| 范围过大 | 交付延期 | 冻结 MVP（M0–M2）；M3–M5 独立可停 |
| Log 大仓性能 | 卡顿/OOM | 分页、虚拟化、lane 纯函数、上限 |
| 跨仓图谱语义 | 画错 | 多仓不画 lane，只按时间列表 |
| rebase 助手跨平台 | 无法启动编辑器 | exec 直接调用 + 路径引用单测；Windows 实测 |
| 冲突误解决 | 丢改动 | 不自动合并；只接受明确选择；git index 可恢复 |
| 多仓部分失败 | 用户困惑 | 逐仓结果 + banner + 重试失败仓；不回滚 |
| 网络凭据 | push/pull 失败 | 保留 git 原文 + 提示 credential helper/SSH；不做密码输入 |
| plan token 一次性 | 重试失败 | UI 提示重新生成 plan |
| 包级 globals | 多窗口串状态 | M0 先迁移 |
| mygo diff 限制 | 大文件/合并视图 | 2 万行护栏、分页、三栏自绘 |
| 现有未提交改动 | 冲突/误改 | 只新增文件；M0 迁移小步提交；每阶段 build/test |
| 英文文案过长 | 布局溢出 | 英文渲染场景 + ellipsis/tooltip |

---

## 15. 待定问题（建议默认值）

1. 工作台是否替换 dock？建议是；关闭后恢复。若要并存，右栏保留 Git 面作为快捷入口。
2. 勾选=暂存还是 changelist 选择？建议暂存；与现有后端一致。
3. 多仓提交是否共享消息？建议共享；后续可加「每仓单独消息」。
4. 多仓 Log 是否画图？建议不画；单仓画。
5. Push/Pull 是否进 MVP？建议不进；M3。
6. 交互式 rebase 是否进 MVP？建议不进；M5。
7. 是否支持多 Log tab？本期不做；一个工作台一个 Log。
8. 是否持久化过滤条件？本期不写 settings；会话内保留。

---

## 16. 验收清单（Definition of Done）

- [ ] 能从右栏/命令面板/⌘⇧G 打开与关闭工作台，布局不破坏现有阅读列与 dock。
- [ ] 范围三档可用；多项目/工作区组/所有项目都能列出仓库并去重。
- [ ] Commit 面板能逐文件暂存/取消、批量、提交、amend、sign-off；多仓提交有确认与逐仓结果。
- [ ] Diff 能并排/统一、词级、折叠、上下差异、上下文件、忽略空白；从工作区和提交都能打开。
- [ ] Log 能分页、过滤、看图谱、选提交、看详情文件树与内嵌 diff；10k 提交不卡。
- [ ] 冲突能采用我方/对方、编辑、标记解决、继续/中止。
- [ ] hunk 能暂存/取消暂存，index 结果正确。
- [ ] 交互式 rebase 能 pick/reword/edit/squash/fixup/drop、排序、查看命令、开始/中止/继续。
- [ ] Push/Pull/Fetch 有超时、确认、错误文案；force 仅 --force-with-lease。
- [ ] 所有新增文案走 t；中英/明暗渲染验收通过。
- [ ] make build、make test、make render 通过；build/<os>-<arch>/ 最新。

---

## 附录 A：git 命令清单

| 用途 | 命令 |
|---|---|
| 仓库根 | git rev-parse --show-toplevel |
| 状态 | git status --porcelain=v2 --branch -z --untracked-files=all |
| 单文件 diff | git diff --no-color --no-ext-diff [--ignore-all-space] -- <path>；staged 用 --cached |
| 提交文件 | git diff-tree --no-commit-id --name-status -r -z --root <hash> |
| 提交 diff | git diff <hash>^ <hash> -- <path>；根提交 git show <hash> -- <path> |
| Log | git log --no-color --topo-order --format=... --max-count=N --skip=S [filters] -- [paths] |
| 文件历史 | git log --follow --format=... -- <path> |
| 分支 | git for-each-ref --format=... refs/heads refs/remotes |
| 远端 | git remote -v |
| 标签 | git tag --format=... |
| 冲突版本 | git show :1:<path> / :2: / :3: |
| 采用一侧 | git checkout --ours/--theirs -- <path> + git add -- <path> |
| 继续 | git merge --continue / git rebase --continue / git cherry-pick --continue / git revert --continue（GIT_EDITOR=true） |
| 中止 | git merge --abort / git rebase --abort / git cherry-pick --abort / git revert --abort |
| 推送 | git push [--set-upstream] [--force-with-lease] <remote> <branch> |
| 拉取 | git pull --no-rebase|--rebase [--autostash] <remote> <branch> |
| hunk 暂存 | git apply --cached [--reverse] --whitespace=nowarn <patch> |
| 交互式 rebase | GIT_SEQUENCE_EDITOR=... GIT_EDITOR=... git rebase -i <base> |

## 附录 B：快捷键总表

见 §5.2。原则：与 IntelliJ 对齐的用 ⌘⇧K（Push）、⌘⇧T（Update）、⌘Enter（Commit）；CodeBay 已有的 ⌘K 命令面板不抢。

## 附录 C：与 Rebased/IntelliJ 的差异清单

- 无 changelist/Shelf/Commit Checks；用暂存区。
- Log 是工作台模式，不是编辑器 tab；单实例。
- 多仓不画跨仓图谱；有 Root 列。
- 冲突先做「接受一侧 + 编辑 + 标记」，三栏查看后置。
- 无 GPG 签名 UI、无 submodule/LFS UI。
- 保留 AI 提交信息、worktree 组、现有右栏 Git 面。

## 实施状态（2026-11-23）

M0–M5 已落地，M6 完成设置与打磨，协议部分未做。

- 入口：⌘⇧G、命令面板「打开 Git 工作台」、右栏 Git 面顶部按钮；Esc 外的返回按钮关闭。
- M0/M1：三栏工作台、当前/分组/全部范围、多仓变更分组、checkbox 即暂存区、共享提交信息逐仓串行提交、部分失败不回滚。
- M2：gitlog 分页、gitgraph 单仓 lane 图谱、文本过滤、提交详情文件树、提交文件 diff、分支选择器（HEAD 或本地分支）。
- M3：抓取/拉取/推送，网络错误映射，拉取 merge/rebase 由设置决定。
- M4：冲突行保留我方/对方、hunk 级暂存与取消暂存、操作横幅继续/跳过/中止（中止二次确认）。
- M5：交互式变基对话框（pick/reword/edit/squash/fixup/drop）、拣选、还原、soft/mixed/hard 重置、撤销最近提交；隐藏子命令 --git-sequence-editor / --git-message-editor 已接入 main。
- M6：设置组 git（commitWidth、detailsWidth、logPageSize、ignoreWhitespace、pullMode、signOff、networkTimeoutSeconds）、可拖动分栏并回写宽度、Amend/Sign-off、⌘R 刷新、diff 忽略空白。autoFetchMinutes 未实现，已从 schema 移除；RPC 协议方法未新增。
- 验证：go build ./...、go vet、go test ./internal/app/ ./internal/settings/ 通过；cmd/render 生成工作台截图核对三栏与分栏方向。
- 已知限制：Log 只显示单仓历史（多仓按 Root 列的设计未实现）；分支操作仍在右栏 Git 面，工作台内只有选择器。
