# CodeBay-GO 设计系统提取笔记（工作草稿，src/ 不进入 project/）

## 任务与约束
- 用户(m00002): 用 claude-design-system 技能为 CodeBay-GO app 做全套设计系统，可 render 渲染后 1:1 复刻或看代码复刻，要求 1:1 一样。
- AGENTS.md: 回复/文档中文；任何改动后必须 make build（=go tool mygo build）；make test 全测试；make render 截图到 /tmp/codebay-go-*.png。
- 仓库: /Users/wu/VibeCodeProjects/CodeBay-GO, git 9b8ce7d branch feature/workspace-modes（有未提交改动，只读不改 app 代码）。
- mygo 框架 vendored: go.mod replace github.com/egoist/mygo => ./third_party/mygo（可读，在 checkout 内）。UI 为 Go 原生绘制(ui 包)，非 web；无 JS 组件库 → 组件预览走手写 1:1 复刻（用户明确要求），README 注明 hand-written from <path>。
- 系统根: designs/codebay-go-design-system/（新建，仓库内无已有 designs/）。

## 调色板 internal/app/theme.go:46-132（Light()/Dark()，hex 精确值）
字段: light / dark
Canvas #efefef / #0f0f0f; SettingsGround #efeff0 / #0d0d0f; SettingsSide #f5f5f7 / #1c1c1e; Surface #ffffff / #161616; Raised #f5f5f7 / #1e1e1e; Rail #f7f7f8 / #1c1c1f; Activity #efeff1 / #141416; SideFill #f4f4f5 / #161616; Chip #f2f2f2 / #232323; ChipHover #ededed→#EDEDEF / #2c2c2e; SidebarHoverFill rgba(0,0,0,.06) / rgba(255,255,255,.07); SidebarPressedFill rgba(0,0,0,.09) / rgba(255,255,255,.10); SelectedRow #e8eff6 / rgba(0,113,227,.25); Tile #ffffff / #48484b; OnInk #ffffff / #0d0d0f; CardShadow rgba(0,0,0,.04) / rgba(0,0,0,0); Ink #242424 / #ececec; Muted #777777 / #9a9a9a; Label #8e8e93 / #8e8e93; Faint #a0a0a0 / #8a8a90; Hairline rgba(0,0,0,.08) / rgba(255,255,255,.10); Separator #eaeaea / #2a2a2a; Edge rgba(0,0,0,.14) / rgba(255,255,255,.16); CardEdge rgba(0,0,0,.04) / rgba(255,255,255,.06); ProjectBorder #e2e2e2 / rgba(255,255,255,.08); FooterRule #f0f0f0 / #232323; Ring rgba(58,58,64,.55) / rgba(216,216,222,.55); Hover rgba(0,0,0,.05) / rgba(255,255,255,.06); Selection rgba(0,0,0,.07) / rgba(255,255,255,.09); Accent #3a3a40 / #d8d8de; Brand #2878c8 / #0071e3; Red #ff3b30 / #ff453a; Amber #d97757 / #f0a25c; Green #2f9e44 / #30d158; Purple #af52de / #bf5af2; Cyan #0e8a8a / #4cd4d4; Gold #d9a227 / #e5b544.
Theme() 映射(theme.go:229-261): Background=Canvas, Surface=Surface, SurfaceHover=ChipHover, SurfacePressed=Chip, Border=Separator, Text=Ink, TextMuted=Muted, Accent=Accent(中性强调，非品牌蓝), AccentHover=mix(Accent,Muted,.25), AccentPressed=mix(Accent,Muted,.45), AccentText=OnInk, Danger=Red, Warning=Amber, Success=Green, Selection=Selection, Focus=Ring, Inverse=Ink, InverseText=Surface, Scrollbar=Hairline, Radius=8, Spacing=4, FontSize=13。
onGround 派生(theme.go:138-196): Chip=mix(ground,Ink,.10), ChipHover=mix(.16); desk=亮ground混黑5%/暗ground混白10%; Hover/Selection=desk 按 hoverStep=14/selectionStep=23 向白或黑混 step/255; SidebarHover/Pressed=bitAlpha alpha=step/255*4（暗desk白overlay/亮desk黑overlay）。popoverPalette 用 Canvas 作 ground。
mixColor: uint8(from+(to-from)*amount+0.5)。

