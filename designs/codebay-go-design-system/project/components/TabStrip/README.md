# TabStrip · 导航

主工作区顶部的 40px 标签栏：agent 标签（mark + 标题 + ×）、右侧「只显示当前项目 / 新建标签 / 重启当前会话 / 切换右栏」按钮。

## 使用指南

消费者需要提供：

- 标签列表：agent（决定 mark）、标题、是否选中、是否需处理（attention，用 Amber dot 替代 mark）。
- 关闭/新建/重启回调；「只显示当前项目」与右栏开合两个开关状态。
- 容器底色为 terminalGround（默认 CodeBay Light #fdfdfe / CodeBay Dark #0f0f11，tokens 未收录，按笔记内联）。

## 精确规格与源路径

- 栏：`internal/app/terminal.go:172-215`（tabStrip）。h40（--top-bar-height）、PaddingStart12/End12、Gap6；横滚 tabs Gap4；dragBand grow；右侧 list toggle28（on=stripCurrentProject「只显示当前项目」）、plus iconButton28（「新建标签」）、refresh iconButton28（有会话时「重启当前会话」）、panels toggle28（on=!dockCollapsed「切换右栏」）。
- 标签：`internal/app/terminal.go:217-278`（tabItem）。h28（--tab-height）、min110 max190、Padding(0,10)、Gap6、r10；active=SelectedRow、hover=Hover；attention=dot6 r3 Amber，否则 AgentMark12；标题 12 Ink SingleLine ellipsis；close 16×16 r4、x11 Faint、hover Hover，仅 active/hover 显示，否则 16×16 占位。
- iconButton/chromeButton：`internal/app/icons.go:132-163`，28px、r8、字形=尺寸×0.52。
- 与任务描述的差异：右侧「+」在源码中是 iconButton28（chromeButton），不是 addButton；已按源码复刻。

手写 1:1 复刻自上述路径，非自动同步。

## 对比度说明（保留源码原值）

light 主题 Faint #a0a0a0 / 底 #fdfdfe ≈ 2.6:1（× 图标与标注，低于 4.5:1，按源码保留）。
