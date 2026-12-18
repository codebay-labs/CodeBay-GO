# CodeBay-GO 代码智能提示改造方案

> 目标：在保持 Go 原生客户端**轻量、低内存、本地优先、零本地模型体积膨胀**的前提下，通过“确定性 LSP 增强 + 零向量 AI 上下文工程 + 交互体验升级”，将 CodeBay-GO 的代码智能提示体验拉齐至主流 AI IDE（Cursor / Trae）的核心水准。

---

## 一、设计原则与非目标

- **不做重型向量语义索引（Embedding + Vector DB）**：外部 ACP Agent（Claude Code / Codex / OpenCode）自带实时工具检索；对 FIM / NES 代码补全而言，LSP 诊断、跨文件编辑轨迹和邻近 Tab 片段等确定性上下文的信噪比远高于模糊语义召回，且无额外计费、无源码全仓上传隐患、不膨胀安装包体积。
- **优先盘活已有基础设施**：`internal/lsp` 已内置 25 种语言服务器且写好了 `SignatureHelp`、`CodeActions`、`AdditionalTextEdits` 协议解析；`internal/completion` 已具备 FIM + NES 自动路由、防抖、缓存与熔断。优先把“已写好但未接通”和“小改动大收益”的环节打通。
- **单事务可撤销**：任何自动导入、Quick Fix、NES 改写必须包在同一次 `state.Buffer.Transact` 中，确保一次 `⌘Z` 完整回退。

---

## 二、分阶段路线图总览

| 阶段 | 优先级 | 核心改造内容 | 主要涉及文件 | 预期收益 |
| --- | --- | --- | --- | --- |
| **Phase 0** | P0 | **SSH 远程 LSP 稳定性治理**：僵尸连接自动剔除与重连、远程 `PATH`/Fallback/`GOTOOLCHAIN` 补齐、启动前保活 SSH Master；中长期下沉至远程 `codebay-go --daemon` | `internal/app/{lsp.go,lsp_remote.go,remote.go}`、`internal/lsp/{client.go,servers.go}` | 根治远程 SSH 下 LSP 频繁启动失败、休眠断连后永久假死的问题 |
| **Phase 1** | P0 | AI 补全上下文升级：LSP 诊断注入 + Project 级编辑历史 + 邻近 Tab 片段（Jaccard） | `internal/completion/{prompt.go,context.go,config.go}`、`internal/app/{completion.go,lsp.go,reader_tabs.go}` | 显著降低 API 幻觉，跨文件改名/改签名可连贯预测 |
| **Phase 2** | P0 | LSP 三个“临门一脚”：函数签名浮窗（Signature Help）+ 补全自动导入（`AdditionalTextEdits`）+ 行内快捷修复（Quick Fix `⌘.`） | `internal/app/{lsp.go,editor_fixes.go,reader_actions.go}`、`internal/lsp/{client.go,parse.go}` | 直接拉齐日常编码高频体验，消除保存前手动修 import 的割裂感 |
| **Phase 3** | P1 | 补全交互与延迟优化：NES 行内 Diff 预览、逐词接受（`⌘→`）、消除 NES→FIM 串行双倍等待、原地 `⌘K` Inline Edit | `internal/app/completion.go`、编辑器浮层组件 | 多行改写所见即所得，体感延迟明显下降 |
| **Phase 4** | P2 | 中长期演进：跨行/跨文件 Tab Jump、LSP Snippet 占位符跳转、Incremental `DidChange`、全局符号与 Inlay Hints | `internal/lsp/`、`internal/app/`、`mygo/ui/editor` | 深度对齐现代 IDE 语义能力与大文件流畅度 |

---

## 二·五、Phase 0（P0）：SSH 远程 LSP 稳定性治理

