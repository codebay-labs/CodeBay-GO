# 把 DSH Web 嵌入 CodeBay：可行性调研与实现评估

> 调研对象：DSH 0.2.2-rc.1（`/Applications/DeepSeek Harness.app`，本机桌面 Web GUI 端口 64078）+ 本仓库 CodeBay-GO。
> 目标（用户原话）：把 dsh web 嵌入 CodeBay；**点击会话 → 跳转对应会话链接 → 只渲染中间会话区域，侧边栏不显示**；探索「写一个 DSH 插件，在 CodeBay 里打开」是否可行。
> 配套文档：
> - `docs/research/2026-11-10-dsh-side.md`（DSH 侧深链/鉴权/插件化精简 UI，350 行，含逐条证据）
> - `docs/research/2026-11-10-codebay-side.md`（CodeBay 侧 webview 落点，含实测截图与骨架）
>
> 状态标记：✅ 已验证（源码或实测）　🟡 推断（源码可推、未实机验证）　⬜ 待验证
>
> **2026-11-10 改版（已按拍板结论重写）**：用户选定「**自起专用 profile**」路线——类比现有 `dsh-tui`：CodeBay 自己管理一个 DSH profile，可单独启动，不附着用户桌面实例。
> 本轮已完成**本机全链路原型验证**：专用 profile 创建 → 启动 → stdout 取 token → 会话共享 → 手写客户端插件加载并执行 → `?embed=1&session=` 打开会话 + 侧栏折叠 → 两个 webview 并发渲染。
> 原方案 A（附着桌面实例 + 铸 cookie/端口探测）降级为备选（见 §4.1）；cookie 铸造与端口探测不再走主路径。
>
> **2026-11-10 16:05 更新**：嵌入页不再出现「预览版」字样（§12.8）——① 插件在 embed 模式隐藏新会话 hero 的 `previewBadge`；② `codebay` profile 预置 `ui-settings-general.welcomeNoticeVersion`，设置页的「预览版说明」欢迎弹窗不再弹（与 `desktop` profile 行为一致）。
>
> **2026-11-10 14:56 更新**：空白页新建会话也走嵌入视图（§12.7）——`session/create` + `session/prompt` 两个 RPC 由 CodeBay 的宿主发起，带 prompt 的 composer 启动不再起终端；裸新建会话（无 prompt）仍走终端（空白会话在 DSH 里只有「选择工作区」落地页）。
>
> **2026-11-10 11:20 更新（已落地 P1+P2）**：`internal/dshembed`（宿主管理 + 插件物化）与 `internal/app` 嵌入 tab 已实现并跑通真机；开关默认关闭=仍走 TUI。落地细节与验收记录见 §12。
>
> **2026-11-10 11:40 更新（第二轮反馈）**：嵌入页配色改为**跟随 CodeBay 亮/暗**（插件 `setTheme` + 宿主 `syncWebTheme`，不再看 DSH 自己的主题偏好）；「会话嵌入视图」开关从「通用」页移到 **Agents → DeepSeek 详情页**（per-agent 字段 `embeddedView`，旧顶层 `dshEmbeddedView` 作兼容回退）。见 §12.5。

---

## 0. 结论先行（TL;DR）

**可行，且已在本机跑通最小闭环。** 链路：CodeBay 自起一个专用 DSH profile（`dsh --profile codebay --port 0 --no-open`）→ 从 stdout 抓 `dsh web: <token URL>` → Go 侧走一次 303 拿 cookie → 每个会话 tab 一个 mygo webview 打开 `/?embed=1&session=<id>` → DSH 侧手写客户端插件读 query，折叠侧栏并 `openSession(id)`。

五条已验证（都可复现，附录 §11 有命令与截图）：

1. **专用 profile 可零网络创建**：`dsh codebay --from-default-profile web --dump-config` 生成 `~/.dsh/profiles/codebay/`（`package.json` + `cordis.yml` + `cordis.patch.yml` + `pnpm-workspace.yaml`），**不需要 pnpm、不需要 node_modules**（bundles 从 App 内解析）✅
2. **启动即拿到带 token 的 URL**：stdout 打印 `dsh web: http://127.0.0.1:<port>/?token=<base64url>`（`--no-open` 下同样打印；端口随机）✅
3. **与桌面 App 共享同一批会话**：同一 `DSH_HOME`，`POST /api/session/list` → 本机 439 条；CodeBay 左栏索引的会话 id 可直接用，无需映射 ✅
4. **手写客户端插件能被加载并执行**：profile 的 `dsh.profile.bundles` 加一个包名 + `node_modules/<pkg>` 符号链接即可，**不需要 pnpm/构建**；实测浏览器里 `apply()` 执行、`/plugins/??<pkg>/client.js` 返回 200 ✅
5. **嵌入效果达标**：`?embed=1&session=<id>` → 侧栏列宽 0、只渲染中间会话列（截图 `/tmp/codebay-embed-probe.png`），两个 webview 同时打开两个会话互不干扰 ✅
   - 唯一坑：`openSession` 在会话目录尚未加载时报 `sessions.retain: unknown session`，插件必须重试（实测 400 ms 间隔重试可稳定成功）✅

**推荐路线**：B —— CodeBay 内新增「DSH 会话」视图（mygo WebView）+ CodeBay 自管的专用 profile + DSH 侧一个客户端插件（`@codebay/dsh-embed`）。
**备选**：A（附着用户已运行的桌面实例，cookie 铸造/桥接文件）。**不建议**：用 RPC 自己重画聊天区。

**实现状态（2026-11-10 11:20）**：P1 + P2 已完成并构建进 `build/darwin-arm64/CodeBay Go.app`（41.9 MB）。开关：设置 → 通用 → **DSH 会话嵌入视图**（默认关闭，关闭时左栏点会话仍走现有 TUI 终端 tab）。打开后点左栏任意 DSH 会话 → 中间区域只剩会话列（无侧栏、无 rail、无右栏），截图 `/tmp/codebay-embed-live.png`；`make test` 全绿、`make render` 正常。

---

## 1. 需求 → 技术点映射

| # | 需求 | 结论 | 依赖 |
|---|---|---|---|
| R1 | 点击 CodeBay 左栏会话 → 打开该会话 | 可做：`uiWorkspace.openSession(sessionId)`（DSH 客户端服务，实测成功） | 嵌入插件 |
| R2 | 「跳转对应会话链接」 | 需自造：`?embed=1&session=<id>` + 插件消费；`history.replaceState` 让页内切换后 URL 语义一致 | 嵌入插件 |
| R3 | 只渲染中间会话区，侧栏不显示 | 可做：`ctx.layout.toggleSidebar()`（macOS 折叠列宽 0，实测 `gridTemplateColumns: 0px 756px 0px`）+ 条件 CSS 兜底 | 嵌入插件 + 宿主 ContentRules |
| R4 | 「写 DSH 插件，在 CodeBay 里打开」 | 可行且是本方案的干净路径；插件随 CodeBay 安装进**自管 profile**，不碰用户的 desktop profile | — |
| R5 | 会话内容真实（正在跑的 agent 实时输出） | 由 CodeBay 自管的 host 提供；同一会话若同时在桌面 App/TUI 里写，会撞会话写锁（§2.4，已知限制） | B 路线宿主 |

---

## 2. DSH 侧事实（可实现的地基）

### 2.1 无深链：为什么必须自己造

| 可能形态 | 实测 | 证据 |
|---|---|---|
| OS 协议（`dsh://`） | 无。`lib/main.js` 无 `setAsDefaultProtocolClient` / `open-url` / `second-instance` | ✅ 全文件 grep |
| 前端路由 | 无。`assets/index-*.js` + `vendor-*.js`：`pushState`/`replaceState` = 0 次；全部 332 个包 `lib/client.js` 同样 0 命中 | ✅ grep |
| 服务端 SPA 兜底 | 无。`dsh-host-frontend-static/lib/index.js:68` 起只把 pathname 当静态文件；`/foo` → 404 | ✅ 源码 |
| 会话选择持久化 | `dsh-client-ui-workspace/lib/client.js:1370` `createSnapshotStore({}, {persist:{name:"dsh.sessions.current"}})`，:1614 `restoreSelection` 仅在无 mainView 时执行 | ✅ 源码 + live leveldb 有 `{"sessionId":"..."}` 样本 |

**结论**：任何外部入口（浏览器、CodeBay webview）只能靠「query 参数 + 页面内客户端逻辑」指定会话。本方案正是在 `?embed=1&session=<id>` 上做产品化。

**补充（已核源码 + 实测）**：
- `uiWorkspace.openSession(id)` → `Object`/`String` 分支 → `sessions.retain(id, {source:"mainView"})` → `manager.resolveTarget(id)` + `manager.get(id).open()`（`dsh-api-session-controller/lib/client.js:3858-3870`）→ **不依赖会话列表分页**；`replaceMain` 还会 `selection.set({sessionId})`（写 localStorage）并 `ctx.layout.selectPanel(null)`（关掉全局面板、露出会话）✅
- ⚠️ 实测陷阱：会话目录是**异步加载**的，插件在 `apply()` 里立刻 `openSession` 会抛 `sessions.retain: unknown session <id>`；改成 400 ms 间隔重试（最多 ~16 s）后稳定成功 ✅
- `restoreSelection` 只在 `saved.sessionId` 已存在于客户端 `sessions.byId` 时才 `replaceMain`（`:1614-1630`）→ 预置 localStorage 的 spike 路径只能打开"已存在"的会话，且同一 origin 多客户端会互相覆盖（见 §5.6）。

### 2.2 鉴权模型（已实测）

- token 参数名 `token`、cookie 前缀 `dsh-auth-`、名 = 前缀 + base64url(sha256(authority))（`dsh-client-connection/lib/index.js:276-277, :335`）
- cookie 值 = `v1.<base64url(payload)>.<base64url(HMAC-SHA256(secret, body))>`，payload `{version:1, authority, issuedAt, expiresAt}`（同文件 `:354-366`）
- secret：32 B base64url，持久化在 credential `client-connection/browser-session` → 落盘 `~/.dsh/.credentials.yaml`（600 权限）
- 入口：`GET /?token=` → 303 `location: "./"` + `Set-Cookie: HttpOnly; SameSite=Strict; Max-Age=…`（默认 30 天，`:458-497, :1017`）；**303 会丢弃 query**
- 未认证响应固定为 401 文本 `dsh web authentication required; reopen the URL printed by dsh web.`（`:576`）
- 实测（本轮）：`dsh web: <token URL>` → 303 → `Set-Cookie: dsh-auth-…=v1.…; Max-Age=2592000; Path=/; HttpOnly; SameSite=Strict`；带 cookie `POST /api/session/list` → **200 / 337264 B / 439 条** ✅
- 安全债：cookie 泄漏等于把「本机 DSH owner 权限」给出去（30 天）。只放进 CodeBay 私有的 webview 分区，不落日志。

**取鉴权路径对比（B 路线取第 1 条）**

