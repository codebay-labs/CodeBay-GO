终端地面（CodeBay Light / Dark）+ 等宽文本 + 32px 状态脚 + 进程异常退出横幅。

## 使用指南

消费者需要提供：
- **项目名 / 路径 / 分支**：footer 左「名 · 路径」（路径用 ~ 缩短），右分支。
- **进程状态**：running（无横幅）或 exited + 退出码。code≠0 → Red「进程异常退出（代码 %d）」；code=0 → Muted「进程已退出」（`terminal.go:812`）。
- **主题槽**：地面 bg / fg 与 ANSI 色取自所选主题（见 `project/terminal-themes.md`）。

精确值：
- **终端字体**：13px / 行高 1.2，mono family（JetBrains Mono 链 → `var(--font-mono)`）（`app.go:577-617`）。
- **地面**：浅 bg #FDFDFE / fg #0A0A0A；深 bg #0F0F11 / fg #ECECEF（`terminal_palettes.go:20-21`）。地面区 pad(6,14,8,14)。
- **退出横幅**：h32 pad(0,14) gap8，Raised 底；文案 12 grow；按钮「重启会话 / 忽略 / 关闭标签」FontSize 11（默认 Button：Surface 底 + Separator 边 + hover ChipHover）。
- **footer**：上 1px `--footer-rule` + Row h32 pad(0,16) gap8：名 11 Muted + 「·」11 Faint + 路径 11 Muted（ellipsis）+ Spacer + 分支 11 Muted。

## 源路径

- `internal/app/terminal.go:64`（地面）、`:78-96`（退出横幅）、`:147-170`（footer）、`:812`（退出文案）
- `internal/app/app.go:577-617`（terminalOptions 字体）
- `internal/app/terminal_palettes.go:20-21`（CodeBay Light / Dark 地面）

手写 1:1 复刻自 `internal/app/terminal.go`，非自动同步。

## 对比度

red #ff3b30 / raised #f5f5f7 ≈3.4:1，低于 4.5:1，按源码保留。faint #a0a0a0 / 白 ≈2.61:1、muted #777777 / 白 ≈4.48:1 同样低于标准，保留原值。
