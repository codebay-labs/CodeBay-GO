数据驱动网格展示全部 27 个终端主题卡：主题地面 + 名称 + 光标条 + 16 色 ANSI 条，选中 ring。

## 使用指南

消费者需要提供：
- **主题数据**：全部 27 个主题的精确色值见 `project/terminal-themes.md`（抄录自 `terminal_palettes.go`）。预览以内联 JSON + classic script 渲染网格。
- **选中项**：默认浅色槽选中 CodeBay Light（id `light`）。

卡画法（`settingsThemeCard`，`terminal_theme.go:71-111`）：
- 卡：Grow pad6 gap5 r10（panelRadius）Chip 底；默认 border 1 Hairline；hover ChipHover + border 1 Hairline；**选中 border 1.5 Brand**（底色不变）。
- preview 行：h32 r8（rowRadius）主题 bg padX7 gap5：光标条 Box 3×12 r1（`pal.cursor || fg`）+ 名 10 bold fg + Spacer + 选中徽章 14 r7 Brand（check 8 OnInk）。
- ansi 行：gap2，16 个等宽 Box grow h7 r1.5。
- 点击写 `settingsPatch(path, id)`。
- 网格每行 3 卡 gap10（`terminal_theme.go:55-57`）；设置页按明暗分浅色（10）/ 深色（17）两组（`settings_pages.go:88-89`），本预览按源码顺序展示全部 27 个。

> 注：任务描述提到「用主题 fg/accent 的 mono 示例行」，但源码卡内**无 mono 示例行**（只有光标条 + 名 + ANSI 条），以源码为准。

## 源路径

- `internal/app/terminal_theme.go:71-111`（settingsThemeCard）、`:115-119`（terminalGround）、`:42-67`（settingsThemeCards 网格）
- `internal/app/terminal_palettes.go:19-50`（27 主题全值 + 顺序）
- `internal/app/settings_pages.go:88-89`（浅色 / 深色组与 settings 路径）

手写 1:1 复刻自 `internal/app/terminal_theme.go`，非自动同步。

## 对比度

各主题卡内「名 fg / 主题 bg」的对比度按源码原值保留（部分主题偏低，不做修正）；选中徽章 OnInk / Brand 满足对比度。