| | ① 自起 `dsh web` 抓 stdout（B，主路径） | ② 附着已运行实例 + 离线铸 cookie（A） | ③ 附着 + Host 插件写桥接文件（A 升级） |
|---|---|---|---|
| 需要的 DSH 改动 | 无 | 无 | 一个 Host 插件 |
| 稳定性 | 高（官方打印路径） | 中（依赖未公开凭据格式，升级可能变） | 高（公开方法 `connection.authenticatedUrl()`） |
| 端口/URL 发现 | 无需（stdout 里） | 需探测 | 桥接文件里 |
| 与桌面端共存 | 双宿主，同一会话双写会撞锁（§2.4） | 同宿主，无冲突 | 同宿主，无冲突 |
| 是否新增进程 | 是（CodeBay 管理） | 否 | 否 |

### 2.3 会话 ID 对齐（join key 已验证）

- `POST /api/session/list`（body `{"type":"client-request","rpcId",...,"payload":{"args":{"_request":{}}}}`）→ 本机 **439 条**，字段含 `sessionId/updatedAt/cwd/parentSessionId/running/blank/projections.values.title/...` ✅
- 本机 439 条里 **222 条 id 带 `session-` 前缀**（如 `session-59bff9ce-6192-4871-b247-26bcb5ede529`），其余是裸 uuid ✅
- 与磁盘 `~/.dsh/sessions/<slug>/<id>/` 目录名逐一对应（两种命名时代混合）✅ → **CodeBay `agentadapters/deepseek.go` 索引到的 `session.ID`（目录名）可直接当 DSH 的 sessionId 用**，不需要任何映射表。
- 专用 profile 与桌面 App 的 session 列表**完全一致**（同一 DSH_HOME 的全局 session 存储）✅

### 2.4 多客户端与写属主（B 路线的已知限制）

- 浏览器连接：`HostConnectionService.browserPeer` 是所有 cookie 认证浏览器共享的单个 owner Peer（`dsh-client-connection/lib/index.js:696-714, :742-751`），**没有单连接限制**（409 只针对 v2 API peer，`:756-776`）✅ → 同一 host 上多个 webview 可并存（实测两个 webview 同时渲染两个会话 ✅）。
- 会话写所有权是**跨进程内核锁**：`session.lock` 上的 POSIX `flock(2)`（Windows 内核信号量），从 write handle 打开持有到关闭，争用抛 `SessionAlreadyOwnedError`；注释明确「Readers never touch the lock」（`dsh-session-persistence-jsonl/lib/index.js:617-760`）✅
- **B 路线推论**：
  - **只读浏览永远安全**：嵌入视图打开一个正被桌面 App/TUI 写的会话，不会报错（不碰锁）——实测同时开着同一会话可正常渲染 ✅
  - **同一会话双写会失败**：在 CodeBay 嵌入视图里发消息时若桌面 App 正持有写锁，host 侧报 `SessionAlreadyOwnedError` → 卡片错误提示 + 文档说明即可（与"同一会话在桌面 App 和 `dsh-tui` 终端里同时操作"的现状语义一致）。
  - CodeBay 自己的 host 之间不会冲突（只有一个 host）。

### 2.5 精简 UI：两个支点 + DOM 钩子

| 能力 | API | 证据 |
|---|---|---|
| 打开指定会话 | `ctx.get("uiWorkspace").openSession(idOrTarget)` → `replaceMain` → `sessions.retain(id,{source:"mainView"})` | `dsh-client-ui-workspace/lib/client.js:1361, :1473-1475, :1661, :1671` ✅ 实测成功 |
| 收侧栏 | `ctx.layout.toggleSidebar()`（viewport<1024 走 narrowExpanded，否则 280↔0）；`ctx.layout.panels.setSidebar(px)` 只能 264-420 | `dsh-client-ui-layout/lib/client.js:450-505, :506` ✅ 实测 `sidebarCollapsed` 生效、中栏列宽撑满 |
| 折叠宽度 | `collapsedWidth = drawer || darwin || windowsTitlebar ? 0 : 56` → **macOS 折叠后侧栏列宽 0**；实测 `gridTemplateColumns: "0px 756px 0px"` | 同文件 `:267` ✅ |
| 稳定 DOM 钩子 | `data-sidebar-collapsed / data-sidebar-drawer / data-rightbar-collapsed / data-rightbar-fullscreen / data-shell-bottom / data-sidebar-mask / data-platform`；CSS Module 类名带 hash，跨构建会变 | 同文件 + 实测 DOM 证据见 `2026-11-10-dsh-side.md` §6.1 ✅ |
| 列宽覆盖 | 列宽在内联 `gridTemplateColumns` 上，兜底 CSS 必须 `!important` | `:352` ✅ 实测 |

⚠️ 隐藏侧栏后，DSH 自己的「会话列表 / 新建会话 / 搜索」入口一起消失。CodeBay 左栏本身就承担会话列表 ✅，但**新建会话**需要补入口（见 §7 缺口清单）。

### 2.6 端口 / 鉴权发现（B 路线：stdout 即发现）

- 桌面宿主由 Electron 以固定参数拉起：`["--no-open","--host","127.0.0.1","--port","0"]`（`dsh-desktop-host/lib/index.js` main()）→ 端口每次由 OS 分配。**B 路线不复用它**：CodeBay 自己 spawn 一个 profile 宿主。
- 启动命令（实测）：`dsh --profile <name> --port 0 --no-open`
  - stdout 打印：`dsh web: http://127.0.0.1:<port>/?token=<base64url>`（`dsh-web-app/lib/index.js:162`，`printUrl` 默认开）
  - 另有一行无害噪音：`[.. codesign_util.cc:79] task_name_for_pid: (os/kern) failure (5)`
  - 解析正则建议：`^dsh web: (http://127\.0\.0\.1:(\d+)/\?token=[A-Za-z0-9_-]+)\s*$`
- 拿 cookie（Go 侧，官方路径）：
  1. `http.Client` 带 `cookiejar`、`CheckRedirect` 允许跟随 → `GET <token URL>`
  2. host 返回 303 `./` 并 `Set-Cookie` → jar 里拿到 `dsh-auth-<hash>=v1.<...>`（authority = `127.0.0.1:<port>`）
  3. 把 cookie 注入 webview：`mygo.Session.Cookies.Set(&http.Cookie{Name, Value, Path:"/"})`（或 `PageOptions.Session` 自带的 Cookie 模块）
- 生命周期：端口每次启动随机 → **cookie 与 authority 绑定，宿主重启即失效**，必须重新走一次 token→cookie；webview 侧收到错误卡时重新注入并 reload。
- 兜底（宿主不可用时）：`DSH_WEB_URL` 环境变量（不含 token，仅 app root URL，只在 DSH 派生的 shell 里有）→ 仅作提示，不参与鉴权。

### 2.7 插件机制与安装位置

- 客户端插件 = 普通 npm 包 + `dsh.client` 字段；`dsh-client-modules/lib/index.js` 扫描 host Loader entries 合成 `window.__DSH_BOOT__` 入口图，经 `webServer.register({kind:"prefix", path:"/plugins"})` 提供 `/plugins/??<pkg>/client.js&rev=<hash>` 组合资源（`:82-99, :236, :263, :620-627`）✅
- 本机 live 证据：桌面桌面 boot 图 84 entries、新 profile 74 entries，第三方包（`billion-context`、`@michengai/dsh-skills-manager`、`dsh-mnemon`×5、本轮手工 probe 插件）都在图里 ✅ → 不存在"只有官方包能进图"的限制。
- 手写 `client.js` 无需构建：首行 `window.__ModuleLoader__.load({id, factory:(require)=>{...}})`；`factory` 返回 `{apply(ctx), inject[], name?}`。官方 `@wenaixi/dsh-ponytail` 就是这么写的 ✅
- **安装进自管 profile 的三种方式（实测第 1 种可用）**：
  1. profile `package.json` 的 `dsh.profile.bundles` 增加包名 + `node_modules/<scope>/<pkg>` 指向插件目录的符号链接 —— **零 pnpm、零网络、零构建** ✅
  2. `dsh plugin --profile <name> add <dir>`（转发 pnpm；需要 pnpm 且会要求网络/锁文件）🟡 未测
  3. App 内 `plugin_manager install_bundle`（只对 desktop profile 有意义）✅ 机制确认
- **安装位置约束**：`desktop` profile 由 Electron 独占，CLI 明确拒绝（`dsh plugin --profile desktop add` 不行）→ B 路线**不需要动它**；CodeBay 只用自管 profile（默认名 `codebay`）。
- Host 半边（可选，v1.5）：`ctx.connection.authenticatedUrl(ctx.webServer.getOrigin())` 是公开方法（`dsh-client-connection/lib/index.js:812`），可写桥接文件；B 路线首版用不到（stdout 已足够）。

---

## 3. CodeBay 侧事实

### 3.1 已有能力（mygo WebView，都是现成的）✅

| 能力 | 签名/位置 |
|---|---|
| 创建 webview | `(*mygo.Window).NewWebView(opts mygo.WebViewOptions) (*mygo.WebView, error)`（`third_party/mygo/webview.go:34, :62`）；窗口必须 `WindowOptions.Content`（原生 UI），页面活在独立 Window/Page，`page per tab` |
| document-start 注入 | `mygo.PageOptions.PreloadScript string`（`third_party/mygo/page.go:296-299`）——先于页面自身脚本、`window.mygo` 之后执行 |
| 运行期执行 JS | `(*mygo.Page).Eval(code string) (any, error)` / `EvalContext`（`third_party/mygo/window.go:1521, :1526`） |
| 导航 | `(*mygo.Page).LoadURL(rawURL string) error`（`window.go:1273`） |
| cookie 读写 | `mygo.CookiesModule{List,Set,Delete,Clear}`（`third_party/mygo/cookies.go:116-231`）；`mygo.Session` 是独立数据分区（`session.go`，可 `NewSession("name")` 持久化） |
| 放进原生 UI | `func WebView(c *Context, v NativeWebView) Element`（`third_party/mygo/ui/api_gen.go:2701`；`ui.NativeWebView`）；`ui.WebView(c, v).Grow(1)`（`ui/webview.go:20-38` 注释即用法）：在窗口内容里打洞显示，按 Radius 圆角、被 clip 裁切、上层 popover/菜单可盖在上面，隐藏时保活 |
| 首帧 CSS 裁剪 | `mygo.CompileContentRules(id, rules) (*ContentRules, error)`（`content_rules.go:81`）+ `PageOptions.ContentRules`（`page.go:366-368`）→ `css-display-none` 首帧即生效，**比 PreloadScript 注入 CSS 更早、不闪** ✅（scout 实测 `sidebarDisplay:"none", sidebarWidth:0`） |
| 页面事件 | `OnWillNavigate/OnDidNavigate/OnDidFinishLoad/OnDidFailLoad/OnPageTitleUpdated/OnDOMReady/OnRenderProcessGone`（`window.go:1746-1780`）✅ |
| window.open 控制 | `(*Page).SetWindowOpenHandler(fn func(WindowOpenRequest) *WindowOptions)`（`window.go:1575`；默认 http(s) 交系统浏览器）✅ |
| 其他 | `(*Page).FindInPage`（`find.go:36`）、`(*WebView).CapturePage() []byte`（`webview.go:149`，`Window.CapturePage` 不含网页）、`(*WebView).Focus()`（`webview.go:134`） |
| 可用性 | `mygo.WebViewAvailable() bool`（`third_party/mygo/modules.go:911`；web 后端恒 false） |