## 布局常量 internal/app/theme.go:264-314（DIP）
railWidth 264, activityRailWidth 68, lightsRowHeight 40, railRowLeading 22, railGutter 12, dockGutter 8, navRowHeight 36, sessionRowHeight 34, emptySessionRowHeight 22, sessionIndent 12, treeHInset 12, iconSlot 18, iconSize 16, iconTextGap 10, bottomBarHeight 32, bottomButtonSize 28, tabStripHeight 38, tabHeight 28, tabMinWidth 110, tabMaxWidth 190, dockWidth 304, readerListWidth 300, dockRowHeight 32, panelRadius 10, rowRadius 8, cardInset 8, cardGap 8, projectRowHeight 36, railSectionHeight 28, railSectionTop 14, railTopInset 2, navTopInset 1, railSectionBottom 0, cardRadius 14, toolButtonSize 28, topBarHeight 40, itemRadius 10, statusBarHeight 32, controlSize 24, showMoreRowHeight 30, searchRowHeight 32, sessionTileSize 22。

## Home 封面 internal/app/home_tokens.go（独立纸面调色板，非 chrome）
light: Window #efefef, Text #1a1a1a, Muted #6b6b6b, Border #e6e6e6, Chip #f2f2f2, Hover #f4f4f4, Card rgba(255,255,255,.82), CardBorder #e6e6e6, CardShadowNear rgba(0,0,0,.04), CardShadowFar rgba(0,0,0,.04), Mark #1a1a1a, MarkGlyph #ffffff, Path #555555, Placeholder #6b6b6b, ProjectBorder #e2e2e2, FooterRule #f0f0f0, SendIdleFill #e5e5e5, SendIdleGlyph #595959, SendFill #1a1a1a, SendGlyph #ffffff, SessionDot #4f6bed。
dark: Window #0f0f0f, Text #ececec, Muted #9a9a9a, Border #2a2a2a, Chip #232323, Hover #1e1e1e, Card rgba(30,30,30,.7), CardBorder #2a2a2a, CardShadowNear rgba(0,0,0,.30), CardShadowFar rgba(0,0,0,.24), Mark #1a1a1a, MarkGlyph #ffffff, Path #a8a8a8, Placeholder #8a8a8a, ProjectBorder rgba(255,255,255,.08), FooterRule #232323, SendIdleFill #2a2a2a, SendIdleGlyph #8a8a8a, SendFill #ececec, SendGlyph #161616, SessionDot #4f6bed。
尺寸: homeColumnGap 8, homeSideInset 32, homeTopInset 56, homeColumnWidth 680, homeMarkSize 56, homeMarkRadius 16, homeMarkGlyphSize 16, homeTitleSize 30, homeTitleSpacing -0.4, homeTitleGap 18, homePickerSize 16, homePathSize 12, homePickerGap 6, homeCardGap 28, homeCardRadius 18, homeCardPadY 14, homeCardPadR 14, homeCardPadB 12, homeCardPadL 16, homeChipHeight 28, homeChipRadius 8, homeChipFont 13, homeChipGap 6, homeInputFont 15, homeInputLineHeight 1.6, homeInputGap 8, homeSendSize 36, homeSendGlyph 16, homeControlSize 28, homeRecentTop 28, homeRecentHeadSize 12, homeRecentRow 44, homeRecentRadius 10, homeRecentDot 8, homeRecentTitle 14, homeRecentTime 12, homePickerPadY 2, homePickerPadX 6, homePickerRadius 6, homePickerIconGap 4, homePickerChevron 13, homePathPadY 2, homeCardBorder 1, homeCardShadowNearY 1, homeCardShadowNearBlur 2, homeCardShadowFarY 3, homeCardShadowFarBlur 10, homeInputMinLines 3, homeInputMaxLines 12, homeChipPadX 10, homeChipPadCompact 8, homeChipChevron 11, homeChipIcon 13, homeControlRadius 6, homeControlGlyph 14, homeNoteFont 11, homeAgentMarkSize 14, homeRecentLimit 5, homeRecentListGap 2, homeRecentHeadPad 2, homeRecentRowPad 10, homeRecentRowGap 10, homeFooterRule 1, homeFooterPadX 16, homeFooterGap 8, homeFooterFont 11。
文案: 标题 t("一张白纸，从哪儿下笔？","A clean slate. Where do we start?")；占位 t("描述任务，/ 调用命令，@ 引用文件","Describe a task, / for commands, @ for files")；继续上次/Continue。
水墨: assets/home/ink-light.jpg|ink-dark.jpg，裁切 side .22/top .10/bottom .34，2:1，feather .22×24步，veil 宽<900 起、range 240、light .55/dark .34，fade 200ms；homeMonoFont="monospace"。

