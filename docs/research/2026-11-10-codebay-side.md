# CodeBay 侧调研：把 DSH 会话界面嵌进 CodeBay 窗口

日期：2026-11-10
范围：只回答 6 个问题——落点、创建/生命周期、headless 约束、交互风险、API 完备性、实施步骤。DSH 侧（无深链、cookie 可离线铸造）按 Lead 已确认的结论直接用，不重复调研。
所有结论以 `third_party/mygo` fork 实际代码与实测为准，每条给 `文件:行号`。

## 结论摘要

1. **可行，fork 里是一等能力**：`WindowOptions.Content` 非 nil 的窗口（CodeBay 主窗口就是）可 `win.NewWebView(...)`，再用 `ui.WebView(c, v)` 摆进任意 `Row/Column/卡片`；网页在系统层叠在 surface 下面，surface 在元素位置挖洞露出它。
2. **最小落点**：只改 3 个既有文件 + 1 个新文件——`internal/app/session.go`（Tab 加 2 字段 + 1 个构造函数）、`internal/app/terminal.go`（`terminalView` 顶部加 web 分支）、`internal/app/app.go`（2 处 nil-term 假设加 `!IsWeb()`）、新建 `internal/app/webtab.go`。不需要改 mygo fork，不需要新窗口。
3. **`make render` 不会炸**，只要创建时 guard `a.win == nil`（render 下没有窗口，`NewWebView` 返回 `errDestroyed`，不是 panic）；headless 下网页区域只会画成透明洞，只能核对几何。
4. **最大风险是焦点/快捷键**：网页持键盘时 CodeBay 用 `c.Shortcut` 注册的 ⌘F/⌘K/⌘1..9 全部失效（菜单 accelerator 仍有效），需要靠菜单项补齐或接受浏览器式行为。
5. **API 全齐**：`NewWebView / Page.LoadURL / Page.Eval / PageOptions.PreloadScript / PageOptions.Session + Cookies / TrustedOrigins / ContentRules / SetWindowOpenHandler / FindInPage / CapturePage` 全部在现成 fork 里，逐条签名见 §5。

## 1. 落点：`View()` → `terminalView()` 的分支结构

### 1.1 现状（改哪里）

`internal/app/app.go:1342` `func (a *App) View(c *ui.Context)` → 三栏：

- 中间列：`internal/app/app.go:1387-1388` `ui.Row(c).Grow(1).MinWidth(0)...`
- 常规态（非阅读态）：`app.go:1407-1414`

```go
a.card(ui.Column(c), a.terminalGround()).Grow(1).MinWidth(0).Children(func() {
    // 0.5pt seams Box
    a.terminalView(c)          // ← 唯一的中间内容入口
})
```

- 阅读态：`app.go:1391-1405`（readerList + preview/diff 两卡），web tab 激活时应退出阅读态（或至少优先渲染 web tab）。

`internal/app/terminal.go:34` `func (a *App) terminalView(c *ui.Context)` 的分支顺序：

1. `closeConfirm`（`:34-43` 附近）；
2. `readingActive()` 时清 `focusedTerm` 后直接 `return`（`:34-93` 内）；
3. `a.tabStrip(c)`（`:178-218`）；
4. `tab := a.runs.Get(a.activeTab)`；
5. **`tab == nil || tab.Term() == nil` → emptyState + terminalFooter 并 return**；
6. `findBar`（`:94-118`，内部无条件 `tab.Term().Search...`）；
7. `ui.Column(c).Grow(1).MinHeight(0).Padding(6,14,8,14)` 里 `terminal.View(c, tab.Term()).Fill()`，focus 跟随 `focusedTerm`；
8. exited banner + terminalFooter。

**插入点**：第 4 步拿到 `tab` 之后、第 5 步空状态之前：

```go
if tab != nil && tab.IsWeb() {
    a.webTabView(c, tab)   // 新文件 internal/app/webtab.go
    return
}
```

这样 `tabStrip` 仍然先画（标签条复用），中间卡片内容换成网页；`readingActive` 与 `findBar` 都不会误入（web tab 不走 `Term()`）。

### 1.2 Tab 结构与现有 kind