> **cookie 分区的重要副作用**：`PageOptions.Session = mygo.NewSession("dsh")` 是**持久**分区。① cookie 只需注入一次（30 天有效，但端口变了就失效）；② 分区独立于用户桌面 App 的 localStorage。
> ⚠️ **每个 tab 必须用不同 Session**：同一 Session 下多个 webview 共享 localStorage，`dsh.sessions.current` 会串话（实测两个 Chrome tab 会恢复成同一个会话）。见 §5.6。

### 3.2 落点（CodeBay 里放哪）

- 根视图：`internal/app/app.go:1342 func (a *App) View(c *ui.Context)`；中间区域是一条分支：`readingActive()` → 阅读布局 / 否则 `a.card(...)` 里 `a.terminalView(c)`（`internal/app/terminal.go:34`）。
- Tab 模型：`internal/app/session.go:19 type Tab struct`（`ID/ProjectID/WorkspacePath/AgentKind/AgentName/SessionID/Title/…` + 私有 `term *terminal.Terminal`）；`runs *Sessions` 管理。
- 现状链路：左栏会话行 `internal/app/rail.go:276-281` → `App.openSession`（`internal/app/app.go:963`）→ `runningTabForSession` 去重 → `launch.Resume` + `startTab` → **DSH 会话现在是以 TUI 形式跑在终端 tab 里**（`internal/launch/agent.go:50, :125-135`，resume 靠环境变量 `DSH_SESSION_ID` 传 id）。
- 现成可抄的样板：本仓库**没有任何** `NewWebView`/`ui.WebView` 用法（grep 0 命中），最接近的是 `third_party/mygo/ui/webview_test.go:38-66`（`ui.Column(...).Children(){ ui.WebView(c,v).Grow(1) }`）。
- **详细落点与代码骨架见 `docs/research/2026-11-10-codebay-side.md`**（含 30 行 `ensureWebView`/`webTabView` 骨架、逐条 API 签名表、验证截图）。

改法（scout 核实后收敛为「3 个既有文件 + 1 个新文件，约 150-220 行，1-1.5 人日跑通」，**不需要改 mygo fork**）：

| 文件 | 改动 | 行数 |
|---|---|---|
| `internal/app/session.go` | `Tab` 加 `Kind TabKind` + `URL/webView/webLoading/webTitle/webErr`；`IsWeb()`；照 `AddBlank`（`session.go:190`）加 `Sessions.OpenWeb`（**不能复用 `Sessions.Open`，它会起终端+daemon**）；Close 路径加 `webView.Destroy()`（`session.go:295-330` 现有 `term.Close()` 旁） | 35-45 |
| `internal/app/terminal.go` | `terminalView`（:34）tabStrip 之后、`Term()==nil` 空状态**之前**插 `if tab != nil && tab.IsWeb() { a.webTabView(c, tab); return }`；tabItem 图标 | 10-15 |
| `internal/app/app.go` | **两处必改**：`dropBlankTabs`（:526-532）与 `ensureBlankTab`（:507-522）加 `!tab.IsWeb()`——否则新开/清理空白 tab 时会把 web tab 当空白页直接关掉（最坑） | 5-10 |
| `internal/app/webtab.go`（新） | `ensureWebView`（不建就建 + 事件回调 + `SetWindowOpenHandler`）、`webTabView`（地址/错误卡 + `ui.WebView`）、降级 | 90-130 |

第一版**不做** `internal/tabs/store.go` 持久化（`tabs.json` 与 Swift 客户端共享 JSON，避免未知字段兼容风险）🟡。
**保活红利**：`PlaceWebViews` 每帧把不在列表里的 view `setHidden:1`，且视图若持键盘会自动把键盘交还 surface（`third_party/mygo/internal/darwin/webview.go:63-120`）⇒ 「每个 tab 一个 webview、每帧只渲染 active、切回 `Focus()`」即可保留滚动位置与输入内容，切 tab 1 帧完成、无 reload。

### 3.3 headless 渲染约束（会影响 `make render`）✅ 已实测

`cmd/render/main.go` 无窗口渲染（`app.New()` → `Reload()` → `ui.Render(...)`），`a.win == nil`。已由 scout 用独立 demo 实测三条行为：

| 场景 | 结果 | 证据 |
|---|---|---|
| `NewWebView` 在无 `Content` 的窗口 | 返回 `errNoContent`（**不是 panic**） | `third_party/mygo/webview.go:57, :67-69` |
| `NewWebView` 在窗口销毁/未挂原生（`w.native == nil || w.conn == nil`） | 返回 `nil, errDestroyed`（"mygo: window has been destroyed"） | `webview.go:62-84`、`window.go:1504` |
| 真窗口存在但 `ui.Render` 无头渲染 | headless host 的 webview 恒为 nil → 不放置、不报错；元素仍挖洞 → PNG 该区域 `rgba=(0,0,0,0)` | `ui/headless.go:205-208`、`ui/paint.go:305`；实测 `/tmp/codebay-webview-headless-hole.png` |

⇒ **`make render` 不会炸**，前提是两行 guard：创建前 `if a.win == nil { return nil }`；渲染前 `if v != nil && !v.IsDestroyed()`（注意 **typed-nil 坑**：把 `(*mygo.WebView)(nil)` 传给 `ui.WebView` 会得到非 nil 接口值、照样挖洞）。代价：`make render` 只能核对布局几何（洞位置、圆角、地址条高度），网页内容必须真窗口截图。

### 3.4 交互风险（webview 打洞的已知代价）—— 大部分已实测

| 风险 | 结论/说明 | 缓解 | 状态 |
|---|---|---|---|
| 键盘焦点（**最高**） | 网页持键盘时原生 surface 的 `keyDown:` 收不到（`internal/darwin/surface.go:1018-1056`），CodeBay `View()` 里 `c.Shortcut` 注册的 ⌘F/⌘K/⌘1..9/⌘\ **全部失效**；只有**菜单栏 accelerator** 仍穿透 | 给关键动作加菜单项（Find / Sessions & Files / New Tab）；点原生 UI 任意处抢回 first responder（`darwin/surface.go:823`）；Tab 走到页面末尾自动越回原生（`ui/webview.go:169-180`） | ✅ 代码级 + mygo e2e |
| 层级 / 弹层 | popover、菜单、dialog 可盖在网页上且点击不穿透 | mygo e2e `TestContentWindowWebView` 已验证；CodeBay 的 palette/settings overlay（`app.go:1420-1422`）同层可用 | ✅ |
| 首帧闪白 / 闪三栏 | `WebViewOptions.BackgroundColor` 取 CodeBay 深色底后无闪白；侧栏需 ContentRules 首帧先挡 | ContentRules `css-display-none` + BackgroundColor + 插件 CSS | ✅ 实测 |
| 滚动 | DSH 会话是页面自己的滚动容器 → 必须用默认 `ScrollToContainer=false`（为 true 时滚轮被原生容器吃掉） | 创建时保持默认 | ✅ 语义确认 |
| 尺寸变化 | 每帧按元素 rect 重排，dock 展开/收起/rail 折叠无需手动 resize；但中间列 `MinWidth(0)` 可能被压太窄 | web tab 激活时给卡片 `MinWidth(320)` | ✅ |
| 主题 | CodeBay 不用 `mygo.Theme`，页面 `prefers-color-scheme` 跟系统；本机 DSH 是 light、CodeBay 深色 → 会不一致 | 嵌入 URL 带 `&theme=dark`，由插件设置；或 ContentRules 强制深色 | ⬜ 需插件配合 |
| 内存 | 每个 webview 是独立 Window/Page（整套 SPA ≈ 74 entries / 桌面 84 entries） | 先做"每 tab 一个 view + 自动隐藏保活"（切 tab 无 reload），内存超预期再改单 view | ⬜ 未量 |
| 中文 IME | 候选窗定位未测 | 真机验收项 | ⬜ |

---

## 4. 方案对比

| 方案 | 做法 | DSH 改动 | 改动量 | 体验 | 结论 |
|---|---|---|---|---|---|
| **B 自起专用 profile（已选定）** | CodeBay bootstrap `~/.dsh/profiles/codebay/` → spawn `dsh --profile codebay --port 0 --no-open` → 抓 stdout token URL → 303 换 cookie → 每会话一个 webview 开 `?embed=1&session=` | 1 个客户端插件包（随 CodeBay 安装进自管 profile） | CodeBay：`internal/dshembed` 进程/引导/鉴权 ~250-350 行 + web tab 150-220 行；DSH：插件 ~80 行 | 好：宿主归 CodeBay、可独立启动/退出；会话真实实时；用户桌面 App 不受影响 | ✅ 主路径（本机已验证） |
| A 附着桌面实例 | 发现端口 + 铸 cookie（或桥接插件）→ webview 打开同一 host | 1 个插件（可选 Host 半边） | 中（发现/鉴权 ~250 行） | 好，但需在用户 desktop profile 装插件/读凭据；宿主生命周期不受控 | 备选 / 降级 |
| C 纯宿主注入（零 DSH 改动） | `PreloadScript` 写 `localStorage["dsh.sessions.current"]` + CSS 隐藏侧栏；切会话 = 改值 + reload | 无 | 小（~150 行） | 中下：切会话 1-2 s；CSS 靠 DOM 结构 | 只配做 spike |
| D RPC 自绘聊天区 | 用 `/api/session/page` 等自己渲染 | 无 | 巨大且永续追赶 | 差 | 不做 |

### 4.1 为什么选 B（用户拍板 + 已验证）

1. **不碰用户环境**：CodeBay 拥有自己的 profile（类比 `dsh-tui`），插件装在自己的 profile 里，不往用户 `desktop` profile 塞东西，也不读 `.credentials.yaml`。
2. **鉴权走官方路径**：token URL 是 `dsh web` 自己打印的（`dsh-web-app/lib/index.js:162`），CodeBay 只做一次 303→cookie，不逆向凭据格式 → 安全债小、升级风险低。
3. **生命周期可控**：CodeBay 可懒启动、崩溃重启、退出清理；`make render`/CI 里可以完全不启动（headless guard）。用户桌面 App 关掉也不影响 CodeBay 里的嵌入视图。
4. **代价已知可控**：同一会话在桌面 App/TUI/CodeBay 里同时**写**会撞 `SessionAlreadyOwnedError`（§2.4）；只读浏览安全。这与"同一会话在桌面 App 与 `dsh-tui` 终端里同时操作"的现状语义一致，作为已知限制写进文档与错误卡即可。
5. **A 为什么降级**：附着需要两个非官方动作（读凭据铸 cookie，或在用户 desktop profile 装桥接插件）；且桌面 App 未运行时嵌入视图直接不可用。

---

## 5. 推荐方案详细设计（B）

### 5.1 架构

