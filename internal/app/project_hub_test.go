package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/settings"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func TestProjectHubMachines(tst *testing.T) {
	root, pr := dockTestRepo(tst)
	a := dockTestApp(tst, pr, root)
	a.projectList = append(a.projectList,
		projects.Project{ID: "s1", Remote: "vm121", Name: "Remote A", Path: "/srv/a"},
		projects.Project{ID: "s2", Remote: "orb", Name: "Remote B", Path: "/srv/b"},
		projects.Project{ID: "s3", Remote: "vm121", Name: "Remote C", Path: "/srv/" + strings.Repeat("long/", 30)},
	)
	groups := projectMachines(a.projectList)
	if len(groups) != 3 || groups[0].host != "" || groups[1].host != "orb" || groups[2].host != "vm121" || len(groups[2].items) != 2 {
		tst.Fatalf("machines: %+v", groups)
	}
	a.navigate(workspace.Projects)
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	if tt.HasText("Remote A") || !tt.HasText(pr.Name) {
		tst.Fatal("default machine must be local")
	}
	if err := tt.Click("vm121"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Remote A") || tt.HasText("Remote B") || a.activeProject != pr.ID {
		tst.Fatal("machine filter failed")
	}
	tt.Key(ui.Cmd, ui.KeyB)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !a.railCollapsed || tt.HasText("orb") || !tt.HasText("Remote A") {
		tst.Fatal("collapse failed")
	}
	tt.Key(ui.Cmd, ui.KeyB)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if a.railCollapsed || !tt.HasText("orb") {
		tst.Fatal("expand failed")
	}
	for _, width := range []int{700, 1100, 1280} {
		tt := ui.NewTester(a.View, float32(width), 1100)
		tt.Frame()
		tt.Frame()
		if slices.Contains(tt.Texts(), "切换") || tt.HasText("当前项目") || tt.HasText("多台机器如何协作？") {
			tst.Fatalf("unexpected clutter: %v", tt.Texts())
		}
		left, l := tt.Find("Remote A")
		right, r := tt.Find("Remote C")
		if !l || !r || (width == 700 && left.Y >= right.Y) || (width > 700 && left.Y != right.Y) || right.X+right.W > float32(width) {
			tst.Fatalf("width %d: %v %v", width, left, right)
		}
	}
	tt = ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	if err := tt.Click("配置指南"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("多台机器如何协作？") {
		tst.Fatal("missing guide")
	}
	if err := tt.Click("关闭"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("添加项目"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("SSH  ·  vm121") || tt.HasText("项目在哪里？") || !a.uiSt().remoteOpen || a.uiSt().setHost != "vm121" || a.activeProject != pr.ID {
		tst.Fatal("unexpected machine or project")
	}
}

func TestProjectHubSavedHost(tst *testing.T) {
	store := settings.Open(filepath.Join(tst.TempDir(), "settings.json"))
	a := &App{settingsStore: store}
	if got := a.machines(); len(got) != 1 || got[0].host != "" {
		tst.Fatal("missing local machine")
	}
	for _, host := range []string{"", "-bad", "user@", "host:70000", "a b"} {
		if a.addMachine(host) == nil {
			tst.Fatalf("accepted %q", host)
		}
	}
	const host = "dev@box:2222"
	for range 2 {
		if err := a.addMachine(host); err != nil {
			tst.Fatal(err)
		}
	}
	doc, err := store.Load()
	if err != nil {
		tst.Fatal(err)
	}
	b := &App{settingsValues: doc.Values}
	if groups := b.machines(); len(groups) != 2 || groups[1].host != host || len(groups[1].items) != 0 {
		tst.Fatalf("missing or duplicated empty host: %v", groups)
	}
	b.remoteMaps()
	b.remoteStates[host] = &remoteConnState{connecting: true}
	if label, _ := b.machineStatus(host); label != t("连接中…", "Connecting…") {
		tst.Fatal(label)
	}
	b.remoteStates[host] = &remoteConnState{err: "failed"}
	if label, _ := b.machineStatus(host); label != t("连接失败", "Connection failed") {
		tst.Fatal(label)
	}
	b.remotes[host] = &remoteBackend{host: host}
	if label, _ := b.machineStatus(host); label != t("已连接", "Connected") {
		tst.Fatal(label)
	}
}

func TestProjectHubRecentSessions(tst *testing.T) {
	root, pr := dockTestRepo(tst)
	a := dockTestApp(tst, pr, root)
	other := projects.Project{ID: "other", Name: "Second", Path: root + "-other"}
	remote := projects.Project{ID: "server", Name: "Server", Remote: "box", Path: "/srv"}
	a.projectList = append(a.projectList, other, remote)
	now := time.Now()
	a.sessions[pr.ID] = []agentsession.AgentSession{
		{ID: "older", Title: "Review", LastActiveAt: now.Add(-time.Hour)},
		{ID: "newer", Title: "Review", LastActiveAt: now},
		{ID: "chan:hidden", Title: "Hidden topic", LastActiveAt: now},
		{ID: "blank", LastActiveAt: now},
	}
	a.sessions[other.ID] = []agentsession.AgentSession{{ID: "another", Title: "Review", LastActiveAt: now.Add(-time.Minute)}}
	a.sessions[remote.ID] = []agentsession.AgentSession{{ID: "remote", Title: "Remote only", LastActiveAt: now}}
	rows, dates := a.machineRecent(a.machines()[0].items)
	if len(rows) != 2 || rows[0].session.ID != "newer" || rows[1].project.ID != other.ID || len(dates) != 2 {
		tst.Fatalf("unexpected sessions: %+v", rows)
	}
	a.navigate(workspace.Projects)
	for _, w := range []int{700, 1280} {
		tt := ui.NewTester(a.View, float32(w), 820)
		tt.Frame()
		tt.Frame()
		if tt.HasExactText("最近话题") || tt.HasExactText("Recent topics") || tt.HasText("Remote only") || tt.HasText("Hidden topic") {
			tst.Fatalf("recent topics section should not render: %v", tt.Texts())
		}
		if !tt.HasText("最近话题 · ") && !tt.HasText("Last topic · ") {
			tst.Fatalf("missing project card last activity: %v", tt.Texts())
		}
		if err := tt.Click("box"); err != nil {
			tst.Fatal(err)
		}
		tt.Frame()
		if !tt.HasText("Server") || tt.HasText("Remote only") || tt.HasText("Review") {
			tst.Fatal("project cards did not follow selected machine")
		}
		a.uiSt().machineHost = ""
	}
}

func TestProjectHubEditAndDisableMachine(tst *testing.T) {
	root, pr := dockTestRepo(tst)
	a := dockTestApp(tst, pr, root)
	store := settings.Open(filepath.Join(tst.TempDir(), "settings.json"))
	a.settingsStore = store
	doc, err := store.Load()
	if err != nil {
		tst.Fatal(err)
	}
	a.settingsValues = doc.Values
	a.projectList = append(a.projectList, projects.Project{
		ID: "rem-1", Name: "Remote App", Remote: "cem", Path: "/srv/app",
	})
	if err := a.addMachine("cem"); err != nil {
		tst.Fatal(err)
	}
	if err := a.addMachine("vm121"); err != nil {
		tst.Fatal(err)
	}
	// Duplicate host must be rejected when editing.
	if err := a.editMachine("cem", "vm121", "Dup", true); err == nil {
		tst.Fatal("expected duplicate SSH target error")
	}
	// Renaming display name & host migrates project Remote and settings.
	if err := a.editMachine("cem", "cem-new", "生产排查机", true); err != nil {
		tst.Fatal(err)
	}
	if a.machineDisplayName("cem-new") != "生产排查机" {
		tst.Fatalf("display name not saved: %q", a.machineDisplayName("cem-new"))
	}
	if got := a.projectList[len(a.projectList)-1].Remote; got != "cem-new" {
		tst.Fatalf("project Remote not migrated: %q", got)
	}
	// Disabling clears connecting state and blocks ensureRemoteBackend.
	a.remoteMaps()
	a.remoteStates["cem-new"] = &remoteConnState{connecting: true}
	if err := a.setMachineEnabled("cem-new", false); err != nil {
		tst.Fatal(err)
	}
	if !a.isMachineDisabled("cem-new") {
		tst.Fatal("expected machine to be disabled")
	}
	if busy, _ := a.remoteConnection("cem-new"); busy {
		tst.Fatal("expected connecting flag to be cleared on disable")
	}
	if label, _ := a.machineStatus("cem-new"); label != t("已停用", "Disabled") {
		tst.Fatalf("unexpected disabled status: %q", label)
	}
	if _, err := a.ensureRemoteBackend("cem-new"); err != errMachineDisabled {
		tst.Fatalf("expected errMachineDisabled, got %v", err)
	}

	// Verify UI shows disabled state, enable toggle, and edit dialog.
	a.uiSt().machineHost = "cem-new"
	a.navigate(workspace.Projects)
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	if !tt.HasText("生产排查机") || !tt.HasText(t("已停用", "Disabled")) {
		tst.Fatalf("expected disabled machine UI; texts=%v", tt.Texts())
	}
	if err := tt.RightClick("生产排查机"); err != nil {
		tst.Fatalf("machine list has no context menu: %v; texts=%v", err, tt.Texts())
	}
	if err := tt.ChooseMenuItem(t("编辑机器", "Edit machine")); err != nil {
		tst.Fatalf("open edit machine dialog: %v; menu=%v", err, tt.Menu())
	}
	tt.Frame()
	if !a.uiSt().machineOpen || a.uiSt().machineEditHost != "cem-new" || !tt.HasText(t("编辑远程机器", "Edit remote machine")) {
		tst.Fatalf("edit machine dialog did not open properly: open=%v editHost=%q texts=%v", a.uiSt().machineOpen, a.uiSt().machineEditHost, tt.Texts())
	}
	if err := tt.Click(t("保存", "Save")); err != nil {
		tst.Fatalf("save edit machine dialog: %v", err)
	}
	tt.Frame()
	if a.uiSt().machineOpen {
		tst.Fatal("expected edit machine dialog to close after save")
	}
	// Re-enable via button on connection row.
	if err := tt.Click(t("启用", "Enable")); err != nil {
		tst.Fatalf("click enable button: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if a.isMachineDisabled("cem-new") {
		tst.Fatal("expected machine to be re-enabled")
	}
}

func TestParseSSHConfigHosts(tst *testing.T) {
	sshDir := filepath.Join(tst.TempDir(), ".ssh")
	if err := os.MkdirAll(filepath.Join(sshDir, "conf.d"), 0o755); err != nil {
		tst.Fatal(err)
	}
	config := strings.Join([]string{
		"# Host commented-out",
		"Host cc cem  # primary aliases",
		"    HostName 10.0.0.1",
		"",
		"Host *",
		"    HostName wildcard",
		"",
		"Host=vm121",
		"    HostName 10.0.0.2",
		"",
		`Include "conf.d/extra"`,
	}, "\n")
	if err := os.WriteFile(filepath.Join(sshDir, "config"), []byte(config), 0o644); err != nil {
		tst.Fatal(err)
	}
	extra := strings.Join([]string{
		"Host extra cc",
		"Include ../config",
		"Host *.internal !jump",
	}, "\n")
	if err := os.WriteFile(filepath.Join(sshDir, "conf.d", "extra"), []byte(extra), 0o644); err != nil {
		tst.Fatal(err)
	}
	want := []string{"cc", "cem", "extra", "vm121"}
	if got := parseSSHConfigHosts(filepath.Join(sshDir, "config")); !slices.Equal(got, want) {
		tst.Fatalf("parseSSHConfigHosts = %v, want %v", got, want)
	}
}

func TestMachineDialogSSHConfigChips(tst *testing.T) {
	home := tst.TempDir()
	tst.Setenv("HOME", home)
	tst.Setenv("USERPROFILE", home)
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o755); err != nil {
		tst.Fatal(err)
	}
	config := "Host cc cem\nHost vm121\nHost *\n"
	if err := os.WriteFile(filepath.Join(sshDir, "config"), []byte(config), 0o644); err != nil {
		tst.Fatal(err)
	}
	root, pr := dockTestRepo(tst)
	a := dockTestApp(tst, pr, root)
	a.navigate(workspace.Projects)
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	if err := tt.Click(t("添加机器", "Add machine")); err != nil {
		tst.Fatalf("open add machine dialog: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if !a.uiSt().machineOpen {
		tst.Fatal("add machine dialog did not open")
	}
	for _, host := range []string{"cc", "cem", "vm121"} {
		if !tt.HasExactText(host) {
			tst.Fatalf("missing SSH config chip %q; texts=%v", host, tt.Texts())
		}
	}
	if tt.HasExactText("*") {
		tst.Fatal("wildcard Host must not render as a chip")
	}
	if err := tt.Click("vm121"); err != nil {
		tst.Fatalf("click vm121 chip: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if a.uiSt().machineDraft != "vm121" {
		tst.Fatalf("machineDraft = %q, want vm121", a.uiSt().machineDraft)
	}
	btn, ok := tt.AccessNamed(t("添加并连接", "Add and connect"))
	if !ok || btn.Disabled {
		tst.Fatalf("submit button not enabled: ok=%v disabled=%v", ok, btn.Disabled)
	}
}