### 现有根因定位
1. **僵尸 Workspace 缓存死锁**：`lspWorkspaceFor`（`internal/app/lsp.go`）命中 `a.lspSpaces[key]` 时未检查 `client.Err() != nil`；SSH 通道断开或休眠唤醒后，`watchRemotePulse` 仅重连 `remoteBackend`，不清理失效的远程 `lspSpaces`，导致已有与新开 Tab 全部静默失效。
2. **远程非交互 Shell 环境残缺**：`remoteLSPCommand`（`internal/app/lsp_remote.go`）硬编码的 `PATH` 缺少 `/usr/local/go/bin`、`nvm`/`fnm`/`pnpm`/`conda`/`pyenv`/`linuxbrew` 等常见路径，漏传了本地 `Start()` 专门加上的 `GOTOOLCHAIN=auto`，且 `ResolveSpec` 未支持 `Fallback` 链（如远程有 `pylsp` 无 `pyright` 时直接失败）。
3. **裸 `ssh` 通道绕过连接保活与 Daemon**：`remoteLSPCommand` 直接用 `ControlMaster=no` 起 `ssh`，未先调用 `ensureSSHMaster`，`ControlPersist=600` 过期或首次打开文件时易超时/认证失败；且远程 `Initialize` 仅 20s、单次请求仅 4s。
4. **Monorepo 根目录写死**：远程模式跳过 `RootFor` 标记探测，直接用 `project.Path` 启动，子目录模块（如 `backend/go.mod`）容易索引失败。
5. **失败一次即永久锁定**：`ensureReaderLSP` 见到 `tab.lspHint != ""` 即直接返回，网络抖动导致的首轮失败不会自动重试。

### 短期快修（立即可落）
1. **连接健康检查与断线自动恢复**：
   - `lspWorkspaceFor` 命中缓存时校验 `workspace.client.Err() == nil`，已断开则从 `a.lspSpaces` 移除并重建。
   - 在 `reconnectRemote(host)` / `dropRemoteBackend(host)` 时，同步清理 `workspace.host == host` 的失效 LSP workspace，并对活跃 Tab 自动重新 `ensureReaderLSP`。
   - `readerCompletion` / `readerHover` / `readerDefinition` 捕获到连接已关闭错误时，自动触发对应 workspace 重建而非静默 `return`。
2. **远程启动环境与 Fallback 补全**：
   - 启动远程 LSP 前先调用 `ensureSSHMaster(ctx, host, budget)`，确保复用健康主连接。
   - 扩展 `remoteLSPCommand` 的 `PATH` 探测（覆盖 `/usr/local/go/bin`、nvm/fnm/pnpm、conda/pyenv、linuxbrew、mise/asdf），默认注入 `GOTOOLCHAIN=auto`。
   - 对带 `Fallback` 的 `ServerSpec`，远程脚本按链式探测 `command -v <primary> || command -v <fallback>`，缺失时返回明确的可安装提示。
3. **超时与重试策略**：
   - 远程模式 `Initialize` 超时放宽至 `45s`，`Completion` / `Hover` / `Definition` 超时放宽至 `8s`。
   - 区分“服务未安装（永久错误）”与“SSH 抖动/超时（瞬态错误）”，瞬态错误允许退避重试或点击状态栏一键重试。

### 中长期架构根治（推荐并入 P1/P2）
- **将远程 LSP 托管至远程 `codebay-go --daemon`**，通过现有 WebSocket 隧道做 JSON-RPC 转发：
  - 彻底摆脱裸 `ssh` exec 通道的断连、stdout 欢迎语污染与 `ControlMaster` 竞争问题；
  - 远程 daemon 可直接本地执行 `RootFor` 向上探测 `go.mod` / `tsconfig.json`，原生支持远程 Monorepo；
  - 本机休眠唤醒后，服务器上的 `gopls` / `rust-analyzer` 进程与索引保持热存活，重连即用。

---

## 三、Phase 1（P0）：AI 补全“零向量”上下文增强

### 1.1 LSP 诊断信息注入（Diagnostics → NES / FIM）

**现状问题**：`onLSPDiagnostics`（`internal/app/lsp.go`）只把诊断交给 `tab.state.SetDiagnostics` 画波浪线，AI 补全完全不知道当前文件哪里报错。

