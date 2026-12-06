# 终端主题（27 个）

全部 27 个终端主题的精确色值，抄录自 `internal/app/terminal_palettes.go:19-50`（map 定义 :19-47，`terminalPaletteOrder` 顺序 :50）。色值为 `#RRGGBB`；`cursor` / `cursorText` / `selBg` / `selFg` 在源码中可为 `nil`，表中以「—」表示（终端回退到默认行为）。

## 使用说明

- **默认随 app 外观**：`terminalGround`（`internal/app/terminal_theme.go:115-119`）按 appearance 选择——dark 或系统深色 → `dark`（CodeBay Dark），否则 → `light`（CodeBay Light）。
- **用户可按槽覆盖**：设置页「终端」分浅色 / 深色两组（`internal/app/settings_pages.go:88-89`），分别写入 `terminal.themes.light`（浅色 10 个）与 `terminal.themes.dark`（深色 17 个）。点击主题卡即写 `settingsPatch(path, id)`。
- **主窗口**：亮 / 暗两槽使用同一主题（`palette.Dark` 时两槽都取深色主题）。**悬浮窗**：使用亮 / 暗一对（pair）。
- 主题卡画法见 `components/TerminalThemes/`；本表是数据源，预览卡按此渲染。

## 主色值

| id | 名称 | 明暗 | fg | bg | cursor | cursorText | selBg | selFg |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| light | CodeBay Light | 浅 | #0A0A0A | #FDFDFE | #0A0A0A | #FDFDFE | #D6E4FD | #0A0A0A |
| dark | CodeBay Dark | 深 | #ECECEF | #0F0F11 | #ECECEF | #0F0F11 | #2C3A5C | #ECECEF |
| acrylic-dark | Acrylic Dark | 深 | #FFFFFF | #202020 | #60CDFF | — | #264F78 | — |
| april-dark | April Dark | 深 | #FFFFFF | #141B18 | — | — | — | — |
| april | April | 浅 | #17703F | #FFFFFF | — | — | — | — |
| ayu-dark | Ayu Dark | 深 | #B3B1AD | #0A0E14 | — | — | — | — |
| ayu-light | Ayu Light | 浅 | #5C6166 | #FCFCFC | — | — | — | — |
| catppuccin-mocha | Catppuccin Mocha | 深 | #CDD6F4 | #1E1E2E | — | — | — | — |
| dracula | Dracula | 深 | #F8F8F2 | #282A36 | — | — | — | — |
| floating-card | Floating Card | 浅 | #24292E | #FFFFFF | #18181B | — | #E4E4E7 | — |
| glass-dark | Glass Dark | 深 | #F7F8FF | #0F0F11 | #F7F8FF | — | #BBC9ED | — |
| glass-light | Glass Light | 浅 | #303030 | #FDFDFE | #303030 | #565656 | #AD95E9 | #FAFAFF |
| gruvbox-dark | Gruvbox Dark | 深 | #EBDBB2 | #282828 | — | — | — | — |
| monokai-classic | Monokai Classic | 深 | #FDFFF1 | #272822 | #C0C1B5 | #8D8E82 | #57584F | #FDFFF1 |
| newsprint | Newsprint | 浅 | #333638 | #F4F4F1 | — | — | — | — |
| night | Night | 深 | #FFFFFF | #363B40 | — | — | — | — |
| nord | Nord | 深 | #F1F6FF | #2E3440 | #E5E9F0 | #2E3440 | #E5E9F0 | #2E3440 |
| one-dark | One Dark | 深 | #ABB2BF | #282C34 | — | — | — | — |
| one-light | One Light | 浅 | #2A2B33 | #F8F8F8 | — | — | — | — |
| owl | Owl | 深 | #DEDEDE | #2F2B2C | #DEDEDE | #2F2B2C | #DEDEDE | #2F2B2C |
| paper | Paper | 浅 | #1A1A1A | #FCFBF9 | — | — | — | — |
| pink | Pink | 浅 | #2A2422 | #F5F0F0 | #CC8595 | #F5F0F0 | #EDC4BE | #2A2422 |
| rose-pine | Rosé Pine | 深 | #E0DEF4 | #191724 | — | — | — | — |
| seafoam-pastel | Seafoam Pastel | 深 | #D4E7D4 | #243435 | #57647A | #323232 | #FFFFFF | #9E8B13 |
| solarized-dark | Solarized Dark | 深 | #839496 | #002B36 | — | — | — | — |
| solarized-light | Solarized Light | 浅 | #586E75 | #FDF6E3 | — | — | — | — |
| tokyo-night | Tokyo Night | 深 | #C0CAF5 | #1A1B26 | — | — | — | — |