```
┌──────────────────────────── CodeBay（Go + mygo 原生 UI）────────────────────────────┐
│ 左栏(rail)                      中间卡片                                             │
│  DSH 会话行 ──点击──▶ openDSHSession(project, session)                                │
│                        ├─ 已有该会话 tab？→ 聚焦                                      │
│                        └─ 否则建 tab{kind: dsh, SessionID}                            │
│                             │                                                         │
│                             ├─ dshembed.Manager.EnsureHost()   ← 懒启动，单例              │
│                             │   1) bootstrap profile（幂等，见 §5.2）                    │
│                             │   2) spawn: dsh --profile codebay --port 0 --no-open       │
│                             │   3) 扫 stdout: "dsh web: http://127.0.0.1:<port>/?token=" │
│                             │   4) http.Client(jar) GET token URL → 303 → dsh-auth cookie │
│                             │   5) 注入该 tab 的 mygo.Session.Cookies.Set               │
│                             └─ mygo.NewWebView({URL: origin + "/?embed=1&session=<id>",  │
│                                                Page:{Session: NewSession("dsh-"+tabID), │
│                                                      ContentRules: 首帧藏侧栏}})        │
│                                    │                                                  │
│                                    └─ ui.WebView(c, v) 打在中间卡片里                   │
└──────────────────────────────────────┼────────────────────────────────────────────────┘
                                       │  HTTP/WS  http://127.0.0.1:<port>（cookie 认证）
┌──────────────────────────────────────▼────────────────────────────────────────────────┐
│        CodeBay 自管的 DSH host：dsh --profile codebay --port 0 --no-open（单例进程）        │
│  profile 目录 ~/.dsh/profiles/codebay/                                                 │
│    bundle: @codebay/dsh-embed（随 CodeBay 安装，见 §5.3）                                │
│      client 半边：?embed=1&session=<id> → toggleSidebar() + openSession(id)（重试）       │
│                   + html.codebay-embed 条件 CSS + window.__CODEBAY_DSH__ 控制句柄        │
│  会话数据：与桌面 App / dsh-tui 共享 DSH_HOME 下全局 sessions（同一批 id）                  │
└────────────────────────────────────────────────────────────────────────────────────────┘
```

### 5.2 profile 引导（bootstrap，幂等）

**目标**：`~/.dsh/profiles/codebay/` 随时可重建；重建不丢用户设置。

1. **首次创建（无网络、秒级）** ✅ 实测：
   ```
   dsh codebay --from-default-profile web --dump-config
   ```
   → 生成 `package.json`（bundles `[dsh-base, dsh-web-app]`、dependencies `{}`）、`cordis.patch.yml`（空模板）、`cordis.yml`、`pnpm-workspace.yaml`；**不生成 node_modules**（bundles 从 App 内解析）。
2. **写入插件挂载**（CodeBay 自己写，不经过 pnpm）：
   - 把插件文件物化到 `~/.dsh/profiles/codebay/plugins/@codebay/dsh-embed/`
   - 建符号链接：`~/.dsh/profiles/codebay/node_modules/@codebay/dsh-embed` → 上面目录
   - 在 `package.json` 的 `dsh.profile.bundles` 追加 `"@codebay/dsh-embed"` ✅ 实测（手写包、无构建，`/plugins/??@codebay/dsh-embed/client.js&rev=…` 返回 200，浏览器里 `apply()` 执行）
3. **补 provider 配置（必须，否则会话不能跑模型）**：
   - fresh profile 的 `cordis.patch.yml` 是空模板，**没有模型 provider**。实测把 `dsh-tui` 或 `desktop` 的 `cordis.patch.yml` 整份复制进去，host 启动无报错 ✅；但语义上应只取两段。
   - 建议实现：按行首 `- id:` 切块，只复制 `llm-pi-ai` 与 `agent-default-model` 两块（来源优先级：`dsh-tui` → `web` → `desktop`；都没有则留空并在设置页提示）。
   - 备选（不改文件、永远跟随用户桌面配置）：启动参数加 `--patch ~/.dsh/profiles/desktop/cordis.patch.yml`（`--patch` 可重复、在 profile 层之后叠加）🟡 未测；缺点是会带进无关配置。
4. **幂等守卫**：写标记文件 `~/.dsh/profiles/codebay/codebay-profile.json`：`{version:1, dshVersion, pluginVersion, bootstrappedAt}`；`dshVersion`/`pluginVersion` 不匹配时才重建（重建前备份 `cordis.patch.yml`，保留用户改动）。
5. **配置入口**：profile 名默认 `codebay`，CodeBay 设置里可改（`internal/settings`），改名后重建。

**实测的最终目录（本机 probe 版）**：

```
~/.dsh/profiles/codebay-probe/
├── cordis.patch.yml        # provider 配置（可从 dsh-tui 复制）
├── cordis.yml              # 模板 `[]`
├── package.json            # bundles: [dsh-base, dsh-web-app, @codebay/dsh-embed]
├── pnpm-workspace.yaml
└── node_modules/@codebay/dsh-embed -> /tmp/codebay-embed-probe   # 手写插件（符号链接）
```

### 5.3 插件包 `@codebay/dsh-embed`

**放在 CodeBay 仓库内**（建议 `internal/dshembed/plugin/`，用 `embed.FS` 打包，运行时写到 profile 目录——不改 `mygo.json` 的 resources 配置）。文件：

| 文件 | 作用 |
|---|---|
| `package.json` | `"type":"module"`、`main:"lib/index.js"`、`exports {".":…, "./client":{default:"./lib/client.js"}}`、`"dsh": {"bundle":{"patch":"./cordis.patch.yml"}, "client":{"platform":"web"}}` |
| `cordis.patch.yml` | `- insert:\n    - id: codebay-embed\n      name: "@codebay/dsh-embed"` |
| `lib/index.js` | Host 半边（现在只 `export default { name, apply() {} }`；v1.5 可选写桥接文件） |
| `lib/client.js` | 浏览器半边（核心，~80 行，见下） |

**client.js 已实测的骨架**（本轮 probe 直接跑通）：

```js
window.__ModuleLoader__.load({
  id: "@codebay/dsh-embed",
  factory: (require) => {
    var module = { exports: {} };
    var exports = module.exports;

    function apply(ctx) {
      var params = new URLSearchParams(window.location.search);
      if (params.get("embed") !== "1") return;
      window.__CODEBAY_DSH__ = { isEmbedded: true };
      document.documentElement.classList.add("codebay-embed");
      // CSS 兜底（首帧已由宿主 ContentRules 挡一次）
      var style = document.createElement("style");
      style.textContent = [
        "html.codebay-embed [data-sidebar-mask]{display:none!important}",
        "html.codebay-embed {overflow:hidden!important}",
      ].join("\n");
      document.head.appendChild(style);

      function collapse() {
        if (!document.documentElement.hasAttribute("data-sidebar-collapsed")) {
          try { ctx.layout.toggleSidebar(); } catch (e) {}
        }
      }
      collapse(); setTimeout(collapse, 600);

      var sid = params.get("session");
      if (sid) {
        // 会话目录异步加载：必须重试，否则 "sessions.retain: unknown session"
        var tries = 0;
        (function attempt() {
          try { ctx.get("uiWorkspace").openSession(sid); }
          catch (e) { if (++tries < 40) setTimeout(attempt, 400); }
        })();
      }
    }

    exports.inject = ["layout", "uiWorkspace"];
    exports.apply = apply;
    return module.exports;
  },
});
```

**行为契约**

| 输入 | 行为 |
|---|---|
| `?embed=1` | 加 `html.codebay-embed`；侧栏未折叠则 `ctx.layout.toggleSidebar()`；rightbar 打开则 `ctx.layout.closeRightbar()`；注入 embed CSS |
| `?embed=1&session=<id>` | 同上 + `ctx.get("uiWorkspace").openSession(id)`（**必须重试**，见 §2.1） |
| `?embed=1&theme=dark\|light` | 调主题服务或覆盖主题变量（🟡 服务名待验证，可先 `documentElement.dataset.dsThemePreference`） |
| 页面内切会话 | 监听当前会话变化（`sessions.retain`/`mainView`）→ `history.replaceState` 回写 `?embed=1&session=<新 id>` |
| 外部控制 | `window.__CODEBAY_DSH__ = { open(id), newSession() }`，供 CodeBay `Page.Eval` 切会话（避免 reload） |

**CSS 兜底分层**：CodeBay `PageOptions.ContentRules`（`css-display-none`，首帧生效、早于任何 JS）先挡一次 → 插件 CSS 按 `html.codebay-embed` 精调 → 能用 `ctx.layout` API 的一律用 API。选择器优先级：API > 稳定 data 属性 > 哈希类名（禁用）。

### 5.4 宿主进程管理（Go，`internal/dshembed`）

```go
// Manager owns the DSH profile and the one host process CodeBay embeds.
type Manager struct { /* profile path, cmd, origin, cookie, pid, mu */ }

// EnsureHost bootstraps the profile and starts the host if it is not running.
func (m *Manager) EnsureHost(ctx context.Context) (Endpoint, error)

// Endpoint is what a webview needs: origin, auth cookie, pid.
type Endpoint struct { Origin string; Port int; Cookie *http.Cookie; PID int }

// Refresh re-reads stdout/injects the cookie after a host restart.
func (m *Manager) Refresh(ctx context.Context) (Endpoint, error)

// Stop terminates the host (SIGTERM, then SIGKILL after grace).
func (m *Manager) Stop() error

// SessionURL builds the embed URL for one session.
func (m *Manager) SessionURL(sessionID string) string // <origin>/?embed=1&session=<id>
```

要点：
- 启动参数：`dsh --profile <name> --port 0 --no-open`；`Env` 全量继承（`DSH_HOME`/`DSH_PROFILE`/`PATH`），`StdoutPipe` 按行扫描（带 60 s 超时），`Stderr` 收进环形缓冲用于错误卡。
- 单例：一个 CodeBay 进程一个 host；`EnsureHost` 并发安全；host 意外退出 → 一次自动重启 + 全量刷新 cookie/URL（webview 重新注入并 reload）。
- 退出：`App` 关闭时 `Stop()`（SIGTERM → 5 s → SIGKILL）；`make render`/`a.win == nil` 时不启动。
- 宿主不可起（DSH 未安装/版本不符）：错误卡 + 回退现有 TUI tab（`launch.Resume`），不弹窗打断。

### 5.5 CodeBay 侧集成点

1. `internal/app/session.go`：`Tab` 增 `Kind TabKind`（`"dsh"` 嵌入 / 空=TUI）与 `webview *mygo.WebView`、`webErr`；`Sessions.OpenWeb`（照 `AddBlank`，**不起终端**）。
2. `internal/app/app.go:963 openSession`：DSH 会话优先走嵌入 tab（`dshembed` 可用时），否则回退现有 TUI tab。
3. `internal/app/app.go:1342 View`：中间卡片按 tab kind 分支，`dsh` → `a.webTabView(c, tab)`（`internal/app/webtab.go`）。
4. `internal/app/terminal.go:34 terminalView`：`tabStrip` 之后、`Term()==nil` 空状态之前插 web 分支。
5. `app.go:526 dropBlankTabs` / `:507 ensureBlankTab`：加 `!tab.IsWeb()`（**必改**，否则 web tab 会被当空白页关掉）。
6. 生命周期：tab 关闭 → `webview.Destroy()`；窗口关闭自然销毁；`a.win == nil` → 占位视图不建 webview。
7. 错误态：host 未起/崩溃/cookie 失效 → 卡片内显示「DSH 不可用（重试 / 回退终端）」，不弹窗。