**改造方案**：
1. **缓存诊断快照**：在 `readerTab`（`internal/app/reader_tabs.go`）新增字段：
   ```go
   lspDiagnostics []lsp.Diagnostic
   ```
   在 `onLSPDiagnostics` 应用诊断时同步更新 `tab.lspDiagnostics`，关闭或停用 LSP 时置空。
2. **筛选与格式化**：在 `internal/completion/prompt.go` 新增诊断筛选函数 `RenderDiagnostics(diags []Diagnostic, cursorLine, radius, maxItems int) string`：
   - 仅保留光标上下 `±30` 行内的诊断（优先 `Error`，其次 `Warning`，忽略 `Hint`）。
   - 最多取 8 条，单条消息截断至 160 字符，格式紧凑：
     ```xml
     <diagnostics>
     line 42 [error] undefined: userID (gopls)
     line 45 [warning] unused variable: req (gopls)
     </diagnostics>
     ```
3. **接入 Prompt 与预算裁剪**：
   - 更新 `NESSystem` 简短说明 `<diagnostics>` 表示当前编译器/LSP 报错，优先修复与当前编辑相关的报错。
   - 改造 `NESUserWithin` 的 token 预算裁剪优先级（由高到低保留）：
     `<editable_region>` → `<diagnostics>` → `<recent_edits>` → `<related_files>` → `<file_context>`。

### 1.2 编辑历史提升为 Project 级（跨文件连贯预测）

**现状问题**：`completionTab.history` 挂在单个 Tab 上，修改 A 文件函数签名后切到 B 文件，NES 历史为空，无法感知刚刚的改动意图。

**改造方案**：
1. 在 `App` 结构体上新增项目级编辑历史表：
   ```go
   completionHistory map[string][]completion.Edit // key: projectID
   ```
2. 修改 `internal/app/completion.go` 中的 `appendCompletionEdit` 与 `completionEdits`：
   - 每次提交 burst（`commitCompletionBurst`）或接受补全（`acceptCompletion`）时，写入 `a.completionHistory[tab.projectID]`（上限仍为 `historyCap = 64`，带 `edit.Path` 相对路径）。
   - 构造 NES 请求时，读取当前项目最近的跨文件编辑记录（跳过被 `Privacy.Excluded` 命中的敏感文件）。
   - `completion.RenderHistory` 已自带 `--- <path> @@ line N @@` 头，天然支持多文件 diff 展示，无需大改格式。

### 1.3 邻近 Tab 片段提取（Neighboring Tabs + Jaccard 相似度）

**现状问题**：FIM 仅看当前文件前 120 / 后 40 行，NES 仅看当前文件局部窗口，引用同项目其他文件定义的类型/工具函数时容易产生幻觉。

**改造方案**：
1. 新建 `internal/completion/context.go`，实现纯内存毫秒级相关片段检索：
   - **候选来源**：同 `projectID` 下其他已打开、非二进制、非 `external`、且未被 `config.Excluded(path, size)` 排除的 `readerTab`（最多扫描最近活跃的 5 个 Tab）。
   - **切块与打分**：将候选文件按 30 行滑动窗口（步长 15 行）切块，提取标识符集合（`[A-Za-z_][A-Za-z0-9_]*`），与当前光标上下 20 行的标识符集合计算 **Jaccard 相似度**（过滤常见关键字）。
   - **预算控制**：取 Top 2–3 个高分片段（得分阈值 `>= 0.12`，总字符上限 `1200` 字符）。
2. **注入方式**：
   - **NES**：以 `<related_files>` 块放在 `<file_context>` 之前。
   - **FIM**：作为文件头注释块拼在 `FIMPrompt` 顶部（保留在 `PrefixChars` 之外的独立小预算，例如额外 800 字符），避免挤掉光标紧邻前缀。
