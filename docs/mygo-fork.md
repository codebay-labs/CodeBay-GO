# MyGo 本地副本（third_party/mygo）

`go.mod` 里有一条：

```
replace github.com/egoist/mygo => ./third_party/mygo
```

副本基于 **MyGo v0.7.4**，只为一件事打补丁：**让同一个终端会话在两个窗口里同时渲染**
（主窗口的标签 + Agent 悬浮窗）。上游把视图状态挂在终端上，是单视图模型，两个窗口
同时画会有三处互相踩踏。

## 打了什么补丁

全部在 `plugins/terminal`：

| 位置 | 上游 | 这里 |
|---|---|---|
| `Terminal.v *view` | 一个终端一个视图 | `views map[ui.Services]*view`，按窗口的服务句柄区分 |
| `Terminal.draw atomic.Pointer[func()]` | 重绘只通知最后挂上的窗口 | `draws []func()` 订阅列表，屏幕变化通知每个窗口 |
| `viewResize` | 用当前视图的网格 | `largestGrid` 取所有视图里最大的网格，窄面板不会把 PTY 挤窄 |
| `HoveredLink` | 读单视图 | 遍历各视图，取指针下真正悬停链接的那个 |

另外 `*_test.go` 里的 `term.v` 改为经 `t.testView()` 读取（测试辅助函数）。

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
