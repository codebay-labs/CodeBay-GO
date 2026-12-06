# Agent 标识与特殊配方

## 六个 agent（internal/app/rail.go:611、assets/agents/）

| id | 名称 | 色 token | 浅/深 |
| --- | --- | --- | --- |
| claudecode | Claude Code | --agent-claude | #d97757 两主题 |
| codex | Codex | --agent-codex | #10a37f 两主题 |
| opencode | OpenCode | --agent-opencode | #18181b / #e4e4e7 |
| deepseek | DeepSeek Chat | --agent-deepseek | #4d6bfe 两主题 |
| omp | OMP | --agent-omp | #f59e0b 两主题 |
| pi | Pi | --agent-pi | #f09082 两主题 |

未知 agent 用 `--muted`。agentSoft = 标识色 alpha .14（自定义 .16），用于 pill/chip 底。

## IDEA 项目头像渐变（internal/app/rail.go:341-351）

无图标项目用字母块：LinearGradient 135°，radius=size×.25，字母=size×.55 bold #fff，fnv32a(project.ID)%9 选对：

1. #e08855 → #e9806f
2. #b08b14 → #bb7f19
3. #a1a359 → #87aa59
4. #3b92b8 → #6183ec
5. #3574f0 → #7a64f0
6. #c84d8f → #a956cf
7. #955ae0 → #a84de0
8. #24a394 → #279ccd
9. #5fad65 → #3d968b

## 悬浮窗 glass 与 tint（internal/app/floating_view.go:39-263）

- light：glass rgba(255,255,255,.88)，hairline rgba(255,255,255,.95)，shadow rgba(20,20,30,.22)。
- dark：glass rgba(28,28,30,.86)，hairline rgba(255,255,255,.10)，shadow rgba(0,0,0,.55)；tintFill=mix(glass,accent,.22)，tintInk=mix(accent,white,.45)。
- light tint 板：Claude #d97757→fill #fbeae3 / ink #a8472a；DeepSeek #4d6bfe→#eaeeff / #2740b8；Codex #10a37f→#e8f5f0 / #0a6b52；其他 fill=mix(white,accent,.12)、ink=mix(accent,black,.35)。
- 展开卡 r30；dragBar 把手 36×4 r2 bg=mix(glass,Ink,.22)；projectChip h28 r14 `--chip` 底；topButton 30×30 r15。
- 胶囊 60×36 r18：bg glass、border1 hairline；reminderPulse→border1.5 `--red` + bg mix(glass,Red,.06)；reminderTint→border1.5 mix(tint,glass,.35)；hover→bg mix(glass,Ink,.06)；内容仅 AgentMark 20。

这些配方值不进 tokens（color family 上限 60），以本节与 Floating 预览为准。