### 5.6 **每个 webview 独立 mygo Session（必做）**

`PageOptions.Session` 同一分区下多个 webview 共享 localStorage：`dsh.sessions.current` 是全局单值，第二个 tab 会先恢复成第一个 tab 的会话再切换（实测 Chrome 两 tab 复现）。因此：
- 每个会话 tab 用 `mygo.NewSession("dsh-<tabID>")`（或 `dsh-<sessionID>` 的稳定命名，便于记忆滚动位置）；
- 启动/重启后向**每个** Session 注入同一个 cookie（cookie 是 host 级，不因分区不同而变）；
- 好处：主题/面板/草稿状态按 tab 隔离，响应 `?embed=1&session=` 显式指定，不依赖 localStorage 恢复。

### 5.7 URL 契约（「会话链接」到底指什么）

- `http://127.0.0.1:<port>/?embed=1&session=<sessionID>` —— CodeBay 内可导航的会话链接；插件消费；页内切会话后 `history.replaceState` 保持一致。
- 这个 URL **不能直接贴给普通浏览器**（没有 cookie → 401）。要"可分享"，得先拿 token URL 换 cookie（两步），且 303 会丢 query。→ 若产品上要"发给别人"，不在本方案范围（DSH 没有多用户/分享概念）。**R2 语义需用户确认（§10）**。

### 5.8 时序（点击会话）

```
用户点左栏会话
  → CodeBay: 有该会话 tab? 是→聚焦    否→新建 tab{kind:dsh, SessionID}
  → dshembed.EnsureHost()               (bootstrap + spawn + stdout token + 303 cookie，首次约 3-6 s)
  → mygo.NewSession("dsh-<tab>") + Session.Cookies.Set(dsh-auth-…)
  → mygo.NewWebView({URL: origin/?embed=1&session=<id>, Page:{Session, ContentRules}})
  → DSH host: GET /?embed=1&session=<id> → 200 index（登录态）
  → 页面加载 → 插件 apply(): toggleSidebar() + openSession(id)
  → WebSocket /api/remote.mux 连上 → 会话实时渲染
```

---

## 6. 风险与未验证项

| # | 风险/未知 | 影响 | 缓解 | 状态 |
|---|---|---|---|---|
| 1 | 同一会话被 CodeBay host 与桌面 App/TUI 同时写 → `SessionAlreadyOwnedError` | 发消息报错 | 只读浏览安全；错误卡提示"该会话正在其它客户端写入"；文档说明；不做互斥 | 🟡 锁语义已核源码，未制造真实冲突 |
| 2 | 专用 profile 缺模型 provider，会话无法跑模型 | 只能看不能发 | bootstrap 按 §5.2 复制 `llm-pi-ai` + `agent-default-model`；设置页可改 | ✅ 已实测两种来源复制后 host 正常启动 |
| 3 | DSH 升级后 profile 模板/客户端 API 变化（`openSession`/`toggleSidebar`） | 嵌入视图失效 | 标记 `dshembed` 版本；插件按"API 不存在则仅隐藏 UI"降级；`make render`/`make test` 不含真机 | 🟡 |
| 4 | stdout 打印格式变化（`dsh web: <url>`） | 拿不到 token | 正则容错 + 备选读 `DSH_WEB_URL`/桥接文件 | 🟡 |
| 5 | 宿主重启后端口/cookie 变化 | 嵌入视图 401 | `Refresh()` + 重新注入 → reload；错误卡提供重试 | 🟡 设计已覆盖 |
| 6 | bootstrap 覆盖用户对 profile 的手改 | 配置丢失 | 幂等守卫 + 重建前备份 `cordis.patch.yml`；仅版本变化时重建 | 🟡 |
| 7 | embed CSS 依赖 DOM 结构/data 属性 | 升级后布局回退 | 优先 `ctx.layout` API；CSS 挂 `html.codebay-embed` 且只在 embed 模式生效 | 🟡 |
| 8 | headless（`make render`）与 webview 不兼容 | CI/验收脚本挂 | 创建前 `a.win == nil` guard；渲染前判原始指针非 nil | ✅ 实测只画透明洞 |
| 9 | 每会话一个 webview 的内存 | 多 tab 占用高 | 先做"每 tab 一个 view + 自动隐藏保活"；超预期再改单 view | ⬜ 未量 |
| 10 | 键盘/快捷键冲突 | 体验卡顿 | **菜单 accelerator 是唯一穿透路径**：给 Find/New Tab/会话列表加菜单项 | ✅ 已定位（e2e 证明） |
| 11 | 首帧闪完整三栏 | 观感 | ContentRules 先挡 + 插件 CSS；BackgroundColor 无闪白 | ✅ 已实测组件能力 |
| 12 | 主题不一致（页面 light / CodeBay 深色） | 观感 | 嵌入 URL `&theme=` + 插件设置；或 ContentRules 强制 | ⬜ |
| 13 | 中文 IME / 候选窗定位 | 输入体验 | 真机验收项 | ⬜ |
| 14 | Linux 需 WebKitGTK、Windows 需 WebView2 Runtime | 跨平台 | `WebViewAvailable()` + 错误卡降级 | ⬜ |
| 15 | 二进制体积增量（引入 darwin webview 实现） | 包变大 | 接入前后各跑一次 `go tool mygo build` 记体积（当前 41.6 MB） | ⬜ |

---

## 7. 功能缺口（隐藏侧栏后需要补的入口）

| 缺口 | 说明 | 建议 |
|---|---|---|
| 新建会话 | DSH 的入口在侧栏 | CodeBay tab 条 + 号 / 命令面板「新建 DSH 会话」→ `__CODEBAY_DSH__.newSession()` 或 `?embed=1&new=1`（插件内新建后 replaceState 回写 id） |
| 会话搜索 | 同上 | 用 CodeBay 左栏搜索（已有） |
| 工作区/项目切换 | DSH 侧栏里有 workspace 概念 | 首版忽略：会话自带 cwd，CodeBay 左栏按项目分组已覆盖 |
| 设置/插件管理 | DSH 设置界面在侧栏 | 首版用桌面 App 管理；或 CodeBay 内开一个 `?embed=0` 的普通 tab 打开完整 UI |
| 模型/审批控件 | 在会话头部（main 区）内，隐藏侧栏不影响 | 保留 |

---

## 8. 实施计划（建议）

| 阶段 | 内容 | 产出/验收 | 估时 |
|---|---|---|---|
| **P0 全链路原型（已完成 2026-11-10）** | profile 创建 → spawn → stdout token → 303 cookie → 手写插件加载 → `?embed=1&session=` 折叠侧栏并打开会话 → 两个 webview 并发 | 本文件 §11 的实测记录与截图 `/tmp/codebay-embed-probe.png`；无产品代码改动 | ✅ 0.5 天（已花） |
| **P1 宿主与插件（已完成）** | `internal/dshembed`：profile bootstrap（幂等/备份/版本标记）、进程管理、stdout 解析、cookie 注入、host 重启刷新；插件 `@codebay/dsh-embed` 从仓库 `embed.FS` 物化进 profile；单测（正则/切块/幂等） | `go test ./internal/dshembed/...` 全绿；`dsh --profile codebay` 可被 CodeBay 起停；插件 `client.js` 返回 200 | 0.5-1 天 |
| **P2 嵌入 tab（已完成）** | `internal/app` 四文件改动（§3.2）：Tab kind、webview 视图、`openSession` 分流、`dropBlankTabs`/`ensureBlankTab` guard、关 tab 销毁、错误卡与 TUI 回退 | 真窗口截图：点左栏任意会话 → 中间只有会话列；`make render` 出洞不崩；`make build`/`make test` 全绿 | 1-1.5 天 |
| **P3 打磨** | 每 tab 独立 Session、保活与切 tab、菜单 accelerator、新建会话入口、主题跟随、中文 IME/多 webview 内存、体积记录 | 验收清单全绿 | 0.5-1 天 |

合计约 **2.5-3.5 人日**（P0/P1/P2 已完成，剩 P3 打磨）。代码侧实施细则见 `docs/research/2026-11-10-codebay-side.md` §2/§6。

---

## 9. 明确不推荐

1. **用 RPC 自己重画聊天区**（`session/page` 是原始事件流，不是 UI 模型）：永远追不上 DSH 前端，且审批/工具卡/diff/附件全部要重做。
2. **cordis patch 直接禁用 sidebar 包**：grid 仍按 collapsed 算列宽、会话列表/新建/搜索全丢、升级必崩。
3. **靠 `localStorage` 预置做产品功能**（方案 C）：切换需要 reload、同 origin 单值互相覆盖，只配做 spike。
4. **每个会话起一个 host 进程**：起一个 host 就够了（一个 host 多 webview，实测并发可用）；多进程既慢又会加剧写锁冲突。
5. **把插件装进用户的 `desktop` profile**：污染用户环境且 CLI 被拒绝；只用 CodeBay 自管 profile。
6. **把 Cookie 放进 URL query 传参**：`authorizeIndex` 只在"无 cookie 且有 token"时 303，会丢 query；且 cookie 会进历史/日志。

---

## 10. 已拍板结论（2026-11-10，用户确认）

1. **profile 命名**：固定 `codebay`（`~/.dsh/profiles/codebay`），不做可配置。
2. **模型 provider 来源**：bootstrap 时复制本机现有 profile（`dsh-tui`/`web`/`desktop`）里的 `llm-pi-ai` + `agent-default-model` 两段；一个都没有时启动可用但无模型，下次启动重试复制。
3. **「会话链接」语义**：只需在 CodeBay 内可导航（`?embed=1&session=<id>`），不要求系统浏览器直开。
4. **首版打开方式**：默认 TUI；新增设置开关「DSH 会话嵌入视图」切到嵌入视图（`dshEmbeddedView`，默认 false），嵌入失败时错误卡可一键「在终端打开」。

---

## 11. 附录：本轮实测记录（可复现）

**环境**：macOS arm64，DSH 0.2.2-rc.1（`/Applications/DeepSeek Harness.app`），CodeBay 41.6 MB 构建。

1. **创建专用 profile**（无网络、秒级）：
   ```
   $ dsh codebay-probe --from-default-profile web --dump-config   # exit 0
   ~/.dsh/profiles/codebay-probe/{package.json,cordis.patch.yml,cordis.yml,pnpm-workspace.yaml}
   ```
2. **启动并取 token**：
   ```
   $ dsh --profile codebay-probe --port 0 --no-open
   [1110/103603.341774:ERROR:electron/shell/common/mac/codesign_util.cc:79] task_name_for_pid: (os/kern) failure (5)
   dsh web: http://127.0.0.1:53083/?token=EsqSth4wOjaxWXpRKUjIKN47u8qzW-J3AUPd64AxmCM
   ```
