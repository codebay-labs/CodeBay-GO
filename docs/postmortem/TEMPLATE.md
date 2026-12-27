# NNN - <简明故障标题>

- **日期**：YYYY-MM-DD
- **级别**：P0 / P1 / P2
- **领域标签**：`mygo-ui` / `channels-hub` / `acp-lifecycle` / `ssh-remote` / `ci-flaky` / `render-oom`
- **涉及文件**：`path/to/file.go`

## 现象与影响

描述用户或 CI 观测到的具体表现、复现条件和影响范围。

## 根因分析

说明触发链路、并发时序或状态机漏洞，必要时附关键状态流转。

## 错误模式 vs 正确修复

```go
// 错误模式（禁止再写）
...

// 正确做法
...
```

## 防回归措施

- 新增或扩展的定向单测名称（`Test...`）
- 是否需要写入 `AGENTS.md` / `CLAUDE.md` 硬约束或 CI 门禁
