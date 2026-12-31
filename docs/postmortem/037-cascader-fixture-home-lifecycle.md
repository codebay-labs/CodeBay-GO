# 037 - 模型选择器测试后台 RPC 与临时目录清理竞态

- **日期**：2026-12-31
- **级别**：P2
- **领域标签**：`mygo-ui`、`ci-flaky`
- **涉及文件**：`internal/app/cascader_cover_test.go`、`internal/app/daemon_test_helper_test.go`

## 现象与影响

发布前全量核心测试中，`TestCascaderShowsSetupPromptInsteadOfSpinning/ready_without_models` 的界面断言通过，但 `TempDir RemoveAll cleanup` 偶发报告 `Library/Application Support` 非空。重新运行前不能跳过此用例。

## 根因分析

该组夹具创建 `App` 后未预绑定控制面，渲染可能触发后台 RPC，默认测试工厂在首次调用时按当前 `HOME` 懒初始化 daemon 及数据目录。因此后台首次调用可能与测试临时 HOME 清理重叠，或观察下一个测试的环境。

## 错误模式 vs 正确修复

```go
// Incorrect: render can trigger lazy daemon initialization on a worker.
state := homeTestApp(t)
tt := ui.NewTester(state.View, 1280, 820)

// Correct: bind the existing isolated daemon before rendering.
state := homeTestApp(t)
wireTestRPC(t, state)
tt := ui.NewTester(state.View, 1280, 820)
```

## 防回归措施

- 三个模型选择器设置提示子用例均在渲染前绑定自己的隔离测试 daemon，保留所有原界面断言。
- `TestCascaderShowsSetupPromptInsteadOfSpinning` 连续执行 30 次，并重新运行完整核心测试；后台调用不得依赖将要被切换的测试环境来初始化数据根。
