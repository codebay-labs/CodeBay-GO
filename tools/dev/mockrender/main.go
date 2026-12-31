package main

import (
	"flag"
	"fmt"
	"image"
	"image/png"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/app"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/localdaemon"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

var outDir = flag.String("out", "docs/images", "directory to write PNGs into")

func main() {
	flag.Parse()
	must(os.MkdirAll(*outDir, 0o755))

	// Fixed, synthetic scratch root so paths in screenshots stay readable and no
	// real project, agent session or channel data is ever touched.
	root := "/tmp/codebay-mock"
	must(os.RemoveAll(root))
	home := filepath.Join(root, "home")
	data := filepath.Join(root, "data")
	projectDir := filepath.Join(root, "Harbor")
	for _, dir := range []string{home, data, projectDir} {
		must(os.MkdirAll(dir, 0o755))
	}
	defer os.RemoveAll(root)
	must(os.Setenv("HOME", home))
	must(os.Setenv("CODEBAY_DATA_DIR", data))
	// On Linux DataDir appends a product folder; resolve it through paths.
	must(os.MkdirAll(paths.DataDir(), 0o755))

	writeProject(projectDir)
	initGit(projectDir)
	seedSettings()
	seedProject(projectDir)
	sessions := seedChannels(projectDir)

	state := app.New()
	daemon := localdaemon.New()
	defer daemon.Close()
	state.SetLocalRPC(daemon.Call)
	state.Reload()
	state.ForceLightForRender()
	state.ForceLanguageForRender("zh-Hans")
	if !state.ExpandForRender("Harbor") {
		log.Fatal("mockrender: Harbor project was not loaded")
	}
	// ExpandForRender kicks off the project scan; let it finish before seeding
	// sessions, or the empty local scan overwrites them.
	time.Sleep(1200 * time.Millisecond)
	state.SeedSessionsForRender("harbor", sessions)

	// Agent: ACP conversation beside the split diff with a review annotation.
	state.SetModeForRender(0)
	state.OpenAgentForRender(projectDir)
	state.ConfigureAgentSplitForRender()
	time.Sleep(500 * time.Millisecond)
	writePNG("agent-workbench.png", ui.Render(state.View, 1280, 820, 2))

	// Editor: file tree, syntax highlighting, LSP-aware editor and a Go file.
	state.SetModeForRender(1)
	state.ExpandTreeFolderForRender("internal")
	state.ExpandTreeFolderForRender("internal/login")
	state.ExpandTreeFolderForRender("internal/orders")
	state.ExpandTreeFolderForRender("internal/api")
	state.ExpandTreeFolderForRender("docs")
	state.OpenFileForRender("internal/orders/retry.go")
	time.Sleep(1900 * time.Millisecond)
	writePNG("editor-lsp.png", ui.Render(state.View, 1280, 820, 2))

	// Git: staged/unstaged/untracked groups, commit form and file history.
	state.OpenWorkbenchForRender()
	time.Sleep(2400 * time.Millisecond)
	writePNG("git-workbench.png", ui.Render(state.View, 1280, 820, 2))

	// Channels: topic conversation, role badges, tools and guardrails.
	state.OpenChannelsForRender("ch-harbor", "t-retry")
	time.Sleep(900 * time.Millisecond)
	writePNG("channels-collab.png", ui.Render(state.View, 1280, 820, 2))
}

func writePNG(name string, img *image.RGBA) {
	path := filepath.Join(*outDir, name)
	file, err := os.Create(path)
	must(err)
	must(png.Encode(file, img))
	must(file.Close())
	log.Printf("mockrender: wrote %s", path)
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func text(lines ...string) string {
	return strings.Join(lines, "\n") + "\n"
}

func writeFiles(dir string, files map[string]string) {
	for rel, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		must(os.MkdirAll(filepath.Dir(path), 0o755))
		must(os.WriteFile(path, []byte(body), 0o644))
	}
}

func writeProject(dir string) {
	writeFiles(dir, map[string]string{
		"go.mod": text("module example.com/harbor", "", "go 1.23"),
		"README.md": text(
			"# Harbor",
			"",
			"Harbor is a fictional gateway service used to generate synthetic CodeBay Go screenshots.",
		),
		"docs/architecture.md": text(
			"# Harbor 架构说明",
			"",
			"- HTTP 入口：internal/api",
			"- 订单回调与重试：internal/orders",
			"- 登录与令牌刷新：internal/login",
		),
		"cmd/harbor/main.go": text(
			"package main",
			"",
			"import (",
			"\t\"log\"",
			"\t\"net/http\"",
			"",
			"\t\"example.com/harbor/internal/api\"",
			")",
			"",
			"func main() {",
			"\thandler := &api.CallbackHandler{}",
			"\tlog.Fatal(http.ListenAndServe(\":8080\", handler))",
			"}",
		),
		"internal/login/login.go": text(
			"package login",
			"",
			"import (",
			"\t\"context\"",
			"\t\"errors\"",
			"\t\"time\"",
			")",
			"",
			"var ErrLoginFailed = errors.New(\"login failed\")",
			"",
			"type Client struct {",
			"\tendpoint string",
			"\ttimeout  time.Duration",
			"}",
			"",
			"func NewClient(endpoint string) *Client {",
			"\treturn &Client{endpoint: endpoint, timeout: 5 * time.Second}",
			"}",
			"",
			"func (c *Client) doLogin(ctx context.Context) error {",
			"\tif err := ctx.Err(); err != nil {",
			"\t\treturn err",
			"\t}",
			"\treturn nil",
			"}",
			"",
			"func (c *Client) Login(ctx context.Context) error {",
			"\treturn c.doLogin(ctx)",
			"}",
		),
		"internal/orders/retry.go": text(
			"package orders",
			"",
			"import (",
			"\t\"context\"",
			"\t\"time\"",
			")",
			"",
			"type Delivery struct {",
			"\tOrderID string",
			"\tAttempt int",
			"}",
			"",
			"func NextBackoff(attempt int) time.Duration {",
			"\treturn time.Duration(attempt) * time.Second",
			"}",
			"",
			"func Retry(ctx context.Context, d *Delivery) error {",
			"\tselect {",
			"\tcase <-ctx.Done():",
			"\t\treturn ctx.Err()",
			"\tdefault:",
			"\t}",
			"\td.Attempt++",
			"\ttime.Sleep(NextBackoff(d.Attempt))",
			"\treturn nil",
			"}",
		),
		"internal/api/handler.go": text(
			"package api",
			"",
			"import (",
			"\t\"encoding/json\"",
			"\t\"net/http\"",
			")",
			"",
			"type CallbackHandler struct{}",
			"",
			"func (h *CallbackHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {",
			"\tif r.Method != http.MethodPost {",
			"\t\thttp.Error(w, \"method not allowed\", http.StatusMethodNotAllowed)",
			"\t\treturn",
			"\t}",
			"\tw.Header().Set(\"Content-Type\", \"application/json\")",
			"\t_ = json.NewEncoder(w).Encode(map[string]string{\"status\": \"ok\"})",
			"}",
		),
		"internal/api/middleware.go": text(
			"package api",
			"",
			"import \"net/http\"",
			"",
			"func withRequestID(next http.Handler) http.Handler {",
			"\treturn http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {",
			"\t\tif id := r.Header.Get(\"X-Request-ID\"); id != \"\" {",
			"\t\t\tw.Header().Set(\"X-Request-ID\", id)",
			"\t\t}",
			"\t\tnext.ServeHTTP(w, r)",
			"\t})",
			"}",
		),
	})
}

func runGit(dir string, args ...string) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Harbor Dev",
		"GIT_AUTHOR_EMAIL=dev@harbor.example",
		"GIT_COMMITTER_NAME=Harbor Dev",
		"GIT_COMMITTER_EMAIL=dev@harbor.example",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		log.Fatalf("mockrender: git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func initGit(dir string) {
	runGit(dir, "init", "-b", "main")
	runGit(dir, "config", "user.name", "Harbor Dev")
	runGit(dir, "config", "user.email", "dev@harbor.example")
	runGit(dir, "add", ".")
	runGit(dir, "commit", "-m", "chore: bootstrap harbor gateway")

	// Second commit: request tracing middleware.
	writeFiles(dir, map[string]string{
		"internal/api/handler.go": text(
			"package api",
			"",
			"import (",
			"\t\"encoding/json\"",
			"\t\"net/http\"",
			")",
			"",
			"type CallbackHandler struct{}",
			"",
			"func (h *CallbackHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {",
			"\tw.Header().Set(\"X-Request-ID\", requestID(r))",
			"\tif r.Method != http.MethodPost {",
			"\t\thttp.Error(w, \"method not allowed\", http.StatusMethodNotAllowed)",
			"\t\treturn",
			"\t}",
			"\tw.Header().Set(\"Content-Type\", \"application/json\")",
			"\t_ = json.NewEncoder(w).Encode(map[string]string{\"status\": \"ok\"})",
			"}",
			"",
			"func requestID(r *http.Request) string {",
			"\tif id := r.Header.Get(\"X-Request-ID\"); id != \"\" {",
			"\t\treturn id",
			"\t}",
			"\treturn \"req-local\"",
			"}",
		),
	})
	runGit(dir, "add", "internal/api/handler.go")
	runGit(dir, "commit", "-m", "feat(api): propagate request id through callbacks")

	// Third commit: exponential retry helper.
	writeFiles(dir, map[string]string{
		"internal/orders/retry.go": text(
			"package orders",
			"",
			"import (",
			"\t\"context\"",
			"\t\"time\"",
			")",
			"",
			"type Delivery struct {",
			"\tOrderID string",
			"\tAttempt int",
			"}",
			"",
			"func NextBackoff(attempt int) time.Duration {",
			"\tif attempt < 1 {",
			"\t\tattempt = 1",
			"\t}",
			"\tbackoff := time.Second << (attempt - 1)",
			"\tif backoff > 30*time.Second {",
			"\t\treturn 30 * time.Second",
			"\t}",
			"\treturn backoff",
			"}",
			"",
			"func Retry(ctx context.Context, d *Delivery) error {",
			"\td.Attempt++",
			"\ttimer := time.NewTimer(NextBackoff(d.Attempt))",
			"\tdefer timer.Stop()",
			"\tselect {",
			"\tcase <-ctx.Done():",
			"\t\treturn ctx.Err()",
			"\tcase <-timer.C:",
			"\t\treturn nil",
			"\t}",
			"}",
		),
	})
	runGit(dir, "add", "internal/orders/retry.go")
	runGit(dir, "commit", "-m", "feat(orders): add exponential backoff helper")

	// Working tree: unstaged login retry fix, staged callback edit, untracked test.
	writeFiles(dir, map[string]string{
		"internal/login/login.go": text(
			"package login",
			"",
			"import (",
			"\t\"context\"",
			"\t\"errors\"",
			"\t\"time\"",
			")",
			"",
			"var ErrLoginFailed = errors.New(\"login failed\")",
			"",
			"type Client struct {",
			"\tendpoint string",
			"\ttimeout  time.Duration",
			"}",
			"",
			"func NewClient(endpoint string) *Client {",
			"\treturn &Client{endpoint: endpoint, timeout: 5 * time.Second}",
			"}",
			"",
			"func (c *Client) doLogin(ctx context.Context) error {",
			"\tif err := ctx.Err(); err != nil {",
			"\t\treturn err",
			"\t}",
			"\treturn nil",
			"}",
			"",
			"func (c *Client) Login(ctx context.Context) error {",
			"\tfor attempt := 0; attempt < 3; attempt++ {",
			"\t\tif err := c.doLogin(ctx); err == nil {",
			"\t\t\treturn nil",
			"\t\t}",
			"\t\ttime.Sleep(time.Duration(1<<attempt) * 200 * time.Millisecond)",
			"\t}",
			"\treturn ErrLoginFailed",
			"}",
		),
		"internal/login/login_test.go": text(
			"package login",
			"",
			"import (",
			"\t\"context\"",
			"\t\"testing\"",
			")",
			"",
			"func TestLoginRetries(t *testing.T) {",
			"\tc := NewClient(\"https://login.example\")",
			"\tif err := c.Login(context.Background()); err != nil {",
			"\t\tt.Fatalf(\"login failed: %v\", err)",
			"\t}",
			"}",
		),
		"internal/api/handler.go": text(
			"package api",
			"",
			"import (",
			"\t\"encoding/json\"",
			"\t\"net/http\"",
			")",
			"",
			"type CallbackHandler struct{}",
			"",
			"func (h *CallbackHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {",
			"\tw.Header().Set(\"X-Request-ID\", requestID(r))",
			"\tif r.Method != http.MethodPost {",
			"\t\thttp.Error(w, \"method not allowed\", http.StatusMethodNotAllowed)",
			"\t\treturn",
			"\t}",
			"\tif key := r.Header.Get(\"Idempotency-Key\"); key == \"\" {",
			"\t\thttp.Error(w, \"missing idempotency key\", http.StatusBadRequest)",
			"\t\treturn",
			"\t}",
			"\tw.Header().Set(\"Content-Type\", \"application/json\")",
			"\t_ = json.NewEncoder(w).Encode(map[string]string{\"status\": \"ok\"})",
			"}",
			"",
			"func requestID(r *http.Request) string {",
			"\tif id := r.Header.Get(\"X-Request-ID\"); id != \"\" {",
			"\t\treturn id",
			"\t}",
			"\treturn \"req-local\"",
			"}",
		),
		"docs/order-retry.md": text(
			"# 订单回调重试约定",
			"",
			"- 首次等待 1s，每次失败翻倍，最长 30s。",
			"- 回调必须携带 Idempotency-Key，重复消息直接返回已处理。",
		),
	})
	runGit(dir, "add", "internal/api/handler.go")
}

func seedSettings() {
	agents := make([]any, 0, 12)
	for _, kind := range []string{"claudeCode", "codex", "openCode", "deepSeek", "antigravity", "omp"} {
		agents = append(agents, kind, map[string]any{"kind": kind, "isEnabled": true})
	}
	_, err := settings.Open(paths.SettingsFile()).Patch(map[string]any{
		"autoScan":          false,
		"language":          "zh-Hans",
		"appearance":        "light",
		"lastProjectID":     "harbor",
		"agentSetupOffered": true,
		"agents":            agents,
	})
	must(err)
}

func seedProject(projectDir string) {
	now := time.Now()
	err := projects.Open(paths.ProjectsFile()).Add(projects.Project{
		ID:           "harbor",
		Name:         "Harbor",
		Path:         projectDir,
		CreatedAt:    now,
		LastOpenedAt: &now,
	})
	must(err)
}

func seedChannels(projectDir string) []agentsession.AgentSession {
	now := time.Now()
	store, err := channels.Open(paths.ChannelsDB())
	must(err)
	defer store.Close()

	member := func(id, handle, display, agentKind string, kind channels.MemberKind, roleKind channels.RoleKind, remote, dir, role, persona string, skills ...string) channels.Member {
		return channels.Member{
			ID:          id,
			Handle:      handle,
			DisplayName: display,
			AgentKind:   agentKind,
			Kind:        kind,
			RoleKind:    roleKind,
			Remote:      remote,
			WorkDir:     dir,
			Role:        role,
			Persona:     persona,
			Skills:      skills,
			Enabled:     true,
		}
	}
	members := []channels.Member{
		member("m-dev", "dev", "开发主力", "deepSeek", channels.MemberExec, channels.RoleDev, "",
			projectDir,
			"负责本机编译、回归测试与问题定位",
			"改完代码后先跑对应模块测试，再说明改动与风险。",
			"go-test", "code-review"),
		member("m-remote", "remote-dev", "远端开发", "claudeCode", channels.MemberExec, channels.RoleDev, "gpu-box",
			"/srv/harbor",
			"负责远端仓库实现与回调重试改造",
			"在远端工作区改代码，产出补丁前先确认幂等与取消语义。",
			"go-test", "sql-query"),
		member("m-review", "review", "评审", "openCode", channels.MemberJudge, channels.RoleReview, "",
			projectDir,
			"只读评审，不直接改代码",
			"优先检查边界条件、接口约定与回归测试覆盖。",
			"code-review"),
		member("m-docs", "docs", "文档设计", "codex", channels.MemberDesign, channels.RoleDesign, "",
			projectDir,
			"负责架构、接口与前端设计文档",
			"把设计结论写成可落地的文档，并标注接口字段与验收口径。",
			"architecture", "api-design"),
	}

	topics := []channels.Topic{
		{
			ID:            "t-retry",
			Title:         "订单重试与幂等改造",
			Kind:          channels.TopicFeature,
			Status:        channels.TopicOpen,
			Description:   "回调投递改为指数退避，并保证重复消息幂等。",
			DoneMeans:     "重复回调不会重复扣减库存；重试可取消且最长等待 30 秒。",
			VerifyCommand: "go test ./internal/orders ./internal/login",
			Verify: channels.Verify{
				State:    channels.VerifyPass,
				ExitCode: 0,
				Output:   "ok  example.com/harbor/internal/orders  0.012s\nok  example.com/harbor/internal/login  0.008s",
				Command:  "go test ./internal/orders ./internal/login",
				At:       now.Add(-3 * time.Minute),
			},
		},
		{
			ID:          "t-login",
			Title:       "登录失败重试退避",
			Kind:        channels.TopicBug,
			Status:      channels.TopicOpen,
			Description: "补充失败两次后成功的自动化测试。",
		},
		{
			ID:          "t-api",
			Title:       "回调接口字段命名约定",
			Kind:        channels.TopicGeneral,
			Status:      channels.TopicResolved,
			Description: "统一回调字段与错误码命名。",
		},
	}

	_, err = store.CreateChannel(channels.Channel{
		ID:           "ch-harbor",
		ProjectKey:   "Harbor",
		Name:         "Harbor 研发",
		Description:  "Harbor 网关的需求、评审与发布协作",
		LeadMemberID: "m-dev",
		MaxAutoHops:  6,
		Members:      members,
		Topics:       topics,
	})
	must(err)

	_, err = store.AddPolicy(policy.Rule{
		ChannelID: "ch-harbor",
		Remote:    "gpu-box",
		Deny:      policy.CapBuild,
		Match:     "编译 / 构建 / 跑测试",
		Why:       "远端机器内存和 CPU 小，构建容易卡死",
		Reroute:   "dev",
	})
	must(err)
	_, err = store.AddPolicy(policy.Rule{
		ChannelID: "ch-harbor",
		Deny:      policy.CapInstall,
		Match:     "安装依赖 / 修改系统环境",
		Why:       "依赖统一由构建机安装，不在开发机写环境",
		Reroute:   "dev",
	})
	must(err)

	msgs := []channels.Message{
		{
			ChannelID:  "ch-harbor",
			TopicID:    "t-retry",
			SenderType: channels.SenderUser,
			SenderName: "产品负责人",
			Source:     channels.SourceCodeBayUI,
			Status:     channels.MessageDone,
			Text:       "把订单回调的重试改成指数退避，并补上幂等校验；改完先跑订单与登录模块的测试。",
			Mentions:   []string{"remote-dev"},
			CreatedAt:  now.Add(-14 * time.Minute),
		},
		{
			ChannelID:    "ch-harbor",
			TopicID:      "t-retry",
			SenderType:   channels.SenderMember,
			SenderID:     "m-remote",
			SenderName:   "远端开发",
			SenderHandle: "remote-dev",
			SenderKind:   "claudeCode",
			SenderRemote: "gpu-box",
			Source:       channels.SourceCodeBayUI,
			Status:       channels.MessageDone,
			Text:         "已读完 `internal/orders/retry.go` 与 `internal/api/handler.go`。现有重试是固定间隔，而且回调没有幂等键；我先补退避与上下文取消，再把幂等键落到请求入口。",
			Tools: []channels.ToolSummary{{
				CallID: "call-read", Name: "Read", Kind: "read", Status: "completed",
				Detail: "internal/orders/retry.go",
			}},
			CreatedAt: now.Add(-11 * time.Minute),
		},
		{
			ChannelID:    "ch-harbor",
			TopicID:      "t-retry",
			SenderType:   channels.SenderMember,
			SenderID:     "m-review",
			SenderName:   "评审",
			SenderHandle: "review",
			SenderKind:   "openCode",
			Source:       channels.SourceCodeBayUI,
			Status:       channels.MessageDone,
			Text:         "注意 30 秒上限后要返回可重试错误，让上层继续入队。另外接口文档里的 `retry_after` 字段需要同步更新。",
			Mentions:     []string{"docs"},
			CreatedAt:    now.Add(-8 * time.Minute),
		},
		{
			ChannelID:    "ch-harbor",
			TopicID:      "t-retry",
			SenderType:   channels.SenderMember,
			SenderID:     "m-docs",
			SenderName:   "文档设计",
			SenderHandle: "docs",
			SenderKind:   "codex",
			Source:       channels.SourceCodeBayUI,
			Status:       channels.MessageDone,
			Text:         "收到，我会在 `docs/order-retry.md` 补上退避公式、最大间隔和回调幂等键说明。",
			Mentions:     []string{"remote-dev"},
			CreatedAt:    now.Add(-5 * time.Minute),
		},
		{
			ChannelID:    "ch-harbor",
			TopicID:      "t-retry",
			SenderType:   channels.SenderMember,
			SenderID:     "m-dev",
			SenderName:   "开发主力",
			SenderHandle: "dev",
			SenderKind:   "deepSeek",
			Source:       channels.SourceCodeBayUI,
			Status:       channels.MessageDone,
			Text:         "本地回归已跑通：`go test ./internal/orders ./internal/login` 全部通过。等文档更新后我做最后确认。",
			Tools: []channels.ToolSummary{{
				CallID: "call-test", Name: "Run go test", Kind: "execute", Status: "completed",
				Command: "go test ./internal/orders ./internal/login",
				Output:  "ok  example.com/harbor/internal/orders  0.012s\nok  example.com/harbor/internal/login  0.008s",
			}},
			CreatedAt: now.Add(-2 * time.Minute),
		},
	}
	for _, msg := range msgs {
		_, err := store.AppendMessage(msg)
		must(err)
	}

	// Synthetic transcripts so every seeded session row reads as live.
	sessionDir := filepath.Join(filepath.Dir(paths.DataDir()), "mock-sessions")
	must(os.MkdirAll(sessionDir, 0o755))
	type seed struct {
		id, title string
		agent     agentsession.AgentKind
		age       time.Duration
		count     int
	}
	seeds := []seed{
		{"session-orders", "订单回调重复消费排查", agentsession.DeepSeek, 12 * time.Minute, 8},
		{"session-auth", "网关鉴权中间件重构", agentsession.ClaudeCode, 2 * time.Hour, 14},
		{"session-api", "补充 OpenAPI 字段说明", agentsession.Codex, 5 * time.Hour, 6},
		{"session-login", "登录重试退避方案", agentsession.OpenCode, 26 * time.Hour, 11},
		{"session-cache", "清理过期缓存任务", agentsession.Antigravity, 3 * 24 * time.Hour, 4},
	}
	out := make([]agentsession.AgentSession, 0, len(seeds))
	for _, item := range seeds {
		path := filepath.Join(sessionDir, item.id+".json")
		must(os.WriteFile(path, []byte(fmt.Sprintf("{\"id\":%q,\"title\":%q}\n", item.id, item.title)), 0o644))
		fileURL := agentsession.FileURLForPath(path)
		count := item.count
		out = append(out, agentsession.AgentSession{
			ID:           item.id,
			Agent:        item.agent,
			ProjectID:    "harbor",
			Title:        item.title,
			LastActiveAt: now.Add(-item.age),
			MessageCount: &count,
			FileURL:      &fileURL,
			RawMeta:      map[string]string{},
		})
	}
	return out
}
