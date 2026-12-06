辅助面板 Dock：304px 右栏，faceTabs 切换工作树/终端/Git 等 face，工作树 face 的项目行、工作区列表与新建工作树按钮的手写 1:1 预览。

## 使用指南

消费者需要提供：当前模式提供的 face 列表与选中 face、项目名、工作区列表（主工作区＋各 worktree 的分支/目录名）、选中工作区路径。

- Dock 宽 304px（`--dock-width`，可拖拽调整并持久化）；**无自身卡片**——它画在与工作区共享的 Surface 卡内（预览用 hairline 边勾勒片段）。内容 Column pad 0 10px 10px，gap8。
- 头行 h40 gap6：「辅助面板」10px bold Faint ＋ faceTabs ＋ 弹性空隙 ＋ 收起按钮（iconButton 28，x）。
- faceTabs：ui.Button pad 2px 7px、h24（controlSize）、r6、border 1 Separator；选中＝`--chip` 底＋Ink 字（不再响应 hover），默认＝Surface 底＋Muted 字，hover `--chip-hover`；内层 gap4：图标 12 ＋ 名称 11px。face 图标：工作树 stack / 项目文件 folder / Git git-branch / 终端 terminal / 引用 search / 提交 note。
- 项目行 h32 gap6：项目名 13px Muted grow ＋ 新建工作树 iconButton（plus 28）。busy 时追加「执行中…」10px Faint。
- 「工作区」label：10px Faint，letter-spacing 0.4，pad 8px 6px 4px。
- 工作区行（worktreeRow）：h32（dockRowHeight）pad 0 6px gap6 r8（rowRadius）；选中＝`--selected-row`，hover＝`--hover`。主工作区＝folder 14 Muted ＋「主工作区」12px Ink；checkout＝git-branch 11 Muted ＋ 分支名 12px Ink ＋ 目录名 12px Ink grow 省略。右键菜单：删除工作树… / 分支…。
- 底部 addButton「新建工作树」：h24 撑满宽，pad 0 12px 0 10px，r6，gap5，Surface 底 border 1 Separator，hover `--hover`；plus 10 Muted ＋ 文字 11px Ink。
- 脚部：Separator 1px ＋ h28 行「辅助信息 · 不替代主导航」10px Faint。

## 源路径

- internal/app/dock.go:23-58（face 名称/图标）、:123-150（dockFaceTabs）、:168-181（dockSplit，RightToLeft）、:219-260（dockBody）
- internal/app/worktrees.go:20-62（worktreesFace：项目行、工作区 label、新建工作树）、:136-180（行序与分组）、:185-227（worktreeRow）
- internal/app/theme.go:291-307（dockRowHeight 32 / rowRadius 8 / topBarHeight 40 / controlSize 24）
- internal/app/icons.go:163-193（iconButton 28 / addButton）

手写 1:1 复刻自 internal/app/dock.go 与 internal/app/worktrees.go，非自动同步。

## 对比度说明（保留源码原值）

faint #a0a0a0/白 2.61（辅助面板标题、工作区 label、脚注）、muted #777777/白 4.48（项目名、默认 face 文字）低于 4.5:1，按源码保留；深色主题达标。
