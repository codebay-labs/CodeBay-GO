# 013 - 主内容卡片内子页面与右侧栏各自硬编码背景色导致 header / body / dock / footer 色差割裂

- **日期**：2026-12-26
- **级别**：P1
- **领域标签**：`mygo-ui`
- **涉及文件**：`internal/app/workspace.go`、`internal/app/bg_tasks.go`、`internal/app/dock.go`、`internal/app/channels_thread_drawer.go`、`internal/app/channels_ui.go`、`internal/app/bot_directory_ui.go`、`internal/app/cron_ui.go`、`internal/app/project_hub.go`、`internal/app/settings_design.go`、`internal/app/settings_view.go`、`internal/app/panel_style_test.go`、`internal/app/settings_theme_test.go`、`internal/app/workspace_background_test.go`

## 现象与影响

主内容卡片（`workspace-card-surface`）的 header、主体、右侧 dock 与底部 footer 之间出现明显的背景色接缝：Bot Directory（`机器人档案`）、Cron（`定时任务`）、Channels 右侧 dock（`机器人信息` / `话题详情` / `话题串`）、Project Hub 与 Git Workbench 都能看到不同灰度拼接。暗色模式下尤为刺眼：卡片根的 `terminalGround()`（如 `#131418`）、列表列使用的 `p.Drawer`（`#1C1C1F`）与详情列/页脚的 `p.SideFill`（`#202125`）形成三种相邻色块，header 与 footer 又可能落在第四种底色上。切换 Channels 会话、Bot Directory、Cron 或 Git 标签页时，接缝还会跟随重绘闪烁。

## 根因分析

`workspace-card-surface` 之前无条件绘制 `a.terminalGround()`，而各子页面、分栏、右侧 dock 与 footer 又各自独立硬编码整面底色：

- Bot Directory 左侧主列表写死 `p.Drawer`，右侧详情写死 `p.SideFill`；
- Cron 左侧任务列表写死 `p.Drawer`，右侧详情写死 `p.SideFill`；
- Channels 右侧 dock 外层写死 `a.channelDockPalette().SideFill`，话题抽屉与输入区也写死 `p.SideFill`；
- Project Hub 写死 `p.SideFill`，Git Workbench 外层写死 `p.SideFill`；
- `workspaceFooterBar` 按 `workspaceFooterSideFill()` 在 `Transparent` 与 `p.SideFill` 之间切换，且没有覆盖 Channels/Bot Directory/Cron。

这些字段彼此独立演化，每新增一个卡片内页面就会再次引入一套背景覆盖，最终 header、body、dock、footer 无法保证同色。

## 错误模式 vs 正确修复

```go
// 错误模式（禁止再写）：卡片根画一种底色，子页面/分栏/右侧栏/footer 又各自覆盖
card := a.card(ui.Column().Key("workspace-card-surface"), a.terminalGround())

// 子页面左侧列表硬编码 p.Drawer，右侧详情硬编码 p.SideFill
left := ui.Column().Style(s.Background(p.Drawer))
right := ui.Column().Style(s.Background(p.SideFill))

// 右侧 dock 或话题抽屉整面覆盖
dock := ui.Column().Style(s.Background(a.channelDockPalette().SideFill))
thread := ui.Column().Style(s.Background(p.SideFill))

// footer 额外按模式切换底色
background := style.Transparent
if sideFill {
    background = p.SideFill
}
footer := ui.Column().Key("workspace-footer-bar").Style(style.Background(background))

// 正确做法：非编码页面根部单一真相源（群聊消息区底色），响应式切换；编码区保留自有底色，子区域透明继承
func workspaceContentGround(p Palette) s.Color {
    if p.Dark {
        return p.Canvas
    }
    return mixColor(p.Canvas, p.Surface, 0.42)
}

func (a *App) workspaceCardGround() s.Color {
    if a.mode() == workspace.Code || a.mode() == workspace.Agent {
        switch a.frontKind() {
        case "workbench", "commit", "branch":
            return a.palette.SideFill
        }
        return a.terminalGround()
    }
    return workspaceContentGround(a.palette)
}

cardGround := ui.NewSignal(a.workspaceCardGround())
ui.OnFrame(func(ui.Frame) bool {
    if next := a.workspaceCardGround(); next != cardGround.Peek() {
        cardGround.Set(next)
    }
    return true
})
card := a.card(ui.Column().Key("workspace-card-surface"), cardGround.Peek()).
    Style(s.Background(cardGround.Get), s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Align(s.Stretch))

// 子页面、分栏、右侧 dock、header 与 footer 都不再设置整面背景
left := ui.Column().Style(s.Width(248), s.Height(s.Fill), s.NoShrink(true))
right := ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill))
footer := ui.Column().Key("workspace-footer-bar").Style(style.Background(style.Transparent))
```

## 2026-12-27 补充：非编码页面按群聊双区对齐，编码工作区保持原样

