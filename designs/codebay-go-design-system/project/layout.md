# 布局与结构尺寸

窗口自左向右四列：活动栏 `--activity-rail-width`(68) → 会话抽屉 `--rail-width`(264) → 主卡（弹性）→ 辅助面板 `--dock-width`(304，可关)。主卡距窗口四边 `--card-inset`(8)，卡间 `--card-gap`(8)，圆角 `--radius-14`，边 `--card-edge`；窗口底 `--canvas`。

主卡内部自上而下：tabStrip `--top-bar-height`(40) → 内容 → 状态栏 `--status-bar-height`(32，顶线 `--footer-rule`)。Agent 内容列最大 `--agent-column-width`(860)，消息间距 `--agent-gap`(14)。

| token | 值 | 用途 | 源 |
| --- | --- | --- | --- |
| activity-rail-width | 68px | 活动栏 | internal/app/rail.go |
| rail-width | 264px | 会话抽屉 | internal/app/rail.go |
| dock-width | 304px | 辅助面板默认宽 | internal/app/dock.go |
| reader-list-width | 300px | 阅读列表 | internal/app（reader） |
| card-inset / card-gap | 8px | 主卡浮起 | internal/app/theme.go:264-314 |
| top-bar-height | 40px | tabStrip | internal/app（tabStrip） |
| tab-height / tab-min-width / tab-max-width | 28 / 110 / 190px | tab | 同上 |
| status-bar-height | 32px | 状态栏 | internal/app/workspace.go:585-640 |
| nav-row-height | 36px | 活动栏模式行区域 | internal/app/rail.go |
| session-row-height | 34px | 会话行 | internal/app/rail.go |
| project-row-height | 36px | 项目行 | internal/app/rail.go |
| dock-row-height | 32px | dock 行 | internal/app/dock.go |
| control-size | 24px | 小控件 | internal/app/icons.go:116-216 |
| tool-button-size / bottom-button-size | 28px | 图标按钮 | 同上 |
| icon-size / icon-slot | 16 / 18px | 图标 | 同上 |
| agent-column-width / agent-gap | 860 / 14px | Agent 列 | internal/app/agentview.go:29-835 |
| agent-chip-height | 24px | composer chip | internal/app/agentcomposer.go:17-258 |
| home-column-width | 680px | Home 列 | internal/app/home_tokens.go |
| home-mark-size / home-send-size | 56 / 36px | Home 标志/发送 | 同上 |
| home-top-inset / home-side-inset | 56 / 32px | Home 边距 | 同上 |
| palette-width | 680px | 命令面板 | internal/app/palette.go:19-27 |
| palette-field-height / palette-row-height / palette-list-height | 52 / 34 / 344px | 面板行 | 同上 |
| settings-window-width / height | 720 / 640px | 设置窗口 | internal/app/settings_view.go:13-17 |
| settings-nav-width / page-padding / top-inset | 160 / 20 / 52px | 设置页 | 同上 |
| floating-width / height | 380 / 720px | 悬浮窗 | internal/app/floating_geometry.go:10-30 |
| floating-capsule-width / height | 60 / 36px | 胶囊 | 同上 |
| floating-composer-height / status-height | 92 / 24px | 悬浮输入/状态 | 同上 |

活动栏细节（internal/app/rail.go）：顶 lightsRow h40 可拖窗；toggle 行 h36；分隔 24×1；模式行 h48 = 指示条 4×20 r2（on `--brand`）+ 2px + 40×40 r12 按钮（on  plate `--surface`/dark #27272a + ring）+ 6px 平衡；图标 19px；badge h15 minw15 r7.5 pad0,4 字 9 bold `--on-ink`，底 `--brand`（Git 用 `--amber`，宽 16）；底部 moon/sun + gear 36px，pad bottom12 gap8；右缘 1px `--separator`。

抽屉细节：railTopInset 2；项目行 h44 pad0,12 gap6（mark 20 + 名 13 bold + chevron 12 + plus 28）；标题行 h32（caption 11 bold `--faint` + pill h16 r8 tint alpha.14 字 10）；搜索井 h28 r8 `--chip` 底；会话行 h34 r10 gap8（mark 13 + 标题 12 + 运行 dot6 `--green` + 「运行中」10.5 `--brand` + 相对时间 10 `--faint`）；空态 h22 字 11；显示更多 h30 字 11 `--brand`；默认显示 12 条。
