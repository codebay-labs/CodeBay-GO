package app

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/quota"
)

func quotaTestSnapshot(now time.Time, pct float64) quota.SnapshotResult {
	return quota.SnapshotResult{
		UpdatedAt: now.Unix(),
		Providers: []quota.ProviderSnapshot{{
			ID: quota.KindClaude, Kind: quota.KindClaude, Name: "Claude", Status: quota.StatusOK,
			Windows: []quota.QuotaWindow{{Label: "5h", UsedPercent: pct, ResetAt: now.Add(2 * time.Hour).Unix()}},
		}},
	}
}

func TestQuotaRefreshCooldownAndSourcesThroughDaemon(t *testing.T) {
	settingsTestHome(t)
	a := New()
	a.palette = Light()
	a.projectList = []projects.Project{
		{ID: "p1", Name: "Local", Path: t.TempDir()},
		{ID: "p2", Name: "DevBox", Path: "/srv/dev", Remote: "devbox"},
	}
	a.activeProject = "p1"
	addTestProject(t, projects.Project{ID: "p2", Name: "DevBox", Path: "/srv/dev", Remote: "devbox"})
	d := testDaemonForDataDir(paths.DataDir())
	seed := seedTestQuotaSource(t, d, quota.CustomSource{
		Name: "Team Relay", Protocol: quota.KindNewAPI, BaseURL: "https://relay.example", UserID: "1", Currency: "$",
	}, "tok-123")
	now := time.Now()
	snap := quotaTestSnapshot(now, 55)
	snap.Providers = append(snap.Providers, quota.ProviderSnapshot{
		ID: seed.ID, CustomID: seed.ID, Kind: quota.KindNewAPI, Name: seed.Name, Status: quota.StatusOK,
		Balance: &quota.BalanceInfo{Remaining: 10, Used: 5, Total: 15, Currency: "$"},
	})
	d.setTestQuotaSnapshot("", snap)
	d.setTestQuotaExtraHost("bridge01")

	st := a.quotaState()
	a.refreshQuota("", false)
	waitQuotaApp(t, a, func() bool {
		return len(st.snapshots[""].Providers) == 2 && !st.loading[""]
	}, "daemon quota refresh")
	if peak := a.quotaHighWater(); peak != 55 {
		t.Fatalf("quotaHighWater() = %.1f, want 55", peak)
	}
	if len(st.hosts) == 0 || st.hosts[0] != "" {
		t.Fatalf("hosts = %v, want local host first", st.hosts)
	}
	joined := strings.Join(st.hosts, ",")
	for _, want := range []string{"devbox", "bridge01"} {
		if !strings.Contains(joined, want) {
			t.Errorf("daemon hosts %v missing %q", st.hosts, want)
		}
	}
	if len(st.sources) != 1 || st.sources[0].ID != seed.ID || !st.sources[0].HasSecret {
		t.Fatalf("sources = %+v, want secret-free view of seeded source", st.sources)
	}
	calls := d.testQuotaCalls()
	last := calls[len(calls)-1]
	if last.Method != protocol.MethodQuotaSnapshot || last.Host != "" || last.Force || last.CachedOnly || !last.UseStoredCustom {
		t.Fatalf("unexpected refresh call: %+v", last)
	}

	// A forced refresh in cooldown reports the remaining seconds from the daemon
	// and keeps the cached snapshot.
	d.setTestQuotaCooldown("", 4)
	d.resetTestQuotaCalls()
	a.refreshQuota("", true)
	waitQuotaApp(t, a, func() bool {
		return st.cooldownSec[""] == 4 && !st.loading[""]
	}, "daemon cooldown refresh")
	calls = d.testQuotaCalls()
	last = calls[len(calls)-1]
	if !last.Force || last.Method != protocol.MethodQuotaSnapshot {
		t.Fatalf("expected forced quota.snapshot call, got %+v", last)
	}
	if peak := a.quotaHighWater(); peak != 55 {
		t.Fatalf("quotaHighWater() during cooldown = %.1f, want 55", peak)
	}
}