`internal/app/session.go:18` `type Tab struct`（18-56 行）**没有 kind 字段**；今天唯一类似「类型」的判别是 `Term() == nil`（空白页 blank tab）：

- `session.go:64` `func (t *Tab) Term() *terminal.Terminal { return t.term }`
- `session.go:190-206` `AddBlank(projectID, workspacePath, title) *Tab`：**不建终端、`term == nil`、ID 用 `tab-N`、直接 append**——这就是 web tab 的现成模板。
- `session.go:121` `Sessions.Open(...)` 不可复用：它 `terminal.New(opts)`、起 daemon、注册 OnTitle/OnExit（`:145-186`），web tab 走它等于白起一个程序。
- `internal/app/app.go:1029` `startTabOnSurface(surface, p, spec, kind, agentName, sessionID, prompt)` 负责 `runs.Open` → `dropBlankTabs` → `tab.Surface` → `a.activeTab`/`a.activeProject`；web tab 需要平行加一个 `startWebTabOnSurface`（或在其内部按 kind 分支），核心 3 行：`tab.Surface = surface; a.activeTab = tab.ID; a.activeProject = p.ID`。

**必须新增 kind 字段**（bool 或 `TabKind`），不能只靠 `Term() == nil`，因为有两处 nil-term 假设会把 web tab 当空白页处理：

| 位置 | 现有行为 | 对 web tab 的后果 | 改法 |
|---|---|---|---|
| `internal/app/app.go:526-532` `dropBlankTabs` | `for … if tab.Term() == nil { a.runs.Close(tab.ID) }` | **任何新会话打开都会把 web tab 关掉** | `if tab.Term() == nil && !tab.IsWeb()` |
| `internal/app/app.go:507-522` `ensureBlankTab` | 只要存在 nil-term 标签就不再建空白页 | web tab 存在时空白页不出现 | 同上加 `!IsWeb()` |
| `internal/app/rail.go:336` | nil-term 的 tab 不计入 rail 会话列表 | web tab 不出现在 rail（符合预期） | 可不改 |

### 1.3 最小改动清单

| 文件 | 改动 | 估计行数 |
|---|---|---|
| `internal/app/session.go` | `Tab` 加 `Kind TabKind`、`URL string`、`webView *mygo.WebView`、`webLoading/webTitle webErr`；`func (t *Tab) IsWeb() bool`；`func (s *Sessions) OpenWeb(projectID, url, title string) *Tab`（照抄 `AddBlank` 的 8 行）。`Close`/`remove` 路径加 `if t.webView != nil { t.webView.Destroy() }`（`session.go:295-330` 现有 term 关闭处旁边） | 35-45 |
| `internal/app/terminal.go` | `terminalView` 顶部加 §1.1 的 web 分支；`tabItem`（`:222-267`）的图标分支（`:241-243` 的 `tab.Term()==nil`）里给 web tab 换 globe 图标 | 10-15 |
| `internal/app/app.go` | `dropBlankTabs`/`ensureBlankTab` 各加 `!tab.IsWeb()`（2 行）；`payload`/快捷键处加 ⌘T 打开 web tab（可选放命令面板） | 5-10 |
| `internal/app/webtab.go`（新） | `ensureWebView` + `webTabView` + 地址/加载条 + 错误降级 | 90-130 |
| `internal/app/platform.go`（可选） | 菜单加 `Find`/`New Web Tab`（让 accelerator 在页面持键盘时可用，见 §4） | 15-25 |
| `internal/tabs/store.go`（可选，第一版**不做**） | 持久化 kind/url；该 JSON 与 Swift 客户端共享（`:17-32` 注释「shared by every client」「mirrors CodeBayCore.TerminalTab's JSON」），第一版不落盘避免兼容风险 | 0 |

合计新增/改动约 **150-220 行**，1–1.5 人日可跑通，打磨 0.5–1 天。

## 2. 创建 / 生命周期

### 2.1 放置约束与用法

