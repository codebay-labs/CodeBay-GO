package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestHostProgressTextLocalesAndSizes(tst *testing.T) {
	old := uiLanguage()
	defer setUILanguage(old)
	p := protocol.HostUploadProgress(.48, 1048576, 7178320)
	legacy := protocol.HostProgress{Frac: p.Frac, Step: p.Step}
	for _, lang := range []string{"zh-Hans", "en"} {
		setUILanguage(lang)
		want := t("正在上传远端组件 · 1.0 MiB / 6.8 MiB（待校验）", "Uploading remote component · 1.0 MiB / 6.8 MiB (unverified)")
		for _, x := range []protocol.HostProgress{p, legacy} {
			if got := hostProgressText(x); got != want {
				tst.Fatalf("%s got %q want %q", lang, got, want)
			}
		}
	}
	for _, tc := range []struct {
		bytes int64
		want  string
	}{{0, "0 B"}, {1023, "1023 B"}, {1024, "1.0 KiB"}, {1048575, "1.0 MiB"}, {1 << 40, "1.0 TiB"}, {1 << 60, "1.0 EiB"}} {
		if got := hostProgressBytes(tc.bytes); got != tc.want {
			tst.Fatalf("%d: %s != %s", tc.bytes, got, tc.want)
		}
	}
	setUILanguage("zh-Hans")
	a := &remoteConnState{}
	a.setHostProgress(protocol.HostProgress{Phase: "future", Step: "future adapter stage /srv/name"})
	if strings.Contains(a.hostProgressText(), "future") || !strings.Contains(a.hostProgressDetail(), "future adapter stage /srv/name") {
		tst.Fatal("unknown raw diagnostic lost or leaked into summary")
	}
}

func TestSSHProgressLocalizedAcrossProjectAndTaskUI(tst *testing.T) {
	old := uiLanguage()
	defer setUILanguage(old)
	root, pr := dockTestRepo(tst)
	a := dockTestApp(tst, pr, root)
	host := "fixture-remote"
	a.projectList = append(a.projectList, projects.Project{ID: "remote-localization", Remote: host, Name: "Localization fixture", Path: "/srv/fixture"})
	a.navigate(workspace.Projects)
	a.uiSt().machineHost = host
	a.remoteBoots = map[string]*remoteBoot{host: {done: make(chan struct{})}}
	started := time.Now().Add(-20 * time.Second).Truncate(time.Millisecond)
	p := protocol.HostUploadProgress(.48, 1048576, 7178320)
	p.StartedAtMS = started.UnixMilli()
	a.applyHostStatus(host, protocol.HostStatus{Host: host, Attempt: 4, State: protocol.HostStateConnecting, Connecting: true, Progress: p})
	a.bgTaskState().open = true
	setUILanguage("zh-Hans")
	tt := ui.NewTester(a.View, 1280, 820)
	for _, lang := range []string{"zh-Hans", "en"} {
		setUILanguage(lang)
		tt.Frame()
		tt.Frame()
		want := t("正在上传远端组件 · 1.0 MiB / 6.8 MiB（待校验）", "Uploading remote component · 1.0 MiB / 6.8 MiB (unverified)")
		if !tt.HasText(want) {
			tst.Fatalf("%s project/task UI missing %q: %v", lang, want, tt.Texts())
		}
		// The actual terminal/footer component and task manager are independently
		// exercised rather than inferring both from the project row's text.
		components := ui.NewTester(func() {
			ui.Current().SetTheme(a.palette.Theme())
			a.bindUIContext()
			a.machineConnectionRow(projectMachine{host: host})
			a.remoteProgressFooterItemFor(host)
			a.workspaceFooterBar()
			a.bgTasksOverlay()
		}, 1100, 680)
		components.Frame()
		components.Frame()
		count := 0
		for _, text := range components.Texts() {
			if strings.Contains(text, want) {
				count++
			}
		}
		if count < 3 {
			tst.Fatalf("%s machine/footer/task text occurrences=%d: %v", lang, count, components.Texts())
		}
		for _, raw := range tt.Texts() {
			if strings.Contains(raw, "staged 1048576 / 7178320 bytes") {
				tst.Fatalf("raw wire step leaked in UI: %q", raw)
			}
		}
		tasks := a.remoteBackgroundTasks()
		if len(tasks) != 1 || tasks[0].Detail != want || !tasks[0].StartedAt.Equal(started) {
			tst.Fatalf("%s task %+v", lang, tasks)
		}
		_, detail, _, _ := a.channelRemoteStatus(host)
		if detail != want {
			tst.Fatalf("member machine detail %q", detail)
		}
	}
	// The older daemon event produces the same UI without changing language.
	raw, _ := json.Marshal(hostProgressPayload{Host: host, Attempt: 4, Frac: .48, Step: p.Step, StartedAtMS: started.UnixMilli()})
	a.applyHostEvent(protocol.Event{Type: protocol.EventHostProgress, Payload: raw})
	if len(a.remoteBackgroundTasks()) != 1 || !a.remoteBackgroundTasks()[0].StartedAt.Equal(started) {
		tst.Fatal("old event reset clock")
	}
	// Terminal event removes the connecting task, even with only the phase.
	raw, _ = json.Marshal(hostProgressPayload{Host: host, Attempt: 4, Phase: protocol.HostPhaseReady, Frac: 1})
	a.applyHostEvent(protocol.Event{Type: protocol.EventHostProgress, Payload: raw})
	if len(a.remoteBackgroundTasks()) != 0 {
		tst.Fatal("terminal progress reintroduced task")
	}
}