func TestQuotaChangedEventRefreshesDesktopFromDaemonCache(t *testing.T) {
	settingsTestHome(t)
	a := New()
	a.palette = Light()
	a.projectList = []projects.Project{
		{ID: "p1", Name: "Local", Path: t.TempDir()},
		{ID: "p2", Name: "DevBox", Path: "/srv/dev", Remote: "devbox"},
	}
	a.activeProject = "p1"
	d := testDaemonForDataDir(paths.DataDir())
	now := time.Now()
	d.setTestQuotaSnapshot("", quotaTestSnapshot(now, 30))
	st := a.quotaState()
	st.open = true
	a.refreshQuota("", false)
	waitQuotaApp(t, a, func() bool {
		return len(st.snapshots[""].Providers) == 1 && !st.loading[""]
	}, "initial daemon quota")

	// Another client refreshes: the daemon cache changes and quota.changed is
	// broadcast. The desktop must refresh from cache without hitting upstream.
	d.setTestQuotaSnapshot("", quotaTestSnapshot(now, 77))
	d.resetTestQuotaCalls()
	ev := protocol.Event{Type: protocol.EventQuotaChanged, Payload: json.RawMessage(`{"host":"","reason":"refreshed"}`)}
	a.applyLocalEventAsync(ev)
	waitQuotaApp(t, a, func() bool {
		return len(st.snapshots[""].Providers) == 1 && st.snapshots[""].Providers[0].Windows[0].UsedPercent == 77
	}, "quota.changed desktop refresh")
	calls := d.testQuotaCalls()
	last := calls[len(calls)-1]
	if last.Method != protocol.MethodQuotaSnapshot || last.Host != "" || !last.CachedOnly || last.Force || !last.UseStoredCustom {
		t.Fatalf("quota.changed refresh issued wrong RPC: %+v", last)
	}
	tt := ui.NewTester(func() { a.quotaPopover() }, 800, 650)
	tt.Frame()
	if joined := strings.Join(tt.Texts(), "\n"); !strings.Contains(joined, "77%") {
		t.Fatalf("quota popover did not repaint after quota.changed; texts = %q", joined)
	}

	// Remote host events refresh only that host's cached snapshot.
	d.setTestQuotaSnapshot("devbox", quotaTestSnapshot(now, 44))
	d.resetTestQuotaCalls()
	remoteEv := protocol.Event{Type: protocol.EventQuotaChanged, Payload: json.RawMessage(`{"host":"devbox","reason":"refreshed"}`)}
	a.applyLocalEventAsync(remoteEv)
	waitQuotaApp(t, a, func() bool {
		return len(st.snapshots["devbox"].Providers) == 1
	}, "remote host quota.changed refresh")
	calls = d.testQuotaCalls()
	if len(calls) == 0 || calls[len(calls)-1].Host != "devbox" || !calls[len(calls)-1].CachedOnly {
		t.Fatalf("remote quota.changed issued wrong RPC: %+v", calls)
	}

	// The synchronous path used by headless tests applies the same cached read.
	d.setTestQuotaSnapshot("", quotaTestSnapshot(now, 88))
	a.applyLocalEvent(ev)
	if peak := a.quotaHighWater(); peak != 88 {
		t.Fatalf("quotaHighWater() after sync quota.changed = %.1f, want 88", peak)
	}
}

