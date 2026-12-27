# 001 - `cmd/render` 并发执行引发 24GB 内存 OOM 与桌面卡死

- **日期**：2026-12-07
- **级别**：P0
- **领域标签**：`render-oom`, `ci-flaky`
- **涉及文件**：`cmd/render/`, `Makefile`

## 现象与影响

在自动化验证循环中，单次全量 `make render` 需要渲染 50+ 张 2560×1640 PNG（耗时 60–70 秒），当命令超时被转入后台后，下一轮验证继续启动新的 render 实例，多个实例并发吃满 CPU/内存/磁盘 IO，导致 24GB 内存机器被顶到 Jetsam 边缘、macOS WindowServer 合成 fence 超时，桌面卡死近两小时。

## 根因分析

1. `cmd/render` 本身不具备单实例互斥，外部循环在超时后误判失败并反复拉起新进程。
2. 全量渲染 50+ 高分帧在 OrbStack / DataGrip 等大内存常驻同时运行时极易耗尽物理内存，造成 `write()` 长时间 IO 饥饿。

## 错误模式 vs 正确修复

- **禁止**：日常改动验证时跑全量 `make render`；在后台并发启动多个 render 实例；超时后自动重试。
- **正确做法**：
  - 日常验证仅跑受影响定向单测 + `make build`。
  - 确需核对 UI 时只渲染受影响的帧：`make render ONLY=agent,history`。
  - 通过 `Makefile` 的 `/tmp/codebay-render.lock` 保证全局单实例，第二个实例直接退出，禁止绕锁。

## 防回归措施

- `Makefile` 已强制 `/tmp/codebay-render.lock` 互斥锁。
- `AGENTS.md` 已固化「渲染截图（硬性）」条款。
