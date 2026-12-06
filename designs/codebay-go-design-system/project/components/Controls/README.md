# Controls · 基础控件

CodeBay-GO 原生 UI 的基础控件合集：ui.Button、chromeButton、addButton、tintButton、Switch、TextInput/TextArea、Collapsible，全部按源码精确值手写复刻。

## 使用指南

消费者需要提供：

- 按钮文案（真实 app 文案如「取消」「创建」「新建工作树」「抓取/拉取/推送」）与点击回调；Primary 用于确认类动作（源码实例：branches.go 的「创建」「重命名」）。
- chromeButton 的图标名（uiicons）、尺寸（28/32/36，≥36 时圆角 12）与选中态；字形尺寸 = 尺寸 × 0.52。
- tintButton 的操作色（抓取 Cyan、拉取 Green、推送 Brand）；busy 时禁用：整行 opacity 0.5、图标转 Faint，文字仍 Ink。
- Switch 的布尔值；TextInput/TextArea 的值与占位文案；Collapsible 的标题（如「思考与工具 · 4 步」）与展开内容。

## 精确规格与源路径

- ui.Button：`third_party/mygo/ui/widgets.go:152-181`（styleButton）。Padding(6,14)、Gap6、Radius8、Surface 底、Ink 字、1px Separator 边；hover=ChipHover、pressed=Chip；字号 13（Theme.FontSize）。Primary：Accent 底、OnInk 字、无边框；hover=mix(Accent,Muted,.25)=light #49494e / dark #c9c9cd，pressed=mix(.45)=light #555559 / dark #bcbcbf（派生值，按 mygo mixColor 公式计算）。
- Disabled：`third_party/mygo/ui/paint.go:263-264`，opacity × 0.5。
- chromeButton：`internal/app/icons.go:132-160`；iconButton=28 见 :163。r8（≥36→r12），on=Chip 底 + Ink 字形，hover=Hover，字形 Muted、尺寸×0.52。
- addButton：`internal/app/icons.go:174-193`；h=参数、PaddingStart10/End12、r6、Gap5、Surface 底 + 1px Separator 边、hover Hover；plus 10 Muted + 字 11 Ink。真实调用 `internal/app/worktrees.go:48`「新建工作树」h24。
- tintButton：`internal/app/icons.go:197-216`；h22、Padding(0,8)、Gap5、r6、1px Separator 边；icon 11 操作色 + 字 10 Ink；disabled 时 icon→Faint。
- Switch：`third_party/mygo/ui/widgets.go:280-300`；36×20 r10；off=Border.Mix(Text,.15)=light #cccccc / dark #474747（派生值）；on=Accent；knob 白色 16×16 inset2、shadow 0 1px 3px rgba(0,0,0,.25)；动画 140ms。
- TextInput/TextArea：`third_party/mygo/ui/textinput.go:15-24`；Padding(6,10)、r8、Surface 底、1px Separator 边；TextArea MinHeight80。边框状态 `third_party/mygo/ui/form.go:301-310`：focus=Accent，hover=Border.Mix(Text,.25)=light #b9b9b9 / dark #5b5b5b（派生值）；占位默认 Muted，composer 的 TextArea 显式设 Faint（`internal/app/agentcomposer.go:33`，占位「给 Agent 发消息，/ 调用命令…」）。
- Collapsible：`third_party/mygo/ui/collapsible.go:78-133`；trigger Gap4、Padding(4,0)+Start2+End8、r8、hover ChipHover；箭头 16×16 stroke1.5 Muted，路径 M6 4l4 4-4 4（源码 MoveTo(cx-2,cy-4)→(cx+2,cy)→(cx-2,cy+4)，d=W/8），展开旋转 90°；label 13 Ink；panel Padding(4,0)+Start22、Gap8。

手写 1:1 复刻自上述路径，非自动同步。

## 对比度说明（保留源码原值）

以下颜色对低于 4.5:1，按源码保留：Muted #777777 / Surface #ffffff ≈ 4.48:1；Faint #a0a0a0 / Surface ≈ 2.61:1；Label #8e8e93 / Surface ≈ 3.26:1（均为 light 主题小字号文本）。