func TestQuotaSourceEditorSaveTestDeleteThroughDaemon(t *testing.T) {
	settingsTestHome(t)
	a := New()
	a.palette = Light()
	a.projectList = []projects.Project{{ID: "p1", Name: "Local", Path: t.TempDir()}}
	a.activeProject = "p1"
	d := testDaemonForDataDir(paths.DataDir())
	st := a.quotaState()
	st.open = true

	// Create a source through the editor; the daemon persists it and the
	// desktop forces a refresh for the saved scope.
	a.openQuotaEditor(nil)
	st.draftName = "Team Relay"
	st.draftBaseURL = "https://relay.example"
	st.draftUserID = "7"
	st.draftSecret = "tok-secret"
	a.saveQuotaEditor()
	waitQuotaApp(t, a, func() bool {
		return !st.editing && !st.saving && len(st.sources) == 1
	}, "quota source save")
	if st.formErr != "" {
		t.Fatalf("save failed: %s", st.formErr)
	}
	saved := st.sources[0]
	if saved.ID == "" || saved.Name != "Team Relay" || !saved.HasSecret {
		t.Fatalf("saved source view = %+v", saved)
	}
	if got := d.quotaStore().Secret(saved.ID); got != "tok-secret" {
		t.Fatalf("stored secret = %q, want tok-secret", got)
	}
	waitQuotaApp(t, a, func() bool {
		for _, c := range d.testQuotaCalls() {
			if c.Method == protocol.MethodQuotaSnapshot && c.Host == "" && c.Force {
				return true
			}
		}
		return false
	}, "forced refresh after source save")

	// Editing an existing source with a blank secret tests with the stored one.
	d.setTestQuotaSnapshot("", quota.SnapshotResult{UpdatedAt: time.Now().Unix(), Providers: []quota.ProviderSnapshot{{
		ID: saved.ID, CustomID: saved.ID, Kind: quota.KindNewAPI, Name: saved.Name, Status: quota.StatusOK,
		Balance: &quota.BalanceInfo{Remaining: 9, Used: 1, Total: 10, Currency: "$"},
	}}})
	d.resetTestQuotaCalls()
	a.openQuotaEditor(&st.sources[0])
	if st.draftSecret != "" || !st.editHasSecret {
		t.Fatalf("editor state draftSecret=%q editHasSecret=%t", st.draftSecret, st.editHasSecret)
	}
	src := a.draftCustomSource(st)
	a.testQuotaCustomSource(src, src.Secret == "" && st.editID != "" && st.editHasSecret)
	waitQuotaApp(t, a, func() bool { return !st.testBusy && st.testResult != nil }, "quota source test")
	var testCall testQuotaCall
	for _, c := range d.testQuotaCalls() {
		if c.Method == protocol.MethodQuotaTest {
			testCall = c
		}
	}
	if testCall.Method == "" || !testCall.UseStoredSecret || !testCall.SecretGiven {
		t.Fatalf("quota.test did not use stored secret: %+v", testCall)
	}

	// Updating the name without a new secret keeps the stored token.
	st.draftName = "Team Relay 2"
	a.saveQuotaEditor()
	waitQuotaApp(t, a, func() bool {
		return !st.editing && !st.saving && len(st.sources) == 1 && st.sources[0].Name == "Team Relay 2"
	}, "quota source update")
	if got := d.quotaStore().Secret(saved.ID); got != "tok-secret" {
		t.Fatalf("stored secret after edit = %q, want tok-secret", got)
	}
	if st.sources[0].HasSecret != true {
		t.Fatalf("updated source lost has_secret: %+v", st.sources[0])
	}

	// Deleting removes the source in the daemon store and its cached card.
	both := quota.SnapshotResult{UpdatedAt: time.Now().Unix(), Providers: []quota.ProviderSnapshot{
		{ID: quota.KindClaude, Kind: quota.KindClaude, Name: "Claude", Status: quota.StatusOK, Windows: []quota.QuotaWindow{{Label: "5h", UsedPercent: 20}}},
		{ID: saved.ID, CustomID: saved.ID, Kind: quota.KindNewAPI, Name: saved.Name, Status: quota.StatusOK, Balance: &quota.BalanceInfo{Remaining: 9, Used: 1, Total: 10, Currency: "$"}},
	}}
	d.setTestQuotaSnapshot("", both)
	st.snapshots[""] = both
	a.deleteQuotaSource(saved.ID)
	waitQuotaApp(t, a, func() bool {
		return len(st.sources) == 0 && len(st.snapshots[""].Providers) == 1
	}, "quota source delete")
	if list, err := d.quotaStore().List(); err != nil || len(list) != 0 {
		t.Fatalf("daemon quota store after delete = %v, err=%v", list, err)
	}
}

func TestQuotaDaemonUnavailableShowsFetchError(t *testing.T) {
	settingsTestHome(t)
	a := New()
	a.palette = Light()
	a.projectList = []projects.Project{{ID: "p1", Name: "Local", Path: t.TempDir()}}
	a.activeProject = "p1"
	a.markDaemonUnavailable(errors.New("daemon unavailable"))
	st := a.quotaState()
	st.open = true
	a.refreshQuota("", false)
	if got := st.fetchErr[""]; got != errLocalDaemonUnavailable.Error() {
		t.Fatalf("fetchErr = %q, want %q", got, errLocalDaemonUnavailable.Error())
	}
	tt := ui.NewTester(func() { a.quotaPopover() }, 800, 650)
	tt.Frame()
	if joined := strings.Join(tt.Texts(), "\n"); !strings.Contains(joined, errLocalDaemonUnavailable.Error()) {
		t.Fatalf("quota popover missing daemon error; texts = %q", joined)
	}
}