func TestHostFailureSummaryPreservesDiagnosticAcrossLanguages(tst *testing.T) {
	old := uiLanguage()
	defer setUILanguage(old)
	raw := "remote daemon upgrade blocked: existing remote daemon did not retire gracefully on vm121; /srv/codebay-go"
	a := &App{}
	a.applyHostStatus("vm121", protocol.HostStatus{Host: "vm121", Attempt: 1, State: protocol.HostStateFailed, Error: &protocol.HostError{Reason: "daemon_unreachable", Message: raw}})
	for _, lang := range []string{"zh-Hans", "en"} {
		setUILanguage(lang)
		_, got := a.remoteConnection("vm121")
		want := t("远端服务暂无法安全升级，请查看连接日志。", "The remote daemon cannot be upgraded safely yet; check the connection log.")
		if got != want {
			tst.Fatalf("%s got %q", lang, got)
		}
		detail := a.remoteFailureDetail("vm121")
		if !strings.Contains(detail, raw) {
			tst.Fatalf("raw diagnostic not preserved: %s", detail)
		}
	}
	setUILanguage("zh-Hans")
	for _, tc := range []struct{ reason, raw, want string }{{"connect_failed", "SSH master failed: connection refused", "SSH 连接被拒绝，请检查线路和端口。"}, {"daemon_unreachable", "context deadline exceeded", "连接主机超时。"}, {"upload_stalled", "raw", "远端组件上传已停滞，请检查连接后重试。"}, {"auth_required", "raw", "等待输入 SSH 密码"}, {"unknown", "new raw message", "连接主机失败，请查看连接日志。"}} {
		if got := hostErrorReasonText(tc.reason, tc.raw); got != tc.want {
			tst.Fatalf("%q => %q want %q", tc.raw, got, tc.want)
		}
		if !strings.Contains(hostErrorDetail(tc.reason, tc.raw), tc.raw) {
			tst.Fatalf("lost original %q", tc.raw)
		}
	}
}

func TestSSHOperationFailureTaskAndResourceSummary(tst *testing.T) {
	old := uiLanguage()
	defer setUILanguage(old)
	setUILanguage("zh-Hans")
	raw := "SSH server could not open the SFTP subsystem /srv/fixture"
	err := &protocol.Error{Code: protocol.CodeHostUnavailable, Message: raw, Data: map[string]any{"reason": "sftp_unavailable"}}
	reason := hostOperationReason(err)
	data := &panelData{err: err.Error(), errReason: reason}
	a := &App{palette: Light()}
	id := a.startBgTask("SSH fixture", "", 0, nil)
	a.finishBgTask(id, bgTaskFailed, "", err.Error(), reason)
	a.bgTaskState().open = true
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.palette.Theme())
		a.bindUIContext()
		a.fileRowsView(projects.Project{ID: "fixture", Remote: "fixture"}, data)
		a.bgTasksOverlay()
	}, 900, 600)
	for _, lang := range []string{"zh-Hans", "en"} {
		setUILanguage(lang)
		tt.Frame()
		tt.Frame()
		want := t("远端文件传输通道（SFTP）不可用。", "The remote file transfer channel (SFTP) is unavailable.")
		if data.errorSummary() != want || hostOperationErrorText(err) != want || !strings.Contains(data.errorDetail(), raw) || !tt.HasText(want) {
			tst.Fatalf("%s resource/task summary not rendered: %+v %v", lang, data, tt.Texts())
		}
		for _, x := range tt.Texts() {
			if strings.Contains(x, raw) {
				tst.Fatal("raw SSH diagnostic leaked into summary")
			}
		}
	}
}