3. **缓存键更新**：在 `completionCacheKey` 中纳入 `diagnostics` 与 `relatedFiles` 内容，避免上下文更新后命中旧缓存。

---

## 四、Phase 2（P0）：补齐 LSP 三个高频“临门一脚”

### 2.1 接入函数参数签名提示（Signature Help）

**现状问题**：`internal/lsp/client.go` 的 `Client.SignatureHelp` 和 `internal/lsp/parse.go` 的 `ParseSignature` 已写好，但 `internal/app` 零调用。

**改造方案**：
1. 在 `internal/app/lsp.go` 增加 `readerSignatureHelp(tab, state, offset)`：
   - 触发时机：输入 `(`、`,` 或手动快捷键（如 `⌘P` / `Ctrl+Shift+Space`）；光标移出括号对或按 `Esc` 时关闭。
   - 调用前先 `tab.syncDocument(text, version)` 确保服务端同步到刚输入的 `(` 或 `,`。
   - 异步调用 `client.SignatureHelp(ctx, uri, pos)`（超时 2s），校验 `Buffer.Version()` 未过期后更新当前 Tab 的签名状态。
2. **UI 展示**：
   - 复用 `ui.PopoverBase` 锚定到光标上方，展示 `Signature.Label`，对当前激活参数 `Signature.Parameter` 加粗/高亮着色，文档过长时折叠至 2 行。

### 2.2 补全自动导入（`AdditionalTextEdits`）与 `completionItem/resolve`

**现状问题**：`readerCompletion`（`internal/app/lsp.go`）构造 `editor.Completion` 时丢弃了 `item.AdditionalTextEdits`，补全未导入符号后不会自动添加 `import`。

**改造方案**：
1. **扩展补全项载体**：
   - 若 `editor.Completion` 支持携带自定义 `Payload` / 回调（或由 `App` 维护一份本次补全的 `[]lsp.CompletionItem` 索引映射），在用户确认选中第 `i` 项时取回原始 `lsp.CompletionItem`。
2. **按需 Resolve（兼容 tsserver / rust-analyzer / gopls）**：
   - 在 `internal/lsp/client.go` 补充 `ResolveCompletionItem(ctx, item)`（调用 `completionItem/resolve`）。
   - 当用户高亮或确认某个 `AdditionalTextEdits` 为空但服务端声明了 `completionProvider.resolveProvider` 的补全项时，按需 resolve 获取完整文档与 `AdditionalTextEdits`。
3. **事务应用**：
   - 在补全确认回调中，把主文本替换与 `AdditionalTextEdits` 合并，按文档末尾到开头的顺序在同一次 `state.Buffer.Transact` 中应用，并同步修正光标位置。

### 2.3 报错行内快捷修复（Quick Fix / `⌘.`）

**现状问题**：`editor_fixes.go` 只用 `textDocument/codeAction` 做了 `source.organizeImports`，报错波浪线处无法一键修复。

**改造方案**：
1. 在 `internal/app/editor_fixes.go` 新增 `requestQuickFixes(tab, state)`：
   - 快捷键 `⌘.`（同时加入右键菜单 `editorMenu`）。
   - 收集与当前光标所在行/选区重叠的 `tab.lspDiagnostics`，作为 `context.diagnostics` 传给 `client.CodeActions(ctx, uri, range, []string{"quickfix", "refactor.rewrite"})`（注意：需更新 `Client.CodeActions` 参数以允许传入真实 `diagnostics`，目前写死了空切片 `[]any{}`）。
2. **交互与执行**：
   - 弹出紧凑 Popover 列表（风格对齐 `usagesDialog`），回车或点击后通过 `applyWorkspaceEdit` 应用 `action.Edit`。

---

## 五、Phase 3（P1）：补全交互体验与延迟优化

### 3.1 NES 行内 Diff 预览与部分采纳

