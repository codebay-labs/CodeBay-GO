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

- `make test` 跑全部测试。
- `make render` 无窗口渲染截图到 `/tmp/codebay-go-*.png`，UI 改动用它核对。
