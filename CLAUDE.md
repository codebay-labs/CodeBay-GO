@AGENTS.md

## 改前必查 Postmortem

- 动 `internal/app`、`internal/channels`、`internal/acpservice`、`internal/remotessh`、`tools/dev/render` 前，先查 `docs/postmortem/INDEX.md` 阅读对应复盘；修复 P0/P1 竞态、崩溃或 CI flake 后必须补写复盘并更新索引。

## 文案与示例脱敏（硬性）

- 界面文案、Placeholder、提示说明、示例、代码注释、文档与渲染夹具中，严禁出现个人本地路径（如 `/Users/<用户名>`）、公司名、业务项目名或内部代号、私有主机名；所有示例统一使用通用中性占位名（如 `backend/api`、`frontend/web`、`my-app`、`dev-server`），改动文案或新增示例后扫描非测试源码确认无泄漏。

## CI 高发错误速查（与 AGENTS.md 同步）

- **主内容卡片背景单一真相源（见复盘 013）**：非编码页面（私聊、群聊、项目、Git、档案、定时任务等）以群聊为基准分左右两区：①左侧列表=`p.Drawer`、②右侧主内容=群聊消息区 `workspaceContentGround(p)`（亮 `mixColor(Canvas,Surface,.42)` / 暗 `Canvas`）；②内 header/正文/分栏/右侧 dock/footer 同属 `workspace-card-surface` 整体透明继承，仅由 `a.workspaceCardGround()` 在卡片根部响应式绘制。设置窗口导航用 ①（`SettingsSide=p.Drawer`）、内容根用 ②（`SettingsGround=workspaceContentGround(p)`）。编码工作区（`Code`/`Agent`）整体保留原样（终端/山水背景、编辑器、终端等不改不套群聊配色）。严禁子页面/分栏/dock/footer 各自硬编码 `Background(p.SideFill)` / `Background(p.Drawer)` / `Background(p.Surface)` / `Background(p.Canvas)` 作为整页/整栏底色（局部卡片、气泡、输入框等小组件除外）。
- **所有响应式子树内的 ScrollView 必须绑定持久化 ScrollState（见复盘 012）**：凡位于 `watchModel` / `watchUI` / `Dynamic` 内的 `ui.ScrollView()`，必须通过 `.TrackScroll(a.scrollState("<稳定key>"))` 绑定持久化 `*ui.ScrollState`（共享封装 `panelDialogList` / `panelFormScroll` 已强制要求传入 `*ui.ScrollState`）；严禁在视图构建里裸建无状态 `ui.ScrollView()` 或传递零值 `ui.ScrollState{}`。
- mygo beta.14 的全局 reactive/UI Context 栈非 goroutine-safe：后台回调（hub/SSH/LSP/补全等）一律走 `a.post` 回 UI 线程，禁止直接改视图字段、写 signal 或调 `ui.OnFrame`；有 UI 上下文的测试桩同样走 `state.post`，无 UI 纯逻辑测试的桩回调不要嵌套 post（同步 `a.post` 已持有 `stateMu`）。
- View 只构建一次：条件、循环、字段状态要 signal / `watchUI` / `refreshModel`，并用真实事件入口测试，不能只改普通字段后期待 `tt.Frame()` 重绘。
- Tester 测试用 `Tester.Click` 点窗口内菜单/弹层（不用 `ChooseMenuItem`）；`CloseMenu` 只关系统原生菜单，窗口内菜单要发 `Escape` 并断言消失；双击用 `ClickCount(p, 2)` 整手势，动画用 `Advance(duration)`；View 里不读剪贴板；测试不残留后台写 UI 的 goroutine，不只靠固定帧数，不依赖本机路径或外部 LSP/SSH。
- 响应式 key 只放可见内容，不放 `loaded/loading` 等后台扫描完成时翻转的临时标志；否则 `workspacePageKey` 变化会 remount 页面、清空滚动和焦点。
- 测试夹具先注入再调用会启动真实后台任务的入口（如 `openWorkbenchTab` 前赋 `state.workbench` 且 `loaded:true`），否则后台扫描回调会覆盖夹具导致随机失败；生产终止路径先由 `fail()` 置 `closed`/failed 再 `client.Close()`，禁止提前 `Close()` 让 `onExit` 抢先吞掉 failed 状态。
- 提交前：`GOTOOLCHAIN=auto go build ./...` + `go vet ./...` + 受影响定向测试（共享 UI 改动 `-count=3`）+ `make build`；修 CI/发版才跑 `CODEBAY_LANG=zh-Hans GOTOOLCHAIN=auto go test ./internal/... -skip TestEnsureSSHMasterReusesLiveMaster -count=1`。