- **可视化**：在 `showCompletion` 中，除浅色行背景外，对 `pendingEdit` 做行内词级 diff（删除部分标淡红删除线，新增部分标淡绿/幽灵文本），让多行改写“所见即所得”。
- **细粒度按键（`bindCompletion`）**：
  - `Tab`：全量接受当前建议。
  - `⌘→`：仅接受幽灵文本的下一个词（仅对纯插入 `pending.start == pending.end` 或行内续写生效），接受后平滑更新剩余幽灵文本而不重新请求服务器。
  - `Esc`：忽略当前建议。

### 3.2 降低补全延迟与消除串行回退

- **避免 NES→FIM 串行双倍等待**：
  - `requestCompletion` 中，若 `ModeAuto` 选了 NES，适当收紧 NES 超时（如从 6s 降到 3.5s，或当 `JustAccepted` 触发时才允许更长等待）；若光标位于行尾且用户正在连续输入，优先走低延迟 FIM 而不是 NES。
- **专用快速补全模型解耦**：
  - `completion.Config.Model` 与 `FIMURL` 字段已存在，在 `Settings → AI / 补全` 界面中明确区分“对话/Agent 模型”与“低延迟补全模型”（推荐专用 FIM 端点或小参数快模型），并在状态栏/调试日志记录 P50 耗时与接受率，方便调优。

### 3.3 原地行内编辑（Inline Edit `⌘K`）

- 选中代码块（或空选区在当前行）按 `⌘K`，在选区上方弹出极简输入框，输入自然语言修改意图。
- 请求配置好的聊天模型返回修改后的片段，直接在编辑器中展示局部 Diff 预览，支持 `⌘Enter` 接受 / `Esc` 放弃，避免为小改动切去右侧 Agent 对话面板。

---

## 六、Phase 4（P2）：中长期演进（按需排期）

1. **跨行/跨文件 Tab Jump**：接受一次 NES 后，基于项目级 `recent_edits` 与 LSP `References` 定位下一个待改位置，在行号栏或行尾提示“按 Tab 跳转至第 X 行 / 文件 B”。
2. **LSP Snippet 支持**：在 `lsp.go` 开启 `"snippetSupport": true`，在编辑器层实现 `$1`/`$2`/`$0` Tabstop 跳转。
3. **LSP 增量同步（Incremental `DidChange`）**：将 `Client.DidChange` 从全量全文发送改为按 `editor.Edit` 区间增量发送，改善万行级大文件编辑流畅度。
4. **语义导航补全**：接入 `textDocument/documentSymbol`（文件大纲 `⌘⇧O`）、`workspace/symbol`（全仓符号跳转 `⌘T`）与 `textDocument/inlayHint`。

---

## 七、测试与验收标准

### 1. 单元测试
- `internal/completion/completion_test.go`：
  - 覆盖 `RenderDiagnostics` 的半径过滤、优先级排序与字符截断。
  - 覆盖 `NESUserWithin` 在超预算时按优先级逐级裁剪，绝不裁掉 `<editable_region>`。
  - 覆盖 `context.go` 的 Jaccard 相似度打分、敏感文件过滤与空/大文件边界情况。
- `internal/lsp/lsp_test.go`：
  - 覆盖 `CodeActions` 携带 `diagnostics` 的 JSON 序列化与 `completionItem/resolve` 解析。

### 2. 集成与真机验证
- `internal/app/lsp_completion_live_test.go`：
  - 基于 `gopls` 验证：输入 `fmt.Print(` 弹出参数签名提示；补全未导入包函数自动插入 `import` 且 `⌘Z` 一次撤销；未定义变量/类型错误处 `⌘.` 返回并应用 `quickfix`。
- **性能与隐私红线**：
  - 邻近 Tab 片段提取（含 5 个 1000 行文件）单次耗时 `< 2ms`，不阻塞 UI 线程。
  - 命中 `Privacy.ExcludeGlobs`（`.env*`、`*.pem`、`*secret*`）或超过 `MaxFileBytes` 的文件绝不进入邻近片段和项目级编辑历史。
  - `go test ./...` 与 `go vet ./...` 全部通过，安装包体积零增长。
