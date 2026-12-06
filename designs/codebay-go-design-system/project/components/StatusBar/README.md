# StatusBar · 导航

主工作区底部的 32px 状态栏：左侧「项目名 · 路径」、右侧当前分支，顶部 1px footer-rule。

## 使用指南

消费者需要提供：项目名、项目绝对路径（展示前经 shorten() 把 home 前缀换成 ~）、当前分支名。无项目/无分支时对应段为空。

## 精确规格与源路径

- 源：`internal/app/terminal.go:147-170`（terminalFooter）。1px FooterRule（homeFooterRule）+ 行 h32（--status-bar-height）、Padding(0,16)、Gap8；项目名 11 Muted +「·」11 Faint + shorten(path) 11 Muted + spacer + branch 11 Muted。
- shorten：`internal/app/dock.go:632-638`，home 前缀→「~」+其余。
- 与任务描述的差异（以源码为准）：①任务给的 `internal/app/workspace.go:585-640` 实为 Git 工作台头与布局段，状态栏真实来源是 terminal.go:147-170；②任务描述路径为 mono，源码该 Text 未调用 Font()，随默认 sans，已按源码复刻。
- 容器底=terminalGround 默认主题 bg（light #fdfdfe / dark #0f0f11，tokens 未收录，按笔记内联）。

手写 1:1 复刻自上述路径，非自动同步。

## 对比度说明（保留源码原值）

light 主题 Muted #777777 / 底 #fdfdfe ≈ 4.4:1、Faint #a0a0a0 ≈ 2.6:1，低于 4.5:1，按源码保留。
