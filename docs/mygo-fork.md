# MyGo 本地副本（third_party/mygo）

`go.mod` 里有一条：

```
replace github.com/egoist/mygo => ./third_party/mygo
```

副本基于 **MyGo v0.7.4**，打了两类补丁：一是**让同一个终端会话在两个窗口里同时渲染**
（主窗口的标签 + Agent 悬浮窗）；二是**窗口圆角支持运行时修改**，让贴边的胶囊能做到
「朝外一侧直角、朝屏幕内一侧圆角」。上游把视图状态挂在终端上（单视图模型），窗口圆角
又是创建期选项，这两个都做不到。

## 补丁一：终端多视图（`plugins/terminal`）

| 位置 | 上游 | 这里 |
|---|---|---|
| `Terminal.v *view` | 一个终端一个视图 | `views map[ui.Services]*view`，按窗口的服务句柄区分 |
| `Terminal.draw atomic.Pointer[func()]` | 重绘只通知最后挂上的窗口 | `draws []func()` 订阅列表，屏幕变化通知每个窗口 |
| `viewResize` | 用当前视图的网格 | `largestGrid` 取所有视图里最大的网格，窄面板不会把 PTY 挤窄 |
| `HoveredLink` | 读单视图 | 遍历各视图，取指针下真正悬停链接的那个 |

另外 `*_test.go` 里的 `term.v` 改为经 `t.testView()` 读取（测试辅助函数）。

## 补丁二：运行时窗口圆角（`window.go`、`internal/platform`、各后端）

| 位置 | 上游 | 这里 |
|---|---|---|
| `platform.Window` | 只有创建期的 `WindowOptions.CornerRadius` | 新增 `SetCornerRadius(radius int)` |
| `mygo.Window` | — | `SetCornerRadius` 公开方法，任意 goroutine 安全 |
| darwin | — | 复用 `roundContent`；半径为 0 时去掉 `masksToBounds`，保住阴影形状 |
| linux / windows / web | — | 空实现（GTK 与 DWM 自己处理圆角，页面无窗口边框） |
| `internal/fake` | — | 记在 `Window.CornerRadius` 上，供测试断言 |

为什么需要它：macOS 上视图层的 `layer.masksToBounds` 会把内容裁到窗口圆角，视图自己画
的直角会被窗口裁回圆角。所以悬浮窗在胶囊态把窗口圆角设为 0，由视图按边画圆角。

### 为什么必须改在这层

`Terminal` 的公开 API 没有「读取带样式的格点屏幕」和「挂第二个视图并订阅重绘」。
在 app 层自建视图只能退化成 `Snapshot()` 再喂给另一个终端实例，那又变成两份状态、
两条同步链路 —— 正是要避免的。

## 升级 MyGo 时

1. 用新版覆盖 `third_party/mygo`（保留本文件的说明）；
2. 按上表重新打一遍这四处补丁；
3. 跑 `go test ./plugins/terminal/`，其中 `multiview_test.go` 守住这次的目标：
   - `TestTwoViewsKeepTheirOwnSize`：两个窗口各留各的尺寸
   - `TestGridFollowsTheWidestView`：网格跟最宽的视图走，窄面板挤不动它
   - `TestRedrawReachesEveryView`：屏幕变化通知到每个窗口

## 上游同步建议

这四处都可以提给上游（多视图是通用需求），合入后删掉 `replace` 即可。