- **必须原生 UI 窗口**：`third_party/mygo/webview.go:57` `errNoContent`、`:67-69` 判 `w.content == nil`；CodeBay 主窗口满足（`cmd/codebay/main.go:37-56` `Content: ui.View(state.View)`）。
- webview 内部是「一个不进窗口列表的 Window」（`webview.go:87-91`），所以 Page 全部能力可用。
- 用法（mygo 单测 `webview_test.go:38-66` 与本次 demo 实测一致）：

```go
ui.Column(c).Fill().Children(func() {
    ui.Text(c, "toolbar").Height(40)
    if v != nil { ui.WebView(c, v).Grow(1) }   // 元素每帧创建
})
```

- 元素自己不画网页，只挖洞：`ui/webview.go:37`（`e.webView`、`flagFocusable|flagOwnRing`）、`:195-209` `hole(e)`（contentBox 减 border/padding、radii 内缩、`OpHole`）。元素 `.Radius(cardRadius)` 就让可见区随卡片圆角。

### 2.2 保活与切 tab（关键红利）

`PlaceWebViews` 每帧收到当前帧实际渲染的 webview 列表，**不在列表里的 view 自动 `setHidden:1`；若它正持键盘，键盘自动还给 surface**（`internal/darwin/webview.go:63-120`，`:89-94` 注释 "A hidden view keeps no keyboard: it goes back to the content"）。

→ **每个 web tab 各持一个 `*WebView`，每帧只渲染 active 那个**，其余自动隐藏、页面状态（滚动位置、输入框内容）保留，不需要手动 hide/show。切回时 `v.Focus()` 把键盘给页面即可。

### 2.3 销毁策略

- **切 tab**：不销毁，只不渲染（§2.2）。
- **关 tab**：`Sessions.Close`/`remove` 路径里 `tab.webView.Destroy()`（`session.go:295-330` 现有 `tab.term.Close()` 旁边）。`Destroy` 后 `IsDestroyed()` 为 true（`webview.go:153-157`）。
- **关窗口**：webview 随窗口关闭（`webview.go:59-60` 文档 "the web view closes with it"），不用额外处理。
- **多窗口**：不要跨窗口共享一个 `*WebView`——它绑在创建它的窗口的 Surface 上（`SurfaceWebView`）；CodeBay 的浮动窗口/设置窗口是独立 `mygo.Window`（`floating.go:217-238`、`settings_view.go:35-55`），各自要自己的 view。第一版只在主窗口用。

### 2.4 Go 骨架

```go
// internal/app/webtab.go（草稿）
func (a *App) ensureWebView(tab *Tab) (*mygo.WebView, error) {
    if tab.webView != nil && !tab.webView.IsDestroyed() {
        return tab.webView, nil
    }
    if a.win == nil {                                   // render / 未挂窗口：不创建
        return nil, errors.New("no window")
    }
    v, err := a.win.NewWebView(mygo.WebViewOptions{
        URL:             tab.URL,
        BackgroundColor: a.palette.TerminalGroundHex(), // 用 CodeBay 深色底，防闪白
        Page: mygo.PageOptions{
            Session:       a.dshSession,               // mygo.NewSession("dsh")：cookie 独立且持久
            PreloadScript: dshPreload,                 // document start：深色 CSS / 隐藏侧栏兜底
            ContentRules:  a.dshRules,                 // 首帧 css-display-none
            TrustedOrigins: []string{"http://127.0.0.1:64078"},
        },
    })
    if err != nil { return nil, err }
    tab.webView = v
    v.OnDidFinishLoad(func() { tab.webLoading = false; a.post(func() {}) })
    v.OnDidFailLoad(func(e *mygo.LoadError) { tab.webErr = e.Error(); a.post(func() {}) })
    v.OnDidNavigate(func(url string) { tab.URL = url })
    v.OnPageTitleUpdated(func(e *mygo.TitleEvent) { tab.webTitle = e.Title; e.Prevent(); a.post(func() {}) })
    _ = v.Page().SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
        _ = v.Page().Eval("location.href = " + strconv.Quote(req.URL)) // 站内：留在本 view
        return nil                                                      // 站外：交给系统浏览器
    })
    return v, nil
}

func (a *App) webTabView(c *ui.Context, tab *Tab) {
    v, err := a.ensureWebView(tab)
    ui.Column(c).Fill().Children(func() {
        a.webBar(c, tab)                                 // 地址/加载/重试，高度 32-40
        a.card(ui.Column(c), a.terminalGround()).Grow(1).MinWidth(0).Children(func() {
            if err != nil || v == nil {
                a.webErrorCard(c, tab, err)              // 降级：文字 + 重试按钮
                return
            }
            ui.WebView(c, v).Fill().Radius(cardRadius)   // 洞随卡片圆角
        })
    })
    if v != nil && tab.ID == a.activeTab { v.Focus() }   // 只在激活时抢键盘
}
```

