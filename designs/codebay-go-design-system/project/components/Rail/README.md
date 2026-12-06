# Rail · 导航

264px 宽的会话抽屉：项目切换头、「Agent 会话」标题行 + 运行中 pill + 新建铅笔、搜索井、会话行（运行中/选中/空闲/占用中）、空态与「显示更多」。

## 使用指南

消费者需要提供：

- 当前项目（名称、ID——决定 IDEA 渐变头像的字母与色对，fnv32a(ID)%9）与项目列表、新建项目入口。
- 会话列表：标题、agent（决定 mark）、状态（running/held/gone/空闲）、相对时间；运行中会话数（pill 文案「%d 运行中」）。
- 搜索词与过滤逻辑；选中会话 id；「显示更多」的剩余条数（默认展示 12 条）。

## 精确规格与源路径

- 抽屉：`internal/app/rail.go:154-179`（drawer）。宽 264（--rail-width）、Rail 底、railTopInset 2；结构 projectSwitchRow → agentHeader → 1px Separator → Scroll Padding(4,12) Gap1。
- 项目头：`internal/app/rail.go:263-336`。h44、Padding(0,12)、Gap6；按钮 h32、Padding(0,8)、Gap8、r8、Grow、hover Hover：projectMark20 + 名 13 bold Ink ellipsis + chevron-down12 Faint；plus chromeButton28；下 1px Separator。
- 项目头像：`internal/app/rail.go:341-351,355-365`。r=尺寸×.25、LinearGradient 135°、字母=尺寸×.55 bold #fff；9 对渐变见 project/AGENTS.md，本卡用第 5 对 #3574f0→#7a64f0。
- 标题行：`internal/app/rail.go:184-197,245-259`。h32、Padding(0,12)、Gap6；caption 11 bold Faint；pill h16、Padding(0,6)、r8、底=Brand alpha .14、字 10 Brand；pencil headerButton22（`internal/app/rail.go:803-826`：r6、字形 14 Label、hover Hover）。
- 搜索井：`internal/app/rail.go:202-241`。行 h32 Padding(0,12)；井 h28、PaddingStart9/End6、Gap6、r8、Chip 底；search14 Faint；TextInput font12、bg Chip、border1 Chip、占位「搜索会话…」12 Muted。
- 会话行：`internal/app/rail.go:445-517`（sessionRow）、:529-553（runningSessionRow）。h34、PaddingStart8/End8、Gap8、r10；AgentMark13；标题 12 Ink ellipsis；running=dot6 r3 Green +「运行中」10.5 Brand；held=lock11 Faint +「占用中」10.5 Brand、标题/mark Faint；gone=标题 Faint +「… · 记录已删除」；trailing 相对时间 10 Faint（relative :640-656：刚刚/%d 分钟前/%d 小时前/%d 天前/1月2日）；选中 SelectedRow、hover Hover（运行中行 hover SidebarHoverFill）。无标题→「（无标题会话）」。
- 空态：`internal/app/rail.go:746-748`。h22、PaddingStart10、字 11 Faint「还没有会话记录」。
- 显示更多：`internal/app/rail.go:589-607`。h30、Padding(0,8)、r10、字 11 Brand「显示更多（还剩 %d 条）」，hover SidebarHoverFill、pressed SidebarPressedFill。

手写 1:1 复刻自上述路径，非自动同步。

## 对比度说明（保留源码原值）

light 主题 Faint #a0a0a0 / Rail #f7f7f8 ≈ 2.5:1、Muted #777777 / Surface ≈ 4.48:1，均低于 4.5:1，按源码保留（相对时间、空态、占位等小字号文本）。
