# CodeBay Go — 项目规则

## 语言

- 回复、提交信息、文档：中文。
- 代码注释：英文；界面文案走 `t("中文", "English")`。

## 编译（硬性）

- **每次改动之后都要把 app 编译好**：执行 `make build`，确认 `build/<os>-<arch>/` 里的包是最新的。
- 只改文档、注释、测试也要跑一遍，确认能编译通过，不能以「只改了文案」为由跳过。
- 编译失败必须在回复里写明失败原因与报错，不得声称已改好。
- 用户会直接打开 app 验收，所以交付前的包必须包含最近一次改动。
- `make build` 就是 `go tool mygo build`：窗口与 daemon 已合并成同一个二进制（`--daemon` 分流），不再有 `make helper` 或随包资源。

## 验证

- **禁止全量单测**：`make test`、`go test ./...`、不带 `-run` 过滤的包级全量（尤其 `./internal/app/`，约 400 秒）都不允许日常跑——时间太久，且含存量 flake（`TestEnsureSSHMasterReusesLiveMaster` 全量必超时）。
- 只跑与改动相关的包/用例：如 `GOTOOLCHAIN=auto go test ./internal/channels/ -count=1`、`GOTOOLCHAIN=auto go test ./internal/app/ -run 'TestChannel|TestAgent' -count=1`（前缀按改动面选）。
- 确需全量时先征得用户同意，并加 `-skip TestEnsureSSHMasterReusesLiveMaster`。
- 改动后编译照「编译（硬性）」节执行。
- `make render` 无窗口渲染截图到 `/tmp/codebay-go-*.png`。**禁止全量跑它做日常验证**，见下节。

## 渲染截图（硬性）

- 全量 `make render` 一次渲染 50+ 张 2560×1640 PNG，约 60–70 秒，CPU/内存/磁盘同时吃满。2026-12-07 事故：验证循环里多个 render 并发（bash 超时被转后台后下一轮又起新实例），24GB 机器被顶到 Jetsam 边缘、WindowServer 合成 fence 超时，整个桌面卡死近两小时；卡在 write() 近两小时的实例是 IO 饥饿的受害者，`cmd/render` 自身没有重试逻辑，重复拉起来自会话侧循环。
- 日常验证只跑受影响单测 + `make build`，不跑 render，也不跑全量单测（见「验证」节）。
- 确需核对 UI 时只跑受影响的帧：`make render ONLY=agent,history` 或 `go run ./cmd/render -only agent,history`（名字 = `/tmp/codebay-go-<名字>.png` 的 `<名字>`）。
- 同一时刻只允许一个 render 实例：Makefile 已加 `/tmp/codebay-render.lock` 锁，第二个实例直接退出；不得绕锁、不得后台并发、失败一次就停、不自动重试。
- 跑任何 render 前先看内存余量：OrbStack、DataGrip 等大内存常驻在跑时最容易把 24GB 顶满。