3. **换 cookie + 会话共享**：`GET <token URL>` → 303 `location: ./` + `Set-Cookie: dsh-auth-<hash>=v1.…; Max-Age=2592000; HttpOnly; SameSite=Strict`；随后 `POST /api/session/list` → **200 / 337264 B / 439 条**（与本机桌面 App 同一批会话，含 `session-59bff9ce-…`）。
4. **插件装载**：插件目录 `/tmp/codebay-embed-probe/`（`package.json` + `cordis.patch.yml` + `lib/index.js` + `lib/client.js`）→ 符号链接到 profile 的 `node_modules/@codebay/…` + 写入 `dsh.profile.bundles` → 重启 host：
   - index HTML 出现组合 URL `plugins/??@codebay/dsh-embed-probe/client.js&rev=476b4aeb69c1`
   - `GET` 该 URL → **200 / 525 B**（内容即手写 client.js）
   - `GET /?embed=1&session=…` → **200 / 40260 B**
5. **浏览器端执行**（headless Chrome + CDP）：
   - `window.__DSH_BOOT__.entries` = 74；`window.__CODEBAY_PROBE__` = `"applied"`；`<html class="codebay-embed-probe">`
   - 收侧栏：`frame.gridTemplateColumns` = `"0px 756px 0px"`；`data-sidebar-collapsed` 生效
   - 打开会话：`openSession(id)` 成功（首次直调报 `sessions.retain: unknown session`，改 400 ms×N 重试后成功）
   - 两 webview 并发：分别渲染 `2a8f5da5-…`（CodeBay WebView 调研）与 `session-03b01720-…`（飞书式滚动截图），互不干扰
   - 截图：`/tmp/codebay-embed-probe.png`（只有中栏会话区、无侧栏）
6. **清理**：probe profile（`codebay-probe`/`codebay-tui`/`codebay-desk`）已删除，probe host 进程已退出；`/tmp/codebay-embed-probe/` 保留作为插件脚手架参考（实现时迁进仓库 `internal/dshembed/plugin/`）。

---

## 12. 实现落地记录（P1 + P2，2026-11-10 11:20）

### 12.1 新增/修改的文件

| 文件 | 内容 |
|---|---|
| `internal/dshembed/manager.go`（486 行） | `Options{Executable,Home,Profile,Logf}`、`Endpoint{Origin,Port,Cookie,PID}`、`Manager`：`Ensure/Refresh/Stop/SessionURL/Available/ProfileDir`；进程组启停（unix `Setpgid` + SIGTERM→5s→SIGKILL）、stdout 只认锚定行、cookiejar 走 303 换 `dsh-auth-` cookie、stderr 8 KB 环形缓冲、启动 60s 超时 |
| `internal/dshembed/profile.go`（528 行） | profile 创建（`dsh <profile> --from-default-profile web --dump-config`）、插件 `//go:embed all:plugin` 物化、`node_modules/@codebay/dsh-embed` 符号链接、`dsh.profile.bundles` 去重追加、provider 两段复制、`codebay-profile.json` 幂等标记、`cordis.patch.yml.bak` 备份 |
| `internal/dshembed/token.go`（38 行） | `^dsh web: (http://127\.0\.0\.1:(\d+)/\?token=[A-Za-z0-9_-]+)\s*$`，token 永不写日志 |
| `internal/dshembed/proc_{unix,windows}.go` | 进程组停止 / Windows 降级为杀子进程 |
| `internal/dshembed/plugin/**` | `package.json`、`cordis.patch.yml`（insert `@codebay/dsh-embed`）、`lib/index.js`（Host 空实现）、`lib/client.js`（浏览器端：读 `?embed=1&session=&theme=`、`ctx.layout.toggleSidebar()`、重试 `ctx.get("uiWorkspace").openSession(id)`、注入 CSS） |
| `internal/app/webtab.go`（新，约 240 行） | `dshEmbedded()` 读设置、`dshEmbedManager()` 懒建（Profile 固定 `codebay`）、`stopDSHEmbed()`、`openWebSession`（去重 → `runs.OpenWeb` → 激活）、`ensureWebView`（后台 90s ctx 调 `Ensure`）、`newWebView`（每 tab `mygo.NewSession("dsh-embed-"+tab.ID)` 独立分区 + 注入 cookie + 背景色）、`webURL`（`SessionURL + "&theme=dark|light"`）、`webTabView`（webview / loading 卡 / 错误卡 + 重试 + 在终端打开 + 关闭）、`fallbackToTerminal` |
| `internal/app/session.go` | 新增 `TabKind`（`tabKindTerminal`/`tabKindWeb`）、`Tab.kind/URL/webView/webLoading/webErr`、`IsWeb()`、`Sessions.OpenWeb(...)`；`Close` 销毁 webview |
| `internal/app/app.go` | `App.dshEmbed *dshembed.Manager` + `dshEmbedMu`；`openSession` 分流到 `openWebSession`，原逻辑抽成 `startTerminalSession`；`ensureBlankTab`/`dropBlankTabs` 加 `!IsWeb()`；`persistTabs` 跳过 web tab；`Quit`/`QuitEnding` 调 `stopDSHEmbed()` |
| `internal/app/terminal.go` | 拿到 activeTab 后、`Term()==nil` 空状态前插入 web 分支 |
| `internal/app/settings_pages.go` + `internal/settings/schema.go` | （迁移后）开关在 Agents → DeepSeek 详情页；`agentFields["embeddedView"] = {kindBool, false}`。见 §12.5 |
| `internal/app/webtab_test.go`（新） | 5 个测试：空白页清扫保留 web tab、web tab 不算空白页、web tab 不写 tabs.json、OpenWeb 的 Agent 元数据正确、per-agent 开关读取（含旧键回退） |
| `internal/app/settings_agent_detail_test.go` | 新增「只有 DeepSeek 的详情页带会话嵌入视图行」测试 |
| `cmd/render/main.go` | 新增 DeepSeek agent 详情页截图场景 `/tmp/codebay-go-agent-deepseek.png` |

### 12.2 行为契约

1. 设置 `dshEmbeddedView=false`（默认）：左栏点 DSH 会话 → 与以前完全一致（`dsh --profile dsh-tui` TUI 终端 tab）。
2. 打开开关：左栏点 DSH 会话 → `openSession` 在 `runningTabForSession` 去重之后、`launch.Resume` 之前分流；已有同会话的终端 tab 或 web tab 都不会重复开。
3. 同一会话已有 terminal tab 时不会再开 web tab（反之亦然）——去重按 `SessionID` + `tabOnSurface("main")` + 未退出。
4. 宿主懒启动：第一次需要嵌入时才 `Ensure`（约 1–2 s，含建 profile），之后所有 tab 复用同一个 host 与同一个端点。
5. 宿主进程退出/端口变化：`Ensure` 自动重启并重新鉴权，错误卡「重试」重新注入 cookie 并 reload。
6. CodeBay 退出：`stopDSHEmbed()` 停掉专用 host（进程组 SIGTERM → 5 s → SIGKILL），不留后台进程。
7. 关闭 web tab：`Destroy()` webview；切换 tab 不销毁（每帧自动隐藏并交还键盘，滚动位置保留）。
8. 写锁：桌面 App/TUI 正在写同一会话时，嵌入视图仍可浏览；在其中发消息可能报错——错误由 DSH 页面自身提示，CodeBay 不做互斥。

### 12.3 验收记录

- `GOTOOLCHAIN=auto go build ./...`、`go vet ./internal/app ./internal/dshembed ./internal/settings`、`gofmt -l` 全干净。
- `go test ./internal/dshembed/...`（含 `-race`）通过；`DSHEMBED_LIVE=1` 真机用例通过（建 profile → 起 host → cookie 名精确匹配 → `GET /?embed=1&session=<id>` 200 / 40230 B 且含插件 combo → Refresh 换 PID → Stop 后无残余进程）。
- `go test ./internal/app`：新增 4 个 web tab 测试通过。
- `make test` exit 0（全仓）。
- `make build` → `build/darwin-arm64/CodeBay Go.app` **41.9 MB**、dmg 16.3 MB。
- `make render` → 全部截图重出；`/tmp/codebay-go-settings.png` 可见新开关。
- 真机端到端（临时程序，已删）：起 host → `mygo.NewWindow` + `NewWebView` 加载 `SessionURL` → `CapturePage` 截图 `/tmp/codebay-embed-live.png`：会话列占满窗口、无侧栏/rail/右栏、正文为目标会话；插件标记 `htmlClass="codebay-embed"`、`window.__CODEBAY_DSH__.isEmbedded === true`。
- 插件 0.2.1（幂等折叠）双视口回归（headless Chrome + CDP，脚本 `/tmp/cdp-embed.mjs`，host 手动起在 63302）：
  - 宽视口 1440（非 narrow 路径，正是双 toggle 会翻车的场景）：`computedCols="0px 1440px 0px"`、侧栏列宽 0、`[data-slot=sidebar]` 父节点 `display:none` → 截图 `/tmp/codebay-embed-wide.png`。
  - 窄视口 900（narrow 路径）：`computedCols="0px 900px 0px"`、同上 → 截图 `/tmp/codebay-embed-narrow.png`（只有会话列 + 底部输入框）。

### 12.4 三个已踩的坑（后续维护必读）

1. **插件物化有版本号缓存**：`internal/dshembed/profile.go` 的 `pluginVersion`（当前 `"0.3.0"`）不变时不会重写 profile 里的插件文件。**任何 `internal/dshembed/plugin/**` 改动都要 bump 这个常量**，并同步 `internal/dshembed/profile_test.go` 里 marker JSON 的断言，否则真机跑的还是旧插件（本次第一轮验证就踩到：CSS 已改但页面没变、截图字节数完全相同）。
2. **折叠必须幂等**：`toggleSidebar` 在 viewport <1024 时切的是 `narrowExpanded`（抽屉），≥1024 时切 `sidebar` 0↔280；连调两次会把侧栏再打开。插件因此先读 frame 内联 `grid-template-columns` 首轨（0/56 视为已折叠，<100）再决定是否 toggle，并在 0/300/900 ms 各试一次（每次幂等）。改动见 `internal/dshembed/plugin/lib/client.js`。
3. **WKWebView 里 layout 拿不到 darwin 平台标记**（`document.documentElement.dataset.platform` 为空），所以折叠侧栏仍按 56 px 图标 rail 计算列宽。插件 CSS 因此强制 `grid-template-columns: 0px minmax(0px,1fr) 0px !important`，并用 `:has(> div[data-slot="sidebar"])` 把整列移出网格（哈希类名不可依赖）。若 DSH 前端改 DOM 结构，这里会回退成一条 56 px rail（不影响会话功能），按 §6 风险 7 处理。

### 12.5 主题跟随 + 开关迁移（2026-11-10 11:40）

用户两条反馈：①「主题不能跟着换，希望实现一下」；②「DSH 会话嵌入视图这个开关应该放到 dsh 那个 agent 配置里面，而不是放到前面」。

**做法**