> 说明：此前一轮「所有页面统一为 `terminalGround`」的方案已被用户否决并取代；当前规范以群聊实际视觉为唯一基准，分左右两区。

- **唯一基准（实测当前群聊）**：
  - ① 左侧导航 / 列表空白 = 群聊会话列表空白 = `p.Drawer`（亮 `#F9F9FB`，暗 `#1C1C1F`）；
  - ② 右侧主内容 = 群聊消息正文空白 = 亮色 `mixColor(p.Canvas, p.Surface, 0.42)`（`#F6F6F7`）/ 暗色 `p.Canvas`（`#090A0D`）。
  - 保留明暗主题原有色差（暗色 ② 比 ① 更深），禁止恢复旧 `chatBg` 字段名、写死纯黑或额外加深，也不从 `terminalGround()` 派生。
- **非编码页面**（私聊、群聊、项目、Git、档案、定时任务等）：`workspaceCardGround()` 统一返回 `workspaceContentGround(a.palette)`；页头、正文、内部分栏、右侧 dock 与 `workspaceFooterBar` 全部透明继承，因此 ② 内各点一致。左侧浮动导航抽屉继续由 `drawer()` 绘制 `p.Drawer`（①）。`channels_ui.go` 不再保留 `chatBg` 或话题说明条的整面底色；输入区外围透明、局部输入卡片保留 `p.Surface`。
- **设置窗口**：`settingsPalette()` 设 `SettingsGround = workspaceContentGround(p)`、`SettingsSide = p.Drawer`；设置内容根部绘制 `Background(p.SettingsGround)`（②），`settingsNav` 显式绘制 `Background(p.SettingsSide)`（①），中间分栏线保留；`settingsBackground()` 预涂色随 ② 变化。
- **编码工作区例外（整体保留原样）**：`workspace.Code` 与 `workspace.Agent`（活动栏「编辑器」共用）继续沿用原有 `workspaceCardGround()` 逻辑（普通为 `terminalGround()`，Git 工作台/提交/分支标签为 `SideFill`）；左侧资源管理器、右侧新会话山水背景（`drawHomeInk`）、标签栏、输入区、页脚、编码会话、编辑器与终端均不改动，也不套用群聊双区配色。
- **保留局部层次**：卡片、气泡、输入框、项目卡片、选中态、分隔线保持原样；最左活动栏、窗口缝隙、浮层与抽屉边缘不变。
- 保留 `workspace-card-surface` 根部的 `ui.Signal` + `ui.OnFrame` 响应式绘制，主题与页面切换在根部同步更新。

## 防回归措施

- `TestWorkspaceCardMatchesGroupChatAcrossPages`：在 Light/Dark 下用真实左栏 + 主卡片 `a.View` 夹具覆盖群聊、私聊、Bot Directory、Cron、Project Hub、Git Workbench，采样 ① 左列表空白与 ② header/正文空白/分栏/右侧 dock/footer；断言①等于独立基准 `p.Drawer`、②等于群聊消息区基准、①≠②、暗色②亮度<①，跨页一致。基准字面量写在测试里，避免与生产派生同步漂移。
- `TestWorkspaceCardGroundSwitchesWithThemeAndPage`：同一窗口内亮→暗主题切换后立即断言双区更新，再切项目管理页与回群聊，验证双区基准保持不变。
- `TestSettingsWindowSplitsListAndContentGrounds`：采样设置窗口导航空白（①）与顶部留白/内容右侧留白（②），断言双区与独立基准一致，并在同一窗口切暗色后立即跟随；`TestWindowBackgroundFollowsTheTheme` 断言 `settingsBackground()` 为 `#F6F6F7` / `#090A0D`。
- `TestCodingWorkspaceKeepsItsOwnGround`：群聊切到 `Code`/`Agent` 后断言 `workspaceCardGround()`、页脚与左抽屉保持原底色（`terminalGround()` / `p.Drawer`）且不等于群聊②；切回群聊恢复双区。
- `TestNoCompetingWorkspacePaneGrounds`：静态扫描子页面/分栏/dock/footer 文件，禁止 `Background(p.SideFill)`、`Background(p.Canvas)`、`chatBg`、`listBg := p.Drawer` 与 `workspaceContentGround`；要求 `settings_design.go` 使用 `workspaceContentGround(p), p.Drawer` 且不再出现 `p.SideFill`/`terminalGround()`，`settings_view.go` 同时绘制 `SettingsSide`（导航）与 `SettingsGround`（内容根）。
- 在 `AGENTS.md` 的「CI 高发错误」与 `CLAUDE.md` 的「CI 高发错误速查」中同步硬约束：非编码页面按群聊①列表=`p.Drawer`、②主内容=`workspaceContentGround(p)` 双区对齐，由 `workspaceCardGround()`/`SettingsGround`/`SettingsSide` 在根部响应式绘制，子区域透明继承；编码工作区保留原终端/山水/编辑器/终端样式。