`WebViewOptions`/`PageOptions` 字段名以 `third_party/mygo/webview.go:34-54`、`page.go:296-392` 为准；`TitleEvent.Prevent()`、`LoadError.Error()` 见 `events.go` / `window.go`。

## 3. headless 约束：`make render` 会怎样

`cmd/render/main.go:13-27`：`state := app.New(); state.Reload(); state.ExpandForRender(...)` → `ui.Render(state.View, 1280, 820, 2)`。**全程没有 `mygo.NewWindow`，`a.win == nil`**——CodeBay 自己已经有这个信号：`internal/app/app.go:1343-1349` 在 `View()` 开头 `if a.win == nil { a.stateMu.Lock() … }`（headless harness 渲染时锁住状态），webview 的创建 guard 用同一个判断即可。

代码级行为：

| 场景 | 结果 | 证据 |
|---|---|---|
| `NewWebView` 在无 Content 的窗口 | `errNoContent` | `third_party/mygo/webview.go:57`、`:67-69` |
| `NewWebView` 在窗口销毁/未挂原生（`w.native == nil || w.conn == nil`） | 返回 `nil, errDestroyed`（`"mygo: window has been destroyed"`），**不是 panic** | `webview.go:62-84`、`window.go:1504` |
| 真窗口存在但用 `ui.Render` 无头渲染 | headless host 的 `platformWebView` 恒返回 nil → webview 不放置，不报错 | `ui/headless.go:205-208`、`ui/window.go:895-914`（只有真窗口 host 才 `PlaceWebViews`） |
| 元素带非 nil webview 但无头 | painter 仍挖洞 → PNG 里该区域全透明 | `ui/paint.go:305` `if e.webView != nil { p.hole(e) }`；实测像素 `rgba=(0,0,0,0)` |

**结论**：`make render` 不会炸，前提是按 §2.4 的 guard——`a.win == nil` 时不创建，渲染时 `if v != nil` 才 `ui.WebView`（注意 **typed-nil 坑**：把 `(*mygo.WebView)(nil)` 传给 `ui.WebView` 会得到非 nil 的接口值，`e.webView != nil` 成立、照样挖洞；必须 `if v != nil` 判断原始指针）。

**render 的用途**：只核对布局几何（洞的位置、卡片圆角、标签条、地址条高度），网页内容必须真窗口截图（§7）。

## 4. 交互风险

1. **焦点 / 键盘（最高风险）**：网页持键盘时，原生 surface 的 `keyDown:` 收不到（`internal/darwin/surface.go:1018-1056` 的 keyDown 在 surface 自己的 NSView 上），CodeBay `View()` 里 `c.Shortcut` 注册的 ⌘F/⌘K/⌘1..9/⌘\（`app.go:1356-1377`、`app.go:1308-1324`）**全部失效**；只有**菜单栏 accelerator** 仍生效（mygo e2e 已证明页面持键盘时菜单快捷键被菜单消费，`internal/e2e/webview_test.go:219-285`）。
   - 缓解：(a) 给关键动作加菜单项（Find、Sessions & Files、New Tab），菜单 accelerator 就能穿透；(b) 点击原生 UI 任意处会把 first responder 抢回 surface（`darwin/surface.go:823`），⌘1..9 随即恢复；(c) Tab 走到页面末尾自动越回原生 UI（`ui/webview.go:169-180`）；(d) 接受浏览器式行为。