1. **插件侧（`internal/dshembed/plugin/lib/client.js`，pluginVersion `0.2.1` → `0.3.0`）**：新增 `applyTheme(ctx, scheme)`，按 DSH 自己 `ThemePresenter` 的语义把一套配色投影到页面——
   - `document.documentElement`：`style.colorScheme = scheme`、`data-ds-theme-source = scheme`、`data-codebay-theme = scheme`；
   - `document.body`：dark 时设 `data-ds-dark-theme=""`，light 时移除；
   - 清掉 body 上所有内联 `--dsw-*`（DSH presenter 为旧配色写过的不内联值会压过样式表），再按 `ctx.theme.getTheme().themes` 里 `colorScheme === scheme` 的定义写入 tokens（内置 light/dark 的 tokens 为空，皮肤插件注册的才有）。
   - 暴露 `window.__CODEBAY_DSH__.setTheme(scheme)` 给宿主调用；同时监听 `ctx.on("theme/change")`，DSH 自身偏好/系统外观变化后按 `?theme=` 重放一次，页面不会被 DSH 带到另一套配色。
   - 未使用 `ctx.theme.setTheme()`：那会**持久化到 DSH 用户设置**，会把用户桌面 App 的主题一起改掉。
2. **CodeBay 侧（`internal/app/webtab.go` + `internal/app/app.go`）**：新增 `App.webThemeDark`/`webThemeKnown` 缓存与 `syncWebTheme()`；`View()` 在 `c.SetTheme(a.palette.Theme())` 之后调用它。真有变化时对每个 web tab：`SetBackgroundColor(webBackground(dark))`（避免重载白闪）+ 后台 `Page().Eval("window.__CODEBAY_DSH__ && window.__CODEBAY_DSH__.setTheme(\"dark|light\")")`。`mygo.Page.Eval` 内部 `w.do(...)` 切主线程，任意 goroutine 调用安全；页面还没加载完时调用是静默空操作，不影响。
   - 首帧仍由 URL 的 `&theme=dark|light` 决定（`webURL`），所以加载过程不会先亮后暗。
   - 外观「跟随系统」时，`View()` 的 `systemDark` 分支先重算 palette，`syncWebTheme()` 随后推送，OS 切换即时生效。
3. **开关迁移**：
   - `internal/settings/schema.go`：删除 `known["dshEmbeddedView"]`；`agentFields` 增加 `"embeddedView": {kind: kindBool, def: false}`。
   - `internal/app/settings_pages.go`：删除通用页 toggle；`settingsAgentDetailPage` 在「会话目录」行之后、仅 `kind == launch.DeepSeek` 显示「会话嵌入视图」，写入 `settingsWithAgentField(a.settingsValues, "deepSeek", "embeddedView", enabled)`（整组 agents 数组替换，Patch 到不了数组内部）。
   - `internal/app/webtab.go` 的 `dshEmbedded()`：优先读 agent entry 的 `embeddedView`；缺失时回退读旧顶层键（旧 settings 文件不丢选择），agent entry 一旦存在就以它为准。

**验收**

- CDP（headless Chrome，host `--profile codebay` 端口 53173，插件 0.3.0）：
  - `?embed=1&session=...&theme=dark` → `{darkAttr:true, source:"dark", colorScheme:"dark", bodyBg:"rgb(21, 21, 23)", frameCols:"0px minmax(0px,1fr) minmax(0px,0px)", sidebarWidth:0}`；
  - `window.__CODEBAY_DSH__.setTheme('light')` → `{darkAttr:false, source:"light", colorScheme:"light", bodyBg:"rgb(255, 255, 255)"}`；再 `setTheme('dark')` 回到深色；
  - 截图：`/tmp/codebay-embed-dark.png`、`/tmp/codebay-embed-light.png`、`/tmp/codebay-embed-dark2.png`（同一条会话，两套配色，侧栏仍为 0）。
- 真机 WKWebView（临时程序 `tmp-theme-check`，已删）：900×700 窗口、1 个 webview，插件 API 就绪后 `Page().Eval` 调 `setTheme("dark")` → 返回 `{api:"object", dark:true, source:"dark", bg:"rgb(21, 21, 23)"}`，`CapturePage` 截图 `/tmp/codebay-embed-wk-dark.png`（深色会话区、无侧栏/rail，正文正常）。⇒ 宿主 `syncWebTheme` 走的就是这条 Eval 路径，真机可用。
- `make render` 新增 `/tmp/codebay-go-agent-deepseek.png`：DeepSeek 详情页依次是「启用 / 可执行文件 / 额外参数 / 会话目录 / **会话嵌入视图**」；`/tmp/codebay-go-settings.png`（通用页）不再出现该开关。
- 测试：`TestDSHEmbeddedReadsTheAgentSetting`（6 个子用例：缺失、entry 关闭/开启、别的 agent 不生效、旧键回退、entry 优先）、`TestAgentDetailPageEmbedsOnlyTheDSHAgent`；`go test ./internal/app ./internal/settings ./internal/dshembed` 通过；`go vet`、`gofmt -l` 干净。
- `make build` → `build/darwin-arm64/CodeBay Go.app` 41.9 MB（11:39）；`make test` exit 0（11:40）。

**维护注意**：改 `internal/dshembed/plugin/**` 必须 bump `pluginVersion`（现 `0.3.0`）并同步 `profile_test.go` 的 marker 断言，否则真机加载的还是旧插件。

## 12.6 Tab 图标与长标题（11:52）

用户两条反馈：①「agent图标没有对，应该是dsh的」；②「标题超长，不需要换行，改成省略...，hover上去可以显示全部内容的 Tooltip 就可以了」。

**根因**：`internal/app/terminal.go` 的 `tabItem` 里图标分支按「有没有终端」分流——`tab.Term() == nil` 时取 `a.draftAgentKind()`（新建栏的默认 agent 图标）。嵌入视图的 tab 故意不建终端，于是被当成空白页，画成了草稿 agent 的图标（截图里那个橙色星芒），而不是它自己的 DSH 标记。标题文本只设了 `Ellipsis("…")` 而没有限制行数，长标题在固定高度的 tab 里换行溢出。

**改动**：

1. `internal/app/terminal.go` 新增 `tabMarkKind(tab *Tab) string`：`tab.IsWeb() || tab.Term() != nil` 时返回 `tab.AgentKind`，只有真正的空白页才回退 `a.draftAgentKind()`。`tabItem` 的图标分支改为 `NeedsAttention → 圆点 / 否则 AgentMark(a.tabMarkKind(tab), 12, agentColor(...))`。嵌入 tab 的 `AgentKind` 在 `Sessions.OpenWeb` 里固定为 `string(launch.DeepSeek)`，所以画的就是 DSH 标记。
2. 标题文本改为 `.SingleLine().Ellipsis("…").Tooltip(title)`——单行截断，悬停显示完整标题。

**测试**：

- `TestEmbeddedTabWearsItsOwnAgentMark`：默认 agent 设成 omp 且启用，web tab 的 mark kind 仍是 `deepSeek`，空白页才是 `omp`。
- `TestTabTitleStaysOnOneLine`：headless `ui.NewTester` 渲染 `tabStrip`，长标题的 `Find` 矩形高度 ≤ 24（单行）。
- 临时渲染探针（已删）产出 `/tmp/codebay-tabstrip-probe.png`：两个 tab 都是 DSH 标记，长标题显示为「Swift 版与 GO 版 UI—…」。

**验收**：`make build` 6.9s（41.9 MB）、`make test` exit 0、`make render` 全部截图重出（11:52）；`gofmt -l` / `go vet` 干净。

## 12.7 空白页新建会话也走嵌入视图（14:56）

用户要求（原话）：「空白页面，输入新会话，选择dsh，希望也可以走我们的profile」；在「宿主代建会话 + 嵌入视图展示」与「仍起终端」之间，用户选了**直接开嵌入视图**。

**做法**：不再 `launch.New(... prompt)` 起 `dsh --profile codebay` 的 TUI 终端，而是由 CodeBay 的专用宿主（`internal/dshembed` 的 host 进程）通过 HTTP RPC 建会话并投递首条消息，然后把同一个会话以 `?embed=1&session=<id>` 在 web tab 里打开。

**RPC 契约（实测确认）**：`POST /api/<method>`，`Content-Type: application/json`，信封

```json
{"type":"client-request","rpcId":"codebay-<hex>","method":"session/create","payload":{"args":{"request":{"cwd":"/path/to/project"}}}}
```

- `session/create`：`args` 里**只有一个键 `request`**，字段 `{workspaceId?|cwd?, sessionId?, agentPreset?}`，返回 `{sessionId, agentPreset?}`。
- `session/prompt`：`args.request = {requestId, sessionId, mode:"queue", content:[{"type":"text","text":...}], clientTimeZone}`，返回 `{accepted:true}`。
- 响应统一 `{"type":"server-response","rpcId","result":{"ok":true,"value":...}}`，失败 `result = {"ok":false,"error":{"code","message"}}`。

**两个踩过的坑（后续维护必读）**：

1. 类型化网关要求 `args` 的键是**方法参数名**。直接写 `args: {"cwd": ...}` 会得到
   `gateway/arguments-invalid: typert gateway: session/create: args fields do not match the descriptor: missing "request"; unexpected "cwd"`。
   `session/create` / `session/prompt` 用 `{"request": {...}}`；`session/list` 用的是 `{"_request": {}}`（不是笔误）。
2. `session/prompt` 的 `clientTimeZone` 必须是 **`UTC` 或合法 IANA `Area/Location`**。Go 未显式设时区时 `time.Local.String()` 是 `"Local"`，会得到
   `session/prompt: session/invalid-time-zone: clientTimeZone must be UTC or a valid IANA Area/Location name`。
   `localTimeZone()` 依次尝试 `Location().String()` → `TZ` 环境变量 → 解析 `/etc/localtime` 符号链接，最后兜底 `UTC`。

**只有带 prompt 的启动走嵌入**：`session/create` 后不投 prompt 的空白会话，在 DSH Web 里打开显示的是新会话落地页（「探索未至之境 / 选择工作区 / 选择一个工作区开始」），看不到会话本身。因此 `embedsNewSession(kind, prompt)` 要求 `kind == DeepSeek && strings.TrimSpace(prompt) != "" && dshEmbedded()`：空白页 composer 发送按钮（有文本才可点）走嵌入；工具栏「新建会话」这类无 prompt 的入口保持终端，行为不变。

**新增/修改的文件**：

| 文件 | 内容 |
|---|---|
| `internal/dshembed/session.go`（新，约 210 行） | `Manager.StartSession(ctx, cwd, prompt) (string, error)`、`startSession`（create → prompt）、`callSessionRPC`（信封、cookie、60s 超时、4 MB 上限、错误码透传）、`firstLine`、`newRequestID`、`localTimeZone` |
| `internal/dshembed/session_test.go`（新） | 假宿主（`httptest` 校验 POST/Content-Type/信封/`args.request` 唯一键）：创建并投递、空 prompt 不投递、prompt 失败仍返回 id、create 失败、空 sessionId、HTTP 状态错误、IANA 时区 |
| `internal/dshembed/live_test.go` | 新增 `TestLiveStartSession`（`DSHEMBED_LIVE=1`）：起 host → `StartSession` → `session/list` 里能找到 → 带 cookie GET 嵌入页 200 |
| `internal/app/webtab.go` | `dshEmbedHost` 接口（`Ensure/StartSession/SessionURL/Stop/Available`，测试可注入 fake）；`openNewWebSession`（先挂 tab 再后台建会话）；`startNewWebSession`/`finishNewWebSession`；`retryNewWebSession`（error 卡在还没有 Session 时重试建会话，而不是打开空页）；`fallbackToTerminal` 对「无 Session 但有 prompt」的失败 tab 重放 `launch.New(..., prompt)` |
| `internal/app/app.go` | `App.dshEmbed` 类型改为 `dshEmbedHost`；`embedsNewSession(kind, prompt)`；`startSessions` / `newSessionWith` 命中时转 `openNewWebSession`（仍先查 `agentEnabled("deepSeek")`） |
| `internal/app/webtab_test.go` | fake 宿主新增 `failFirst`/`attempts`；新增 4 个测试：composer 起嵌入 tab（cwd/prompt/标题/无终端）、worktree 目录传给宿主、`newSessionWith` 走嵌入、`embedsNewSession` 5 种判定；失败重试与「已有 Session 不重试」2 个测试 |

