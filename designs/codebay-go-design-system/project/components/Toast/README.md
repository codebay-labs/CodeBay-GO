# Toast · 反馈

错误 toast：右下角 overlay，Raised 底 + Edge 边 + Red 错误文本 + 「关闭」按钮。

## 使用指南

消费者需要提供：错误消息字符串（运行时错误原文，如 SQLite 的「attempt to write a readonly database (8)」）与关闭回调。toast 为临时 overlay，关闭即消失；同一时间仅展示一条。

## 精确规格与源路径

- 源：`internal/app/app.go:1773-1785`。Overlay Fill、JustifyEnd、AlignItemsEnd、Padding16；行 MaxWidth520、Padding(10,14)、r8、Raised 底、border1 Edge、Gap8；错误文本 12 Red Grow；「关闭」= 默认 ui.Button（`third_party/mygo/ui/widgets.go:152-181`：13px、Padding(6,14)、r8、Surface 底、Separator 边）。
- 错误文案为运行时 SQLite 错误示例（源码无此字面量），结构按源码。

手写 1:1 复刻自上述路径，非自动同步。

## 对比度说明（保留源码原值）

light 主题 Red #ff3b30 / Raised #f5f5f7 ≈ 3.2:1（12px 错误文本，低于 4.5:1，按源码保留）。
