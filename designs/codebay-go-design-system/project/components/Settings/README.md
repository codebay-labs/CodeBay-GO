设置窗口：720×640，160px 侧边导航＋分组设置行（valueMenu / Switch / 输入框）的手写 1:1 预览，展示通用页。

## 使用指南

消费者需要提供：页列表与当前页、每页的行（label、detail、控件类型与当前值）。写入走 settings.json Patch；外观变更会立即重绘主窗口。

- 窗口：720×640（`--settings-window-width/height`），底 `--settings-ground`。⌘, 或 Esc 关闭。预览按 82% 缩放展示，控件像素值均为自然尺寸。
- 导航：w160（settingsNavWidth），底 `--settings-side`，padY40 padX10 gap2；行 h30 padStart9 padEnd10 r8 gap7；选中＝`--selection` 底＋Ink，hover＝`--hover`，默认 Muted；图标 16 ＋ 标题 13px。页序：通用 gear / Agents cpu / 终端 terminal / 编辑器 pencil / 语言服务 stack / 悬浮窗 gear / 通知 bell / AI sparkles / 项目 folder / 高级 wrench。
- 内容：Scroll grow，padX20（settingsPagePadding）padY52（settingsTopInset）gap16。
- 分组卡（settingsGroup）：`--surface` 底 r10（panelRadius）。
- 行（settingsRow）：padY9 padX14 minHeight36 gap12；左侧 label 列 grow gap2：label 13px Ink 单行省略，detail 11px Faint 单行省略；右侧控件。除首行外每行上方 0.5px Separator 细线。
- valueMenu：padY3 padX6 r8 gap6，hover `--hover`；当前值 12.5px Ink ＋ chevrons-up-down 10 Muted；点击弹菜单。
- Switch（mygo ui.Switch）：36×20 r10；关＝Separator.mix(Ink,.15)（浅 #cccccc / 深 #474747），开＝`--accent`（中性色，非品牌蓝），140ms 过渡；旋钮白色 16px inset2，阴影 0 1px 3px rgba(0,0,0,.25)。点击行文字也能切换。
- 通用页行：外观（跟随系统/浅色/深色）、语言（跟随系统/简体中文/English）、启动行为（恢复上次项目/显示欢迎页）、默认 Agent（内置 agent 列表）、退出前确认（Switch，默认开，detail「有会话在运行时，退出前说明会怎样并询问一次」）。组下注 11px Faint：「亮 / 暗色会同时切换窗口、三栏与终端配色。任何时候都能用 ⇧⌘D 一键切换。」

## 源路径

- internal/app/settings_view.go:13-17（窗口/导航/内边距常量）、:140-180（窗口骨架）、:258-282（settingsNav）、:286-308（settingsPageIcon）、:312-334（settingsValueMenu）、:338-341（settingsGroup）、:370-388（settingsRow）、:398-412（settingsToggle）
- internal/app/settings_pages.go:20-68（通用页）
- internal/app/settings_state.go:29-40（页序与标题）
- third_party/mygo/ui/widgets.go:280-300（Switch）

手写 1:1 复刻自 internal/app/settings_view.go，非自动同步。

## 对比度说明（保留源码原值）

faint #a0a0a0/白 2.61（detail、注脚）、muted #777777/白 4.48（默认导航文字）低于 4.5:1，按源码保留；深色主题达标。Switch 关态 #cccccc 上的白色旋钮对比亦低，属源码原值。