**验收**：

- `go vet` / `gofmt -l` 干净；`go test ./internal/app/ ./internal/dshembed/` 通过。
- live 集成测试 PASS（1.13s，host `http://127.0.0.1:64461`，新建 `session-2b04a16a-7e9e-43b3-a570-dbdf14e551f4`，`session/list` 可见、嵌入页 200）。
- CDP 复现 App 时序（页面内 `session/create` + `session/prompt` → 立刻跳 `?embed=1&session=`）：前几次 `openSession` 因客户端会话目录未就绪抛 `sessions.retain: unknown session <id>`，插件按 400 ms 间隔重试，约 4 s 后对话正常渲染（`__CODEBAY_DEBUG.attempts` 从 2 增到 18）——重试机制足够，无需改插件节流。
- `make build` 7.2s（`build/darwin-arm64/CodeBay Go.app` 41.9 MB、DMG 16.3 MB）；`make test` exit 0（39 个包）；`make render` exit 0。
- 验证后已把 profile 里手工加的调试钩子用仓库 `internal/dshembed/plugin/` 覆盖回去（`md5` 一致、`__CODEBAY_DEBUG` 计数 0），并 kill 手起 host / headless Chrome、删除临时 profile 目录与脚本。

## 12.8 关掉「预览版」提示（16:05）

用户反馈（原话）：「每次打开，都会有一个预览版的提示，这个能否关闭啊」。

DSH 0.2.2-rc.1 里「预览版」只出现在两处，分别用两种手段处理：

| 位置 | 源码 | 处理 |
|---|---|---|
| 新会话 hero 标题旁的 `预览版` 徽标 | `dsh-client-ui-conversation/lib/client.js`：`"hero.preview"` 文案 → `HeroShell` 的 `previewBadge` span | 插件 embed CSS 隐藏：`html.codebay-embed [class*="previewBadge"]{display:none!important}` |
| 设置页的「预览版说明」欢迎弹窗 | `dsh-client-ui-settings-models/lib/client.js` 的 `WelcomeNotice`（挂在 `settings.onboarding` 槽位，id `welcome-notice`） | profile 预置 `ui-settings-general.welcomeNoticeVersion: "2026-09-28.1"`（与用户 `desktop` profile 一致的 ack） |

**为什么会出现**：嵌入视图打开已有会话时，DSH 的会话目录是异步加载的，插件 `openSession` 需要重试（400 ms × 40），这段时间主区先渲染**新会话 hero**（「探索未至之境 / 预览版 / 选择工作区」）。所以「每次打开都有预览版提示」实际上是这个过渡页的徽标。`ui-settings-models` 的弹窗只在设置页出现，本来与嵌入页无关；但 `codebay` profile 是新造的，之前没有 ack，顺手一起补齐。

**改了什么**：

- `internal/dshembed/plugin/lib/client.js`：embed 样式表增加一条 `previewBadge` 规则（注释说明嵌入 tab 只显示已有会话）；`pluginVersion` `"0.4.0"` → **`"0.4.1"`**。
- `internal/dshembed/profile.go`：新增常量 `welcomeNoticeID = "ui-settings-general"`、`welcomeNoticeVersion = "2026-09-28.1"`；`materializePlugin` 在复制 provider 段之后调用 `appendWelcomeNotice(patchPath)`，把

  ```yaml
  - id: ui-settings-general
    name: "@deepseek-ai/dsh-client-ui-settings-general"
    config:
      welcomeNoticeVersion: "2026-09-28.1"
  ```

  追加进 `~/.dsh/profiles/codebay/cordis.patch.yml`；已有该 id 段时保持原样（用户手动更新过的 ack 不被覆盖）。DSH 升级并 bump `WELCOME_NOTICE_VERSION` 后会重新弹一次，属预期，届时同步改常量。
- 测试：`profile_test.go` marker 用例改为 current `0.4.1` / old `0.4.0`；`TestMaterializePlugin` 断言含 `ui-settings-general` 与带引号的版本号；新增 `TestMaterializeWritesWelcomeNotice`、`TestAppendWelcomeNoticeKeepsAnExistingVersion`。

**验收**：

- `go vet` / `gofmt -l` 干净；`go test ./internal/dshembed/ ./internal/app/` 通过。
- `dsh --profile codebay --dump-config` 合成树里含 `- id: ui-settings-general` 与 `welcomeNoticeVersion: 2026-09-28.1`（客户端 settings 作用域读到的就是它）。
- CDP（headless Chrome，host 手起 `dsh --profile codebay --port 0 --no-open`）：
  - 清空 localStorage 后打开 `/?embed=1`（触发新会话 hero）：`<html class="codebay-embed">`，`[class*="previewBadge"]` 的 `getComputedStyle().display === "none"`，截图 `/tmp/codebay-embed-badge-hidden.png`。
  - 打开 `/?embed=1&session=session-59bff9ce-…`：页面内已无 `预览版` 文本，会话正文正常渲染。
  - 注意：带 token 的 URL 会 303 到 `./` 并**丢弃 query**，验证 embed 参数时必须先导航 token URL 取 cookie，再导航 `/?embed=1…`。
- `make build` 7.3s（`build/darwin-arm64/CodeBay Go.app` 41.9 MB、DMG 16.3 MB）；`make test` exit 0；`make render` exit 0。
- 清理：kill 手起 host 与 headless Chrome、删 `/tmp/chrome-preview-probe`；profile 已按 `0.4.1` 重新物化（marker 与插件文件一致）。

## 12.9 侧边栏预探查「会话被其他 DSH 进程占用」（11:10）

用户需求（原话）：「我们侧边栏的会话，能不能提前探查出来，他已经被其他进程锁位？如果可以的话最好提示一下，直接不允许打开」。

### 原理：会话写租约是一个文件锁

DSH 的写租约落在 `<会话目录>/session.lock` 上（`dsh-session-persistence-jsonl`：POSIX `flock(2)` 非阻塞独占，Windows 命名内核信号量）。CodeBay 不需要问 DSH，直接对同一个文件试锁即可判断：

- 打开 `session.lock`（只读，文件不存在 = 会话还没落盘 = 未占用）；
- `flock(LOCK_EX|LOCK_NB)`：`EWOULDBLOCK` ⇒ 别的进程持有；成功 ⇒ 立刻 `LOCK_UN` 还回去，说明空闲；
- 探测窗口是微秒级，且只在自己抢到锁的瞬间持有，不会影响正在运行的 DSH。

实测（2026-11-11 10:08，本机 404 个 `session.lock`）：Python `flock` 扫一遍得到 **held=2 / free=402**，两个 held 正是当时 DSH 桌面端打开着的会话（含本会话 `session-59bff9ce-…`）⇒ 与宿主进程实际持有状态一致。

### 改动

- 新包 `internal/sessionlock/`：
  - `Locked(dir string) (bool, error)`：`os.Open` 只读打开 `<dir>/session.lock`，交给平台实现；`fs.ErrNotExist` 视为未占用。
  - `lock_unix.go`（`//go:build unix`）：`syscall.Flock(LOCK_EX|LOCK_NB)`，`EWOULDBLOCK`/`EAGAIN` → true，成功 → `LOCK_UN` → false。
  - `lock_windows.go`（`//go:build windows`）：恒返回 false —— Windows 上 DSH 用命名内核信号量，文件锁探测不到；此时不显示提示，写失败仍由 DSH 自己的 `session/writer-held` 兜底。
  - `DirForTranscript(path string) string`：由 transcript 路径取会话目录。
- `internal/app/session_lease.go`：
  - `leaseDir(session)`：只对 `agentsession.DeepSeek`、有 `FileURL`、且不是 shared store 的会话探测（别的 agent 与共享库没有 DSH 租约）。
  - `refreshSessionLeases()`：`syncPlatform` 每秒调用，自身节流到 **4s**；在主线程快照当前已加载的 DSH 会话（`leaseTargets()`），后台 goroutine 逐个 `flock` 探测（`sweepLeases()`），`a.post` 回主线程，只在结果集合变化时 `invalidateMainWindow()`。
  - `sessionLeaseHeldNow(session)`：**点击时实时再探一次**。缓存只负责画提示，真正拒绝由实时探测决定，避免「租约刚释放但缓存还显示占用」。
- `internal/app/rail.go`：`sessionRow` 在 `held`（未在跑、未删除、缓存显示占用）时把行变 faint、加 `leaseHint()` tooltip、尾部用 `lock` 图标 +「占用中 / In use」（新图标 `internal/app/assets/uiicons/lock.svg`）。
- `internal/app/app.go`：`openSession` 在「同会话已有 tab」去重之后、嵌入/终端分流之前拒绝：

  ```go
  if a.sessionLeaseHeldNow(s) {
      a.err = leaseRefusal()
      return
  }
  ```

  ⇒ 不建 tab（也不会起终端/嵌入页），右下角错误卡说明原因。
- `cmd/render/main.go`：新增 `MarkLeasesForRender(2)` 场景，截图 `/tmp/codebay-go-rail-inuse.png`；顺手把写死的项目名 `CodeBay` 改成 `CodeBay-GO`（旧名已不存在，之前 render 一直是空窗口）。

### 边界

- 误报：探测瞬间自己抢到锁的微秒窗口内，另一个 DSH 恰好想写会看到忙——概率极低，且 DSH 会重试一次。
- 漏报：Windows 探测不到（见上）；Linux/macOS 只要 DSH 按文档用 `flock` 就准确。跨机器共享目录（NFS）不保证。
- 只读渲染本来不需要锁，但 CodeBay 打开的 tab 是要能发消息的，所以按「能不能写」判断，宁可直接拒绝。

### 验收

- `internal/sessionlock/sessionlock_unix_test.go`：无锁文件、他人持锁、空闲锁、目录推导 4 例通过；`internal/app/session_lease_test.go`：只探 DSH、去重、sweep 结果、缓存比较、点击拒绝且不开 tab、rail 渲染出「占用中」6 组用例通过。
- `go vet` / `gofmt -l` 干净；`go test ./internal/app/ ./internal/sessionlock/` ok。
- `make render` 截图 `/tmp/codebay-go-rail-inuse.png`：CodeBay-GO 的前两行会话 faint + 锁图标 +「占用中」，其余行正常。
- `make build` 通过（`build/darwin-arm64/CodeBay Go.app`），`make test` 全绿。