## Rail internal/app/rail.go
- card 壳(rail.go:23): FillHeight Radius cardRadius(14) Border(1,CardEdge)。
- activityRail: 宽68 Activity底；lightsRow h40 DragWindow；toggle 行 h36 chromeButton("sidebar",32)；分隔 24×1 Separator pad4,0；modeButtons 每行 h48：indicator 4×20 r2 Brand(on)/透明 + 2px gap + 40×40 r12 按钮 + 6px 平衡；on plate=Surface(light)/#27272a(dark) ring rgba(0,0,0,.05)/rgba(255,255,255,.10)；icon 19 Muted/on Brand；badge Absolute top-2 right-2 h15 minw15(Git 16) pad0,4 r7.5 Brand(Git Amber) 字9 bold OnInk；底部 moon/sun+gear chromeButton 36，pad bottom12 gap8；右缘 1px Separator。
- drawer: 宽 railWidth Rail 底；railTopInset 2；projectSwitchRow h44 pad0,12 gap6：按钮 h32 pad0,8 gap8 r8 Hover=Hover；projectMark 20（IDEA 渐变）；名 13 bold Ink ellipsis；SSH 9 Faint；chevron-down 12 Faint；chromeButton("plus",28)；下 1px Separator。
- ideaProjectAvatars 9对(rail.go:341-351): [#e08855,#e9806f],[#b08b14,#bb7f19],[#a1a359,#87aa59],[#3b92b8,#6183ec],[#3574f0,#7a64f0],[#c84d8f,#a956cf],[#955ae0,#a84de0],[#24a394,#279ccd],[#5fad65,#3d968b]；LinearGradient angle135，radius=size*.25，字母=size*.55 bold #fff，fnv32a(project.ID)%9。
- railTitleRow h32 pad0,12 gap6：caption 11 bold Faint；pill h16 pad0,6 r8 bg=tint alpha.14 字10 tint；右侧 headerButton 22×22 r6 glyph14 Label色(on=Chip底/Ink字)。
- railSearchWell 行h32 pad0,12：well h28 padStart9 padEnd6 gap6 r8 Chip底(Hover ChipHover)；search icon14 Faint；TextInput font12 bg Chip border Chip；placeholder 12 Muted。
- agentHeader: caption "Agent 会话"/"Agent sessions"，pill "%d 运行中" Brand tint，pencil headerButton；search "搜索会话…"。
- sessionRow h34 padStart8 padEnd8 gap8 r10(itemRadius)：AgentMark 13 agentColor；title 12 Ink grow ellipsis；running: dot6 r3 Green + "运行中" 10.5 Brand；held: lock 11 Faint + "占用中" 10.5 Brand；trailing relative() 10 Faint；选中=SelectedRow，hover=Hover(running row 用 SidebarHoverFill)；gone/held 字=Faint。
- runningSessionRow 同 h34：13×13 容器内 dot6 Green。
- emptySessionRow h22 padStart10 字11 Faint "还没有会话记录"。
- showMoreRow h30 pad8 r10 字11 Brand "显示更多（还剩 %d 条）"，hover SidebarHoverFill pressed SidebarPressedFill。
- agentColor(rail.go:611): claudecode/claude #d97757, codex #10a37f, opencode #18181b(dark #e4e4e7), deepseek #4d6bfe, omp #f59e0b, pi #f09082, 其他 Muted。agentSoft=accent alpha .14(custom .16)。
- relative(): 刚刚/%d 分钟前/%d 小时前/%d 天前/1月2日。
- sessionsShown=12；scroll pad4,railGutter gap1。

## 字体 internal/app/fonts.go + third_party/mygo/ui/theme.go
- UI 字体: Theme.Font="" → system-ui（macOS SF Pro；darwin defaultFontSize 13，其他14）。无捆绑字体文件。
- 终端 designFamilies: JetBrains Mono, JetBrainsMono-Regular, SF Mono, SFMono-Regular, Menlo。
- glyphFallbacks: JetBrainsMonoNL Nerd Font Mono, JetBrainsMono Nerd Font Mono, Sarasa Term SC Nerd, FiraCode Nerd Font Mono, Hack Nerd Font Mono, Symbols Nerd Font Mono, Apple Symbols。
- 字号使用频次(internal/app): 11×142, 10×119, 12×77, 9×42, 10.5×32, 15×21, 13×14, 12.5×14, 11.5×12, 22×7, 9.5×5, 14×2, 18/17/16/13.5×1；home 标题30。Bold()×62。
- mygo LightTheme 基值(theme.go:106): bg #ffffff surface #f4f4f5 hover #e9e9ec pressed #dddde1 border #d9d9de text #18181b muted #71717a accent #2563eb … Radius6 Spacing4（被 Palette.Theme() 覆盖为 Radius8）。ScrollbarWidth 默认6。

## 终端主题 internal/app/terminal_palettes.go:19-47（27个，DO NOT EDIT 生成自 Swift）
完整值在源文件；order(:50): light,dark,acrylic-dark,april-dark,april,ayu-dark,ayu-light,catppuccin-mocha,dracula,floating-card,glass-dark,glass-light,gruvbox-dark,monokai-classic,newsprint,night,nord,one-dark,one-light,owl,paper,pink,rose-pine,seafoam-pastel,solarized-dark,solarized-light,tokyo-night。
CodeBay Light: fg #0a0a0a bg #fdfdfe ansi[3b3b44,c0392b,1e8449,9a7b0a,2563eb,7c3aed,0e7c86,6b7280,8a8a94,e74c3c,27ae60,c79a0b,4c8dff,9b6bf5,14a3ad,1f2937] cursor 0a0a0a cursorText fdfdfe sel bg d6e4fd sel fg 0a0a0a。
CodeBay Dark: fg #ececef bg #0f0f11 ansi[26262b,f0716b,57d364,e3c463,6cb0ff,c099ff,4cd4d4,c6cdd9,515967,ff8a84,6fe87c,f2d67a,8ac3ff,d3b2ff,6fe3e3,ececef] cursor ececef cursorText 0f0f11 sel bg 2c3a5c sel fg ececef。
settingsThemeCard(terminal_theme.go:71): card Grow1 pad6 gap5 r10 Chip底 border1 Hairline(hover ChipHover+1.5 Brand selected)；preview h32 r8 bg=主题bg pad7 gap5：cursor条3×12 r1 + name 10 bold fg + selected 14×14 r7 Brand check 8 OnInk；ansi 行 gap2 每格 Grow1 h7 r1.5。

## 资产清单
- internal/app/assets/uiicons/ 43个 SVG: alert,arrow-down,arrow-up-send,arrow-up,bell,check,chevron-down,chevron-left,chevron-right,chevron-up,chevrons-up-down,code,columns,cpu,ellipsis,file-plus,fold-all,folder-open,folder-plus,folder,gear,git-branch,list,lock,macwindow,moon,note,panels,pencil,pin,plus,refresh,rows,search,sidebar,sparkles,stack,sun,terminal,trash,wrap,wrench,x。
- agents/ 6: claudecode,codex,deepseek,omp,opencode,pi (.svg)。
- home/ ink-light.jpg ink-dark.jpg (376K)。
- menubaricon@2x.png (8K)；resources/icon.png (150749B app图标)。
- fileicons/ 1163个 SVG(6.1M) → 取代表子集+note（default_file/default_folder/default_folder_opened/file_type_go/markdown/json/text/image/folder_type_git/src 等）。
- 截图: make render 已完成(job bash-aa13793a56c84097 exit0)，74张 /tmp/codebay-go-*.png（1280×820@2x=2560×1640）：empty,dark,agent,agent-dark,agent-deepseek,agents,ai-settings,attachments,blame(-dark),branches,diff,editor-settings,editor-status,en-*(5),file-tree,find,floating*(8),folder-card(-away),git,git-branches,git-history,gutter-menu,hover(-dark,-long),image,link,lsp-*(7),mode-code,palette,preview(-large,-source),projects-settings,quit-dialog*(4),rail-inuse,reader-empty,reader-tab-scroll,reader-tabs(-dark),settings,tab(-dark),terminal-settings,usages(-dark),workbench。

## 已看截图要点(m00045-m00056)
三列: 活动栏68 | 抽屉264 | 主卡(r14,CardEdge) | 辅助dock304；主卡顶 tabStrip38：会话tab带agent图标，active=SelectedRow pill；右侧 list/plus/panel 图标；dock 顶 "辅助面板"+分段(工作树/终端/Git)+X；底部 statusBar32 左项目·路径 右分支；右下 toast 白卡红字+关闭按钮。Home: 水墨背景+56黑r16 mark "</>"+30px标题+项目picker+mono路径+composer白卡(r18,双shadow)+主工作区chip+占位+底行(+/Claude Code/sparkles/新建工作树/36圆send)。Agent视图: 右对齐用户消息+附件chip、"思考与工具 · 4 步"折叠、任务计划卡(✓/▶/○)、确认卡(红amber边框浅红底,"需要你的确认"+命令+mono块+允许一次/总是允许(蓝)/拒绝)、改动条"本轮改动 2 个文件 +60 −3"+查看改动、composer(给 Agent 发消息…+DeepSeek Chat/高/逐次确认 chips+18.4k/131.1k+等待你的确认+红stop)。终端tab: mono红错误+底栏"进程异常退出（代码 -1）"+重启会话/忽略/关闭标签。命令面板(dark): 居中卡 search输入+项目/命令分组行(名+右路径)。

## 技能关键规则（format/craft/cover 已读，原文在技能目录）
- 只写 <root>/project/；索引 design-system.json 最后写；upload 用 artifact.mjs；check 到 problems 0；open 前台跑（Harness 自动 comments --wait）。
- node 路径: "/Applications/DeepSeek Harness.app/Contents/Resources/runtime/primary-runtime/dependencies/node/bin/node"；脚本: /Users/wu/.dsh/profiles/desktop/node_modules/dsh-claude-design-system/skills/claude-design-system/scripts/artifact.mjs。
- tokens.json: color.themes[{id,name}] light first；color.tokens 平铺 list {name,value:{light,dark},usage}；值 hex 小写/rgba()；别名 "{other}"；禁 named color/var()/calc()。其他 family {tokens:[…]}≤60 token/family，≤12 families；type{fonts,families,groups≤12,styles≤80}；长度 px 数字；lineHeight 可无单位。shadow family box-shadow 字符串。
- preview.html 第1行 <!-- @dsCard group="…" height=N -->；完整小 HTML；预载 tokens.css/bundle.css；图片相对 ../../<path> 或 /_blob/<id>；无 iframe；无 CDN（React18 可列表加载，本系统不需要）。
- bundle.css 在 tokens.css 后加载；tokens.css 由页面生成（新系统无需手写，除非 clean-up）。
- Cover: components/Cover/preview.html 最后写，文件夹只放 preview.html；<!-- @dsCard height=288 -->；960×height 单布局；一个 inline SVG+两个文本元素；色块3-5全值+一个 pattern+名字≤120px 左下 ground 上 ink+tagline 13-14px muted；文字区≤440px，块在 x≥480（或顶带骨架）；fill/stroke/rx 绑 token class；双主题同文件；SVG 顶4行 derivation 注释。
- craft: README=品牌书祈使句点名 token；资产复制不近似；每 token/资产 usage note；对比度 4.5:1（24px+或 bold19px+ 3:1）每主题；源里不达标对保留原值并在 note 标明；组件 README 首句=summary，说明消费者提供什么；手写组件注明 hand-written from <path>。
- from-code: meta.source 记录 {"source":"github","repo","ref","package","paths","components","synced"}；README 一条 Not synced note；lastChange{by,at,via,note}。本仓库非 GitHub 远程确认？git remote 未查——用本地路径+ref 记录。
- 索引形状: {"v":3,"layout":"files","createdOnFiles":{"v":1,"at":now},"title","namespace","libraries":[],"sections":{},"groups":[…],"assetGroups":{G:{name,tile:"l",order:[],files:{}}},"blobs":{},"docs":{"readme":"project/README.md","sections":[]},"lastChange":{…}}。
- 上传记录: assetGroups.<G>.files.<key>={"name","blob","size","type"}；key=路径字节外字符 ~+hex；order 列名字。

## 计划（TASK AS OF THIS BLOCK）
1. ✅ 探索+render+读 theme/home/rail/fonts/terminal/mygo。
2. 待读: agentcomposer.go、agentview.go(确认卡/计划卡/消息)、app.go(tabStrip/statusBar/toast/chromeButton)、dock.go、settings_view.go、floating_view.go(capsule)、editor 相关(可选)。
3. tokens.json: color(chrome 36×2主题 + home 22×2 + agent 6 + idea 9对?→放 layout/其他 family 或 color) + terminal 默认2主题40 token；type(ui/mono families, groups: Display30/Title22/Heading15/Input15/Body13/Label12/Caption11/Small10.5/Micro10/Tiny9 + mono)；spacing(4单位+gaps)；radius(6/8/10/14/16/18)；layout family(结构尺寸≤60)；shadow(home 双阴影+card)。
4. 终端27主题全表 → terminal-themes.md section + TerminalThemes 预览卡(数据驱动)。
5. 资产组: Logos(icon.png,menubaricon)、Brand(ink×2)、Icons(43 uiicons)、Agent Marks(6)、File Icons(子集~24+note)、Screenshots(74张全部上传,1:1 记录)。
6. 组件卡(手写1:1, group 分组): ActivityRail, Rail, TabStrip, Home, AgentComposer, AgentCards(确认/计划/改动条), Dock, StatusBar, Controls(button/input/chip/switch), CommandPalette, SettingsThemeCard, Terminal, Toast, FloatingCapsule, Editor(简化精确行)。每卡 README+preview。
7. bundle.css: .cb 复刻样式用 var(--token)；双主题 data-theme。
8. Cover 最后；索引最后；check→open；make build；中文交付回复。

## 第二批提取（组件源码，全部精确值）

### 控件 internal/app/icons.go
- chromeButton(name,size): r8（size>=36→12）；on=Chip底+Ink字；hover=Hover；glyph=Muted，尺寸 size*0.52。iconButton=28(toolButtonSize)；toggleButton 同。
- addButton(label,height,fill): padStart10 padEnd12 r6 gap5 Surface底 border1 Separator hover Hover；plus 10 Muted；label 11 Ink。
- tintButton(icon,label,color,disabled): h22 pad0,8 gap5 r6 border1 Separator；icon 11 color；label 10 Ink；disabled→Faint；hover Hover。
- AgentMark(kind,size,color): 有 SVG 用 Image 原色（opencode currentColor 取 accent）；无→terminal glyph；再無→box r=size/4。

### Agent 常量 internal/app/agentview.go:29-37
agentColumnWidth 860, agentCardRadius 10, agentGap 14, agentChipH 24, agentChipRadius 7, agentChipFont 11.5, agentBodyFont 13, agentSmallFont 11.5。

### Agent composer internal/app/agentcomposer.go:17-102
- 外层 Column pad(6,16,12,16) gap6 居中；错误行 alert 12 Red + 字11 Red maxlines2。
- 输入卡: FillWidth MaxWidth860 pad(10,12) r12 gap8 border1 Hairline（拖拽→Brand），无填充。
- TextArea Lines(1,8) font13 占位"给 Agent 发消息，/ 调用命令…" PlaceholderColor Faint。
- 底行 gap6: attach 28×28 r8 plus15 Muted hover Hover；config chip h24 pad0,8 gap5 r7 Chip底 hover ChipHover：icon12 Muted + label11.5 Ink maxw150 + chevron-down10 Faint；permission 同(lock)；usage 10.5 Faint "18.4k / 131.1k"；statusChip h24 pad0,8 gap5 r7 Chip：dot6 r3 + 字10.5 Muted；stop 30×30 r15 Red底 白10×10 r2 方块；send 30×30 r15 Brand(空→Chip) arrow-up15 白(空→Faint)。
- status 色: running/starting Brand, needsInput Amber, ready Green, failed Red, 其他 Faint。
- 附件 chip h26 pad0,7 gap5 r7 Chip hover ChipHover：note12 Faint(图片 h18 r3) + name10.5 Muted maxw150 + close14×14 r7 x9 Faint。
- slash 菜单: Column gap2 pad4 r8 Raised底 border1 Hairline；row gap8 pad(4,6) r6 hover Hover；"/name"12 Ink + desc11 Faint；最多8条。

### Agent 视图 internal/app/agentview.go:78-835
- scroll pad(18,18,12,18)；列 maxw860 gap14。
- 过程组 Collapsible "思考与工具 · %d 步"/运行"正在思考与执行 · %d 步"；内容 pad(6,0,2,0) gap14；结论落地自动折叠。
- 空态 pad(24,0) gap6：AgentName 16 bold Ink；描述12.5 Muted；starting: 状态12 Faint + 骨架条 220/320/180×10 r5 Hover底 gap8 pad(12,0)。
- 用户消息: AlignSelf End MaxWidth560 gap6；字13 Ink selectable；附件右对齐 file chip。
- Agent 消息: markdown 平铺 Link=Brand font13；光标 7×15 r1 Brand 500ms 闪烁；hover 复制行 h14 "复制"9.5。
- 思考卡 Collapsible "深度思考 · 3.2s"/"思考中…"；正文12 Faint。
- 工具卡 Column gap2 pad(1,2)：row gap6 icon12 Faint + title11.5 Muted ellipsis + 状态（pending/in_progress 转符 ◐◓◑◒ 9.5 color；否则 dot5 r2.5）+ label9.5 Faint(完成/失败/运行中/等待) + duration9.5 Faint；"$ cmd" mono10.5 Faint；diff chip h20 pad0,6 gap4 r6 hover ChipHover: path10 Muted maxw180 + "+n"10 Green + "−n"10 Red；file chip h24 pad0,7 gap5 r7 Chip: note11 Faint + name10.5 Muted；输出 Collapsible mono10.5 Faint maxlines40。
- toolColor: completed Green, failed Red, pending/running/in_progress Amber, 其他 Faint。toolKindColor: edit Amber, execute Brand, read/search Cyan, delete Red, think Purple, 其他 Muted。toolIcon: read→note, edit→pencil, delete→trash, move→folder, execute→terminal, search→search, fetch→code, think→sparkles, switch_mode→gear, 其他 wrench。toolKindLabel: 读取/编辑/删除/移动/执行/搜索/抓取/思考。
- 计划卡（平铺）pad(4,0) gap7：头 row gap6 list13 Brand + "任务计划"12 bold Ink + "1/3"10.5 Faint；项 gap5 row gap7 mark12(✓Green/▸Brand/○Faint) + content12(in_progress→Ink 否则 Muted)。
- 错误卡 pad(9,11) r10 gap4 Raised底 border1 Red：alert13 Red + "出错"11.5 bold Red；正文12 Muted。
- 确认卡 pad(11,13) r10 gap8 bg=mix(Surface,Amber,.08) border1 Amber：lock13 Amber + "需要你的确认"11.5 bold Amber + kind10 Faint；title13 Ink；"$ cmd" mono11.5 Muted maxlines6；按钮 gap8 ui.Button font11，allow*→Brand底白字；"拒绝"普通。
- 改动条 pad(0,16) 居中：row maxw860 pad(6,10) gap8 Raised底 border1 Hairline r10：git-branch13 Muted + "本轮改动 %d 个文件"11.5 Muted + "+n"11.5 Green + "−n"11.5 Red + spacer + chip h24 pad0,8 r7 Chip "查看改动"11.5 Ink。
- agentDuration: <1000 "%dms" 否则 "%.1fs"；shortPath 取末2段。
- "↓ 回最新 (%d)" font11，scroll.MaxY-Y>=80 且 unread>0 时显示，pad(0,18,4,18) justify end。

### 终端 internal/app/terminal.go
- 终端面 pad(6,14,8,14)；退出横幅 h32 pad0,14 gap8 Raised底：字12 warn(code)(0→Muted 否则 Red) "进程异常退出（代码 %d）"/"进程已退出"；按钮11 重启会话/忽略/关闭标签。
- findBar h32 pad0,14 gap8：TextInput maxw320 占位"在终端里搜索"；状态11 Muted；按钮11 下一个/上一个/关闭。
- terminalFooter: 1px FooterRule + row h32 pad0,16 gap8：项目名11 Muted + "·"11 Faint + shorten(path)11 Muted + spacer + branch11 Muted。
- tabStrip: row h40 padStart12 padEnd12 gap6；横滚 tabs gap4；dragBand grow；list toggle28 / plus28 / refresh28(有会话时) / panels toggle28(on=!dockCollapsed)。
- tabItem: h28 minw110 maxw190 pad0,10 gap6 r10；active SelectedRow / hover Hover；attention dot6 r3 Amber 否则 AgentMark12；title12 Ink singleline；close16×16 r4 x11 Faint（active/hover 显示，否则 16×16 占位）。
- tabStatusColor: exited!=0 Red, needsAttention Amber, running Green。warn(p,code): 0→Muted 否则 Red。

### Dock internal/app/dock.go + workspace.go:585-612
- dockBody: Column pad(0,10,10,10) gap8；头 row h40 gap6 "辅助面板"10 bold Faint + faceTabs + spacer + x iconButton28；底 1px Separator + row h28 "辅助信息 · 不替代主导航"10 Faint。
- faceTabs gap2：button pad(2,7) h24 r6；on Chip底 Ink字 否则 Muted；icon12 + label11。faces: 0工作树stack 1项目文件folder 2Git git-branch 3终端terminal 6引用search 7提交note。
- dockHeader h32 gap6：title11 bold Ink + detail10 Faint。dockStatusLine 10 Muted/Red maxlines2。
- git 标记: A/? Green, D/! Red, M/R Amber；区 冲突/已暂存/变更/未跟踪；branchOf "⎇ "+branch。
- workbench 头: branch pill git-branch10 Muted + branch10 Muted；"读取中…"10 Faint；tintButton 抓取Cyan refresh / 拉取Green arrow-down / 推送Brand arrow-up；refresh iconButton28。
- dockSplit: RightToLeft，Split dockWidth(默认304 clamp)，dock 在右。

### 主布局 internal/app/workspace.go:617-640 + app.go:1759-1785
- window Row Fill bg=windowGround()；activityRail | drawer(!collapsed) | Row grow padStart8 padY8 padEnd8 → card(Row,terminalGround()) r14 border1 CardEdge grow → dockSplit(main)。
- toast(app.go:1773): Overlay justify end align end pad16；row maxw520 pad(10,14) r8 Raised底 border1 Edge gap8；字12 Red grow；ui.Button"关闭"。
- windowGround/terminalGround 在 internal/app/terminal_theme.go:115,176（待读）。

### 命令面板 internal/app/palette.go:19-27,535-696
- 常量: width680 fieldHeight52 listHeight344 emptyHeight52 rowHeight34 titleLimit110runes groupHeight30 radius12。
- backdrop rgba(0,0,0,.26) 居中；panel w680 r12 Surface底 border1 Edge shadow(0,18,48,0,rgba(0,0,0,.28))。
- field row h52 pad0,16 gap10：search15 Faint；TextInput border1 Surface(隐形) 占位"搜索会话、项目或命令"；clear x chromeButton22。
- results scroll pad6 gap1；组头 h30 padStart14 padEnd10 justify end 字12 Faint + 4px；row h34 pad0,10 gap8 r8 selected Selection/hover Hover；session dot6 r3 agentColor；title13 Ink；detail10 Faint maxw180。
- 空文案12 Faint pad(12,10)："输入以搜索会话和文件。"/"没有匹配的结果。"/"搜索中…"。

### 悬浮窗 internal/app/floating_view.go:39-263
- look: light glass rgba(255,255,255,.88) hairline rgba(255,255,255,.95) shadow rgba(20,20,30,.22)；dark glass rgba(28,28,30,.86) hairline rgba(255,255,255,.10) shadow rgba(0,0,0,.55)；dark tintFill=mix(glass,accent,.22) tintInk=mix(accent,white,.45)。
- light  tint 板: Claude #d97757→fill#fbeae3 ink#a8472a；DeepSeek #4d6bfe→#eaeeff/#2740b8；Codex #10a37f→#e8f5f0/#0a6b52；其他 fill=mix(white,accent,.12) ink=mix(accent,black,.35)。
- card Fill bg glass r=floatingCorner(待读 floating_geometry.go)；light border1 hairline。
- dragBar pad(8,0,2,0) 居中；把手36×4 r2 bg=mix(glass,Ink,.22)。
- header row pad(0,10,10,16) gap8：projectChip h28 pad(0,12,0,10) r14 Chip底 gap6 folder13 Ink + name13 bold Ink + git-branch12 dim + branch12 dim；topButton 30×30 r15(pin/collapse/close) on=tintFill hover=Hover glyph dim。
- capsule 内容 :387-485 待读。

### 设置 internal/app/settings_view.go:140-341
- 窗口 settingsWindowWidth×Height(待读) bg SettingsGround；nav w=settingsNavWidth padY40 padX10 gap2 bg SettingsSide；row h30 padStart9 padEnd10 r8 gap7 selected Selection底 Ink字 hover Hover；icon16 + title13。
- 页图标: general gear, agents cpu, terminal terminal, editor pencil, lsp stack, notifications bell, ai sparkles, projects folder, advanced wrench。
- 页 scroll padX=settingsPagePadding padY=settingsTopInset gap16；settingsGroup Surface底 r10；settingsValueMenu row padY3 padX6 r8 gap6 hover Hover label12.5 Ink + chevrons-up-down10 Muted；writeErr 11 Red。

### 待读清单
- internal/app/terminal_theme.go:115-200（windowGround/terminalGround）
- internal/app/floating_geometry.go（floatingCorner 等）+ floating_view.go:378-485（capsule）
- settings 常量（settingsWindowWidth/Height/NavWidth/PagePadding/TopInset）
- mygo ui.Button/Collapsible/TextInput/Switch 默认样式（third_party/mygo/ui/base.go,input.go,form.go 等）

## 第三批提取（收尾）
- windowGround()=palette.Canvas（terminal_theme.go:176）；terminalGround()=所选终端主题 Background，无主题→palette.Surface（:115）。groundPalette=palette.onGround(terminalGround)。
- floating_geometry.go: floatingWidth 380, floatingHeight 720, floatingCorner 30；capsule 60×36 r18, mark 20；dragSlop 4, dragBarHeight 14, composerHeight 92, statusHeight 24。
- capsule(floating_view.go:387-482): Row Fill 居中 r18 bg glass border1 hairline；reminderPulse→border1.5 Red + bg mix(glass,Red,.06)；reminderTint→border1.5 mix(tint,glass,.35)；hover→bg mix(glass,Ink,.06)；内容仅 AgentMark 20；FocusRing(false)；label=name·status。
- settings 常量(settings_view.go:13-17): 窗口720×640, navWidth 160, pagePadding 20, topInset 52。
- mygo 控件默认（Space=4, Radius=8, FontSize=13 由 Palette.Theme() 设定）:
  - ui.Button(widgets.go:152): pad(6,14) gap6 r8 bg Surface fg Ink border1 Separator；hover SurfaceHover(=ChipHover) pressed SurfacePressed(=Chip)；Primary: bg Accent fg OnInk 无边框。（注意 Theme.Accent=中性 #3a3a40/#d8d8de，非 Brand；app 里 allow 按钮显式改 Brand。）
  - ui.Switch(widgets.go:280): 36×20 r10；off=Border.Mix(Text,.15) on→Accent 渐变140ms；knob 白 inset2 d16 shadow(0,1,3,rgba(0,0,0,.25))。
  - ui.TextInput(textinput.go:15): pad(6,10) r8 bg Surface border1 Border(=Separator)，focus inputBorder；TextArea MinHeight 80。
  - ui.Collapsible(collapsible.go:85): 头 row pad(4,0) padStart2 padEnd8 r8 hover SurfaceHover；箭头16×16 旋转90°；label 主题字号13；内容 pad(4,0) padStart22 gap8。
- tokens 命名决定: color=Go 字段 kebab-case；home- 前缀（去掉与 chrome 完全同值的 home-window/home-footer-rule/home-project-border，shadow 移 shadow family）；agent- 前缀6色；共59。IDEA 渐变9对与 floating glass 配方放 section/预览数据，不进 tokens（超60上限）。终端27主题全表放 terminal-themes.md + TerminalThemes 预览。