## ANSI 16 色

每行 16 个色值，前 8 为常规色（0–7），后 8 为亮色（8–15），空格分隔。

| id | 0–7 | 8–15 |
| --- | --- | --- |
| light | #3B3B44 #C0392B #1E8449 #9A7B0A #2563EB #7C3AED #0E7C86 #6B7280 | #8A8A94 #E74C3C #27AE60 #C79A0B #4C8DFF #9B6BF5 #14A3AD #1F2937 |
| dark | #26262B #F0716B #57D364 #E3C463 #6CB0FF #C099FF #4CD4D4 #C6CDD9 | #515967 #FF8A84 #6FE87C #F2D67A #8AC3FF #D3B2FF #6FE3E3 #ECECEF |
| acrylic-dark | #161616 #E04C59 #3FBF3C #D5A32B #4C88FF #BE6BD1 #2FC1D3 #C5C5C5 | #767676 #FF8A94 #6CE86A #F9F1A5 #7FB0FF #E0A0EE #62E0EC #F2F2F2 |
| april-dark | #101513 #E06C75 #98C379 #E5C07B #61AFEF #B876B8 #5FB8A0 #8A9992 | #5C6B64 #EB8A91 #C5E86C #F0D499 #82C2F3 #D098D0 #85CDB6 #FFFFFF |
| april | #1A1F1C #B23B3B #5DA802 #B88A3A #3D87C8 #9B5AAB #3F9B85 #8CBAA5 | #3D4B44 #D04A3D #7CB342 #D89B47 #5AA3D6 #A67ABF #5BB8A0 #2A332E |
| ayu-dark | #01060E #EA6C73 #91B362 #F9AF4F #53BDFA #FAE994 #90E1C6 #C7C7C7 | #686868 #F07178 #C2D94C #FFB454 #59C2FF #FFEE99 #95E6CB #FFFFFF |
| ayu-light | #010101 #E7666A #80AB24 #EBA54D #4196DF #9870C3 #51B891 #C1C1C1 | #343434 #EE9295 #9FD32F #F0BC7B #6DAEE6 #B294D2 #75C7A8 #DBDBDB |
| catppuccin-mocha | #45475A #F38BA8 #A6E3A1 #F9E2AF #89B4FA #F5C2E7 #94E2D5 #BAC2DE | #585B70 #F38BA8 #A6E3A1 #F9E2AF #89B4FA #F5C2E7 #94E2D5 #A6ADC8 |
| dracula | #21222C #FF5555 #50FA7B #F1FA8C #BD93F9 #FF79C6 #8BE9FD #F8F8F2 | #6272A4 #FF6E6E #69FF94 #FFFFA5 #D6ACFF #FF92DF #A4FFFF #FFFFFF |
| floating-card | #24292E #D73A49 #28A745 #DBAB09 #0366D6 #5A32A3 #0598BC #D4D6D7 | #959DA5 #CB2431 #22863A #B08800 #005CC5 #5A32A3 #3192AA #D1D5DA |
| glass-dark | #252A35 #FF8A8A #A8D46F #E8C778 #8DB7FF #D1A3FF #7FD6C2 #E3E6F0 | #747B8E #FFB0A8 #C8EA90 #F2DA9A #B2CCFF #E0C2FF #A3E6D8 #FFFFFF |
| glass-light | #303030 #A31700 #0A7F3D #AF551D #006CD8 #583CAC #00798A #E5E5E5 | #8C8C8C #A31700 #0A7F3D #AF551D #006CD8 #583CAC #00798A #CDCDCD |
| gruvbox-dark | #282828 #CC241D #98971A #D79921 #458588 #B16286 #689D6A #A89984 | #928374 #FB4934 #B8BB26 #FABD2F #83A598 #D3869B #8EC07C #EBDBB2 |
| monokai-classic | #272822 #F92672 #A6E22E #E6DB74 #FD971F #AE81FF #66D9EF #FDFFF1 | #6E7066 #F92672 #A6E22E #E6DB74 #FD971F #AE81FF #66D9EF #FDFFF1 |
| newsprint | #262522 #A33A35 #5C7A3E #967927 #2F5F8A #904180 #3E7A78 #BFBAAE | #7A766B #C25852 #7A9A52 #D4A945 #4470A0 #BE79BB #739797 #DFDBD1 |
| night | #1F2226 #F07178 #C3E88D #FFCB6B #82AAFF #C792EA #89DDFF #BFC7D5 | #676E95 #FF8B92 #D2EE9F #FFD68A #9CBEFF #D5A8F0 #A5E5FF #FFFFFF |
| nord | #3B4252 #BF616A #A3BE8C #EBCB8B #81A1C1 #B48EAD #88C0D0 #E5E9F0 | #4C566A #BF616A #A3BE8C #EBCB8B #81A1C1 #B48EAD #8FBCBB #ECEFF4 |
| one-dark | #1E2127 #E06C75 #98C379 #D19A66 #61AFEF #C678DD #56B6C2 #ABB2BF | #5C6370 #E06C75 #98C379 #D19A66 #61AFEF #C678DD #56B6C2 #FFFFFF |
| one-light | #000000 #DE3D35 #3E953A #D2B67B #2F5AF3 #A00095 #3E953A #BBBBBB | #000000 #DE3D35 #3E953A #D2B67B #2F5AF3 #A00095 #3E953A #FFFFFF |
| owl | #302C2C #5A5A5A #989898 #CACACA #656565 #B1B1B1 #7F7F7F #DEDEDE | #5D595B #DA5B2C #989898 #CACACA #656565 #B1B1B1 #7F7F7F #FFFFFF |
| paper | #1A1A1A #A33A3A #2B5A38 #A85A20 #4A7A8A #4A3A6A #3A7A6A #C1BEB5 | #8C8A80 #C36A6A #6B9A78 #C88A50 #7A9AAA #8A7A9A #6ABAAA #EBEBE6 |
| pink | #2A2422 #B85951 #6B8442 #B8862E #4D72A0 #B16078 #4F8587 #9A938E | #6B6360 #D87169 #8AA254 #D5A445 #6B8FBE #CC8595 #6FA4A6 #1A1412 |
| rose-pine | #26233A #EB6F92 #31748F #F6C177 #9CCFD8 #C4A7E7 #EBBCBA #E0DEF4 | #6E6A86 #EB6F92 #31748F #F6C177 #9CCFD8 #C4A7E7 #EBBCBA #E0DEF4 |
| seafoam-pastel | #757575 #825D4D #728C62 #ADA16D #4D7B82 #8A7267 #729494 #E0E0E0 | #8A8A8A #CF937A #98D9AA #FAE79D #7AC3CF #D6B2A1 #ADE0E0 #E0E0E0 |
| solarized-dark | #073642 #DC322F #859900 #B58900 #268BD2 #D33682 #2AA198 #EEE8D5 | #002B36 #CB4B16 #586E75 #657B83 #839496 #6C71C4 #93A1A1 #FDF6E3 |
| solarized-light | #073642 #DC322F #859900 #B58900 #268BD2 #D33682 #2AA198 #EEE8D5 | #002B36 #CB4B16 #586E75 #657B83 #839496 #6C71C4 #93A1A1 #FDF6E3 |
| tokyo-night | #15161E #F7768E #9ECE6A #E0AF68 #7AA2F7 #BB9AF7 #7DCFFF #A9B1D6 | #414868 #FF899D #9FE044 #FABA4A #8DB0FF #C7A9FF #A4DAFF #C0CAF5 |