2. **打洞与 clip/圆角**：洞按元素 contentBox 减 border/padding 内缩、radius 内缩（`ui/webview.go:195-209`）；placement 取 `intersect(rect, clip)`，被裁剪祖先裁掉 → 在滚动容器里放 webview 会正确缩洞。缺少 media/scroll 时不会自动重排，需每帧重绘（ui 本来就是每帧）。
3. **popover/菜单/dialog 盖在网页上**：由 mygo 保证（e2e `TestContentWindowWebView` 已验证：popover 盖页面时点 popover 不会穿透到页面）。CodeBay 的 palette/settings overlay（`app.go:1420-1422`）走同一层，可直接盖住网页。
4. **滚动**：`WebViewOptions.ScrollToContainer`（`webview.go:47-53`）默认 false（滚轮给页面，符合聊天 UI）；为 true 则滚原生容器，适合文档式内容。DSH 用默认。
5. **dock 遮挡 / 重排**：dock 是独立列（`dock.go:111-152`），中间列 `Grow(1).MinWidth(0)` 会随 dock 展开/收起重排；webview 每帧按新 rect 放置，无需手动 resize。风险是中间列被压到过窄（`MinWidth(0)`）——建议 web tab 激活时给卡片 `MinWidth(320)`。
6. **窗口大小变化**：同上，每帧 placement 更新。
7. **现成 drop-in 例子**：CodeBay 全仓**没有**任何 `NewWebView`/`ui.WebView` 使用（grep 无命中）；mygo examples 也没有 native-UI webview 示例（示例走 frontend page）。最接近的同类元素是 `third_party/mygo/plugins/terminal/view.go:36` 的 `terminal.View`（自绘 + `Focusable()` + `HandleInput`），以及 `ui.WebView` 的 mygo 单测 `webview_test.go:38-66`。**没有现成业务代码可抄，但 API 用法就是 §2.4 那 30 行。**

## 5. API 完备性（逐条：有/无 + 签名）

全部在 CodeBay 现成 fork（`replace github.com/egoist/mygo => ./third_party/mygo`，go.mod；fork 基于 mygo v0.7.4）里，**不需要升级或打补丁**：

| 需求 | 有/无 | 签名与位置 |
|---|---|---|
| 建 webview | ✅ | `func (w *Window) NewWebView(opts WebViewOptions) (*WebView, error)` — `third_party/mygo/webview.go:62` |
| 选项 | ✅ | `WebViewOptions{URL string; Page PageOptions; BackgroundColor string; Transparent bool; ScrollToContainer bool}` — `webview.go:34-54` |
| 元素放入 UI | ✅ | `func WebView(c *Context, v NativeWebView) Element` — `ui/api_gen.go:2701`（`NativeWebView = surface.WebView`，`ui/webview.go:14`） |
| 加载 URL | ✅ | `func (p *Page) LoadURL(rawURL string) error` — `window.go:1273`；另有 `LoadHTML/LoadFile/Reload/GoBack/GoForward` |
| 执行 JS | ✅ | `func (p *Page) Eval(code string) (any, error)` — `window.go:1521-1544`（结果 JSON 解码、await promise、不受页面 CSP 限制、语句需 `return`）；`EvalAs[T]` — `window.go:1550` 附近 |
| document-start 注入 | ✅ | `PageOptions.PreloadScript string` — `page.go:297-299`（+ `PreloadAllFrames` `:300-303`）；顺序 `[bridge, preferences, preload]` 由 `mygo_test.go:209-225` 锁定 |
| cookie 分区 | ✅ | `mygo.NewSession(name) *Session`（`session.go:34`，持久、同名同值）、`NewEphemeralSession()`、`PageOptions.Session *Session` — `page.go:374` |
| Cookies 读写 | ✅ | `Session.Cookies CookiesModule`，`List/Set/Delete/Clear` — `cookies.go:116-232` |
| 可信来源 | ✅ | `PageOptions.TrustedOrigins []string` — `page.go:304-309` |
| CSS 裁剪 | ✅ | `CompileContentRules(id, rules) (*ContentRules, error)` — `content_rules.go:81`；`PageOptions.ContentRules` — `page.go:366-368`（首帧生效）；`Page.SetContentRules` — `content_rules.go:129` |
| 导航事件 | ✅ | `OnWillNavigate/OnDidNavigate/OnDidFinishLoad/OnDidFailLoad/OnPageTitleUpdated/OnDOMReady/OnRenderProcessGone` — `window.go:1746-1780` |
| window.open 控制 | ✅ | `func (p *Page) SetWindowOpenHandler(fn func(WindowOpenRequest) *WindowOptions)` — `window.go:1575`（默认 http(s) 交给系统浏览器） |
| 页面内查找 | ✅ | `func (p *Page) FindInPage(text string, opts FindOptions) (FindResult, error)` — `find.go:36` |
| 页面截图 | ✅ | `func (v *WebView) CapturePage() ([]byte, error)` — `webview.go:149`（`Window.CapturePage` 不含网页，`window.go:1484-1500`） |
| 键盘 | ✅ | `func (v *WebView) Focus()` — `webview.go:134` |
| 跨平台检测 | ✅ | `mygo.WebViewAvailable()`（darwin `app.go:519`、linux `system.go:571`、windows `webview2.go:362`、web `web.go:217` 恒 false） |

