package app

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/quota"
	"github.com/egoist/mygo/ui"
)

func TestSettingsWorkspacePagesRealReadOnlyData(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		theme := "light"
		if dark {
			theme = "dark"
		}
		tst.Run(theme, func(tst *testing.T) {
			settingsTestHome(tst)
			a := New()
			a.palette = Light()
			a.appearance = "light"
			if dark {
				a.palette = Dark()
				a.appearance = "dark"
			}
			a.setSettingsValues(map[string]any{})
			a.settingsOpen = true
			a.daemonState().snap = daemonSnapshot{Probed: true, Running: true, DaemonVersion: "2.0-test", AppVersion: "2.0-test", StartedAt: time.Now().Add(-time.Hour).Unix(), UpdatedAt: time.Now().Unix(), TerminalSessions: 2, AgentSessions: 3, ChannelRunning: 1}
			a.uiSt().meshTopology = &protocol.MeshTopology{Active: true, Online: 1, Copies: 1, Nodes: []protocol.MeshTopologyNode{{Local: true, Slot: 1, State: "online"}}}
			var reads atomic.Int32
			var starts atomic.Int32
			ps := a.pairingState()
			ps.snapshotFn = func(context.Context) (daemonPairingSnapshot, error) {
				reads.Add(1)
				return daemonPairingSnapshot{Running: true, State: "active", Payload: "SECRET_FIXTURE_PAYLOAD", Code: "SECRET_FIXTURE_CODE", ExpiresAt: "secret", RelayURL: "https://relay.example.com", Devices: []chatbridge.PairedDevice{{ID: "fixture-device", Peer: "Fixture phone"}}}, nil
			}
			ps.startFn = func(context.Context, int) (daemonPairingSnapshot, error) {
				starts.Add(1)
				return daemonPairingSnapshot{}, nil
			}
			q := a.quotaState()
			q.snapshots[""] = quota.SnapshotResult{UpdatedAt: time.Now().Unix(), Providers: []quota.ProviderSnapshot{
				{ID: quota.KindClaude, Kind: quota.KindClaude, Name: "Fixture quota", Status: quota.StatusOK, Windows: []quota.QuotaWindow{{Label: "5h", UsedPercent: 42, ResetAt: time.Now().Add(time.Hour).Unix()}}, Tokens: map[string]quota.TokenSummary{"today": {Period: "today", Messages: 2, InputTokens: 200, OutputTokens: 100, TopModels: []quota.ModelUsage{{Model: "fixture-model", Tokens: 300}}}}},
				{ID: quota.KindCodex, Kind: quota.KindCodex, Name: "Second fixture", Status: quota.StatusOK, Windows: []quota.QuotaWindow{{Label: "5h", UsedPercent: 18, ResetAt: time.Now().Add(time.Hour).Unix()}}},
			}}
			m := a.bgTaskState()
			m.tasks = []*bgTask{{ID: "fixture", Title: "Fixture task", StartedAt: time.Now(), Status: bgTaskRunning, Progress: .4}}
			m.events = []bgEvent{{ID: 1, Source: "Fixture", Title: "Fixture error", Timestamp: time.Now(), Level: bgEventError}}
			m.pushNotice(noticeTarget{kind: noticeFailure}, "Fixture notification", "Fixture issue", true)
			a.navigateSettingsPage(settingsPageIndex("daemon"))
			tt := ui.NewTester(a.settingsWindowView, 1060, 720)
			tt.SetDark(dark)
			settle := func() { tt.Frame(); tt.Advance(200 * time.Millisecond); tt.Frame() }
			capture := func(key string) {
				if dir := os.Getenv("CODEBAY_WORKSPACE_SETTINGS_CAPTURE"); dir != "" {
					f, e := os.Create(filepath.Join(dir, key+"-"+theme+".png"))
					if e != nil {
						tst.Fatal(e)
					}
					if e = png.Encode(f, tt.Image()); e != nil {
						f.Close()
						tst.Fatal(e)
					}
					f.Close()
				}
			}
			for _, tc := range []struct{ key, want string }{{"daemon", "2.0-test"}, {"mesh", t("组网拓扑", "Mesh topology")}, {"pairing", "Fixture phone"}, {"quota", "42%"}, {"tasks", "Fixture task"}, {"inbox", "Fixture notification"}} {
				a.navigateSettingsPage(settingsPageIndex(tc.key))
				settle()
				if tc.key == "pairing" {
					waitUntil(tst, tt, func() bool { return tt.HasText(tc.want) }, "read-only device snapshot")
				}
				if !tt.HasText(tc.want) {
					tst.Fatalf("%s missing %s: %v", tc.key, tc.want, tt.Texts())
				}
				if strings.Contains(strings.Join(tt.Texts(), "\n"), "SECRET_FIXTURE") {
					tst.Fatal("pairing token rendered in settings")
				}
				capture(tc.key)
			}
			// Check actual content area at both widths, then expand secondary metric/model details on first click.
			a.navigateSettingsPage(settingsPageIndex("quota"))
			tt.Resize(1060, 900)
			settle()
			cards := func(width float32) (ui.Rect, ui.Rect) {
				tst.Helper()
				first, ok := tt.AccessNamed(t("额度卡片 ", "Quota card ") + "Fixture quota")
				second, ok2 := tt.AccessNamed(t("额度卡片 ", "Quota card ") + "Second fixture")
				if !ok || !ok2 || first.Bounds.W < 260 || second.Bounds.W < 260 || first.Bounds.X < settingsNavWidth || second.Bounds.X < settingsNavWidth || first.Bounds.X+first.Bounds.W > width+.5 || second.Bounds.X+second.Bounds.W > width+.5 {
					tst.Fatalf("quota cards clipped at %v: %+v %+v", width, first.Bounds, second.Bounds)
				}
				return first.Bounds, second.Bounds
			}
			first, second := cards(1060)
			if first.Y != second.Y || second.X <= first.X {
				tst.Fatalf("wide quota cards not in two columns: %+v %+v", first, second)
			}
			tt.Resize(900, 900)
			settle()
			first, second = cards(900)
			if first.X != second.X || second.Y <= first.Y {
				tst.Fatalf("narrow settings did not stack cards: %+v %+v", first, second)
			}
			capture("quota-narrow")
			if err := tt.Click(t("查看用量明细", "View usage details")); err != nil {
				tst.Fatal(err)
			}
			settle()
			if !q.expandedDetails["\x00"+quota.KindClaude] || !tt.HasText(t("模型明细", "Models")) {
				tst.Fatal("quota first expansion lost")
			}
			if err := tt.Click(t("模型明细", "Models")); err != nil {
				tst.Fatal(err)
			}
			settle()
			if !q.expandedModels["\x00"+quota.KindClaude] || !tt.HasText("fixture-model") {
				tst.Fatal("quota model expansion lost")
			}
			capture("quota-expanded")
			if q.open || q.loading[""] {
				tst.Fatal("opening settings started quota provider request")
			}
			tt.Resize(1060, 720)
			settle()
			if reads.Load() != 1 || starts.Load() != 0 || ps.open || ps.qr != nil {
				tst.Fatalf("opening Settings issued pairing invitation: read %d, start %d", reads.Load(), starts.Load())
			}
			if captureState := settingsLocal(a, "workspace-pairing-read", func() settingsPairingReadState { return settingsPairingReadState{} }); captureState.snap.Payload != "" || captureState.snap.Code != "" || captureState.snap.ExpiresAt != "" {
				tst.Fatal("settings retained invitation secret")
			}
			a.navigateSettingsPage(settingsPageIndex("tasks"))
			settle()
			if err := tt.Click(t("日志与错误", "Logs & errors")); err != nil {
				tst.Fatal(err)
			}
			settle()
			if !tt.HasText("Fixture error") {
				tst.Fatal("task/log navigation failed")
			}
			a.navigateSettingsPage(settingsPageIndex("inbox"))
			settle()
			if err := tt.Click(t("全部已读", "Mark all read")); err != nil {
				tst.Fatal(err)
			}
			settle()
			if m.unreadNotices() != 0 {
				tst.Fatal("notification UI did not update existing state")
			}
		})
	}
}
