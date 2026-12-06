Agent 时间线卡片组：思考与工具过程组、任务计划、确认卡、改动条与工具状态的手写 1:1 预览。

## 使用指南

消费者需要提供：

- **过程组**：步骤数组（思考＝文本＋耗时；工具＝kind、标题、状态、耗时、命令、输出、diff、涉及文件），以及展开/折叠状态。头部文案「思考与工具 · N 步」；结论落地后自动折叠一次。
- **任务计划**：条目数组（status: completed / in_progress / pending ＋ 文本），进度「已完成/总数」。
- **确认卡**：kind（执行/读取/编辑…）、标题、命令、选项列表。allow 前缀的选项渲染为品牌底白字按钮，其余为默认按钮。
- **改动条**：文件数、总增/删行数；「查看改动」打开 Git 工作台。

颜色一律走 token（`--muted`、`--faint`、`--green`、`--red`、`--amber`、`--brand`、`--chip`、`--raised`、`--hairline` 等）。确认卡底色不是 token：`mix(surface, amber, .08)`，浅色 #fcf4f2、深色 #27211c，需按主题内联。等宽字体用 `--font-home-mono`（命令行）；过程组折叠箭头是 16×16 手绘 chevron（path `M6 4l4 4-4 4`，stroke 1.5，展开旋转 90°），不是图标资产。

状态标记：完成/失败/等待＝5px 圆点（green/red/amber）＋9.5px 文案；运行中＝「◐」字符（amber）＋「运行中」。计划行标记 ✓/▸/○（green/brand/faint）。

## 源路径

- internal/app/agentview.go:149-170（agentProcessGroup）、:360-374（agentThoughtCard）、:376-418（agentToolCard）、:420-438（agentToolStatus）、:440-456（agentDiffChip）、:458-480（agentFileChip）、:518-548（agentPlanCard）、:566-606（agentRequestCard）、:609-646（agentChangesBar）、:695-713（planMark/planColor）、:715-739（toolColor/toolStatusLabel）
- third_party/mygo/ui/collapsible.go:78-133（折叠头：gap4、pad 4px 8px 4px 2px、r8、hover ChipHover；面板 pad 4px 0、padStart 22）
- third_party/mygo/ui/widgets.go:152-181（按钮：pad 6px 14px、r8、border 1 Separator；外部改过底色的按钮不再响应 hover——allow 按钮悬停不变色）
- 演示数据来自 internal/app/agentrender.go:13-84 的渲染夹具（DeepSeek「修复登录重试」会话）。

手写 1:1 复刻自 internal/app/agentview.go，非自动同步。

## 对比度说明（保留源码原值）

以下颜色对低于 4.5:1，按源码保留：faint #a0a0a0/白 2.61、label #8e8e93/白 3.26、muted #777777/白 4.48、amber #d97757/白 3.12（确认卡标题）、red #ff3b30/白 3.55（−3）、green #2f9e44/#f5f5f7 3.16（+60）。深色主题下 muted/faint 均 ≥5.2，达标。