## 6. 实施步骤与风险清单

### 6.1 步骤

1. `session.go`：Tab 加字段 + `IsWeb()` + `Sessions.OpenWeb`（照 `AddBlank`）。**先不做持久化**（不写 `tabs.json`，规避 Swift 兼容）。
2. `terminal.go`：`terminalView` 顶部 web 分支（`tabStrip` 之后、空状态之前）；`tabItem` 图标。
3. 新建 `webtab.go`：`ensureWebView`（§2.4）+ `webTabView` + 地址条/错误卡；`BackgroundColor` 取 CodeBay 深色底。
4. `app.go`：`dropBlankTabs`/`ensureBlankTab` 加 `!IsWeb()`；命令面板加「打开 DSH 会话」（`palette.go:106-128` 的 `paletteCommands` 加一条，`run` 里 `OpenWeb`）。
5. 主题/裁剪：`PreloadScript` 设深色背景 + 隐藏侧栏兜底；`ContentRules` 首帧隐藏侧栏（选择器待 DSH 侧给）；`mygo.NewSession("dsh")` 放 App 初始化（`app.go:262` `NewSessions` 附近）。
6. 焦点/降级：激活时 `v.Focus()`；`WebViewAvailable()` 为 false 或 `NewWebView` 报错时显示错误卡并回落到终端标签。
7. 验证：`make build`（必须）、`make test`、`make render`（几何）；真窗口截图（网页内容）；`MYGO_E2E=1 go test ./internal/e2e` 回归 mygo 侧。
8. 后续（可选）：`tabs.json` 持久化 kind/url（先确认 Swift 客户端 `JSONDecoder` 忽略未知键）、菜单项补齐 Find/New Tab。

### 6.2 对既有流程的影响

- **`make build`**：新增代码只走现有依赖，无新依赖、无 cgo；构建时间不变（本机实测 `make build` 6.6s）。
- **`make test`**：`internal/app` 的单测若构造 `Tab` 必须补 `Kind` 默认值（零值 = terminal，向后兼容）；`dropBlankTabs`/`ensureBlankTab` 的现有用例（若有）仍通过。
- **`make render`**：按 §3 的 guard 不会炸；新增 web tab 不会出现在 render 输出里（render 不打开 web tab），只有显式 `render` 钩子想画 web tab 时才需要占位卡。
- **二进制体积**：CodeBay 现在没有任何 webview 使用，`NewWebView` 会引入 `internal/darwin/webview` 等实现。mygo AGENTS.md 要求量体积（`examples/hello` 基线），**接入前后各跑一次 `go tool mygo build` 记录 app 大小**（当前 41.6 MB），这是本项目硬规则。

### 6.3 风险清单

