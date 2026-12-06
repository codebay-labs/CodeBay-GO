# ActivityRail · 导航

68px 宽的活动栏：抽屉切换、Agent/编辑器/Git 三个模式按钮（激活态 + badge）、底部主题切换与设置。

## 使用指南

消费者需要提供：

- 当前模式（agent/code/git）与切换回调；各模式的 badge 计数（Agent=运行中会话数，Git=变更数，0 时不显示）。
- 抽屉开合状态（sidebar 按钮的选中态由抽屉是否展开决定）。
- 当前主题（决定底部显示 moon 还是 sun）与设置入口。
- macOS 红绿灯由系统绘制覆盖在顶部 40px band 上，预览中以标准三色圆点示意。

## 精确规格与源路径

- 整体：`internal/app/rail.go:32-63`（activityRail）。宽 68（--activity-rail-width）、Activity 底、右缘 1px Separator；lightsRow h40 DragWindow；toggle 行 h36 居中 chromeButton("sidebar",32)；分隔行 Padding(4,0) 内 24×1 Separator；底部 Column Padding(0,0,12,0)、Gap8、居中 moon/sun 36 + gear 36。
- 模式按钮：`internal/app/rail.go:68-129`（modeButtons）。图标 sparkles/code/git-branch，文案 Agent/编辑器/Git；每行 h48 居中：指示条 4×20 r2（激活 Brand，否则透明）+ 2px gap + 40×40 r12 按钮 + 6px 配重。激活板 light=Surface / dark=#27272a，ring 边 light=rgba(0,0,0,.05) / dark=rgba(255,255,255,.10)（1px）；hover=Hover；图标 19，激活 Brand / 否则 Muted。
- badge：同段。Absolute Top(-2) Right(-2)，h15、minw15（Git 16）、Padding(0,4)、r7.5，Brand 底（Git 用 Amber），字 9 bold OnInk。
- chromeButton：`internal/app/icons.go:132-160`，字形=尺寸×0.52，≥36 圆角 12。

手写 1:1 复刻自上述路径，非自动同步。

## 对比度说明（保留源码原值）

dark 主题 OnInk #0d0d0f / Brand #0071e3 ≈ 4.13:1（badge 9px 文本，低于 4.5:1，按源码保留）；light 主题 Faint #a0a0a0 / Canvas #efefef 的标注文本亦低于 4.5:1。