| 风险 | 影响 | 缓解 |
|---|---|---|
| 网页持键盘时 CodeBay 快捷键失效 | 中（体验割裂） | 加菜单项（accelerator 穿透）、点击原生 UI 抢回、接受浏览器式 |
| 主题不一致（CodeBay 深色 / 系统浅色 → 页面浅色） | 中 | PreloadScript/ContentRules 强制深色；或让 DSH 接受主题参数（DSH 侧结论） |
| 首帧闪白 | 中 | `WebViewOptions.BackgroundColor` + PreloadScript 设 `documentElement` 背景（实测无闪白） |
| 页面侧栏隐藏依赖 DOM 结构 | 中 | content rule 用稳定 selector；DSH 侧最好出「无壳」路由 |
| `dropBlankTabs` 误关 web tab | 高（数据丢失感） | §1.2 的 `!IsWeb()`，必须有单测 |
| Linux/Windows 缺运行时依赖 | 高（跨平台时） | `WebViewAvailable` + 错误卡降级；Linux 需 WebKitGTK，Windows 需 WebView2 Runtime |
| typed-nil 传给 `ui.WebView` | 低（画洞不崩溃） | 渲染处 `if v != nil` 判原始指针 |
| 多 webview 同窗 | 低（未实测） | 第一版一窗一 web tab；切 tab 靠自动隐藏（§2.2） |

## 7. 验证结果

**真窗口 demo**（独立 module `/tmp/codebay-webview-demo`，`replace` 指向本仓库 fork，`GOTOOLCHAIN=auto CGO_ENABLED=0 go build`；系统 go 是 1.26.3，仓库要 1.27.3，必须 `GOTOOLCHAIN=auto`，与 Makefile 一致）：

| 验证项 | 结果 | 证据 |
|---|---|---|
| 窗口里显示 HTTP 页面 | ✅ | `/tmp/codebay-webview-window-loaded.png`（1100×760@2x：40pt 原生标题行 + 页面同窗） |
| 显示 DSH 的 401 页（`http://127.0.0.1:64078/`） | ✅ | `did-navigate`/`did-finish-load` 日志；`CapturePage` 出图 `/tmp/codebay-webview-dsh-401.png`（"dsh web authentication required; …"） |
| `Page.Eval` 注入 JS | ✅ | 注入的 `div#injected_from_go` 出现在上面那张截图里 |
| content rule 只显示中栏 | ✅ | Eval 返回 `{"sidebarDisplay":"none","sidebarWidth":0}`；截图里页面无侧栏 |
| 首帧不闪白（页面延迟 3s） | ✅ | t+1.5s 截图 `/tmp/codebay-webview-window-flash.png`：网页区域均匀深色 |
| 无头渲染截不到网页 | ✅ | `/tmp/codebay-webview-headless-hole.png`，该区域像素 `rgba=(0,0,0,0)` |
| 原生快捷键在 surface 持键盘时生效 | ✅ | t=2.5s 前台=demo 发 ⌘J，日志 `[shortcut] cmd+j reached the native UI` |
| 页面持键盘时原生快捷键失效 | ⚠️ 仅代码级 | t=9.5s 前台被其它 app 抢走，交互负例未复现；依据 `darwin/surface.go:1018-1056` + e2e 的 Tab/菜单结论 |

**mygo GUI e2e**（本机可直接跑，权威）：`MYGO_E2E=1 GOTOOLCHAIN=auto go test ./internal/e2e -run 'TestContentWindowWebView$|TestContentWindowWebViewTab$|TestContentWindowWebViewEditMenu$' -v` → 3 个全 PASS（2.057s）：webview 在 Content 窗口、点击命中、popover 盖页面不穿透、Tab 进出页面、页面持键盘时 Edit 菜单作用在页面上。

**编译**：`make build` 退出码 0（darwin/arm64 1.3s 编译 + 51ms 签名 + 4.8s dmg，总 6.6s；`build/darwin-arm64/CodeBay Go.app` 41.6 MB）。`build/`、`.build-helpers/` 在 .gitignore，不污染 git status。

### 未验证项

1. 带 token 的真实 DSH 会话页（只有 401 页；SPA 路由/WebSocket/长列表在 WKWebView 的表现未测）。
2. Linux / Windows 真机（仅有代码与依赖结论）。
3. 多 webview 同窗并存/切换（只读代码，未双开实测）。
4. 中文 IME 输入与候选窗定位。
5. 页面持键盘时快捷键失效的交互复现（见上表）。
6. 接入后二进制体积增量（未测，需按 §6.2 补）。
7. 真机 `make render` 在「web tab 激活」状态下的输出（未加 tab，仅按代码推断只会出洞）。
