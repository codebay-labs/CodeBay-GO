package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/bilicontext"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

func TestEnsureContextEngineDefaultFailsClosedWhenSettingsUnloaded(t *testing.T) {
	a, ch, _, mac := policyTestApp(t, nil)
	a.settingsValues = nil
	if err := a.ensureContextEngineDefault(""); err == nil {
		t.Fatal("expected error when local settings are not loaded")
	}
	a.setBiliHostStatus("", bilicontext.Status{Ready: true})
	a.channelSetMemberBillionContext(ch.ID, mac, true)
	saved, err := a.channels.store.GetMember(mac.ID)
	if err != nil || saved.BillionContext {
		t.Fatalf("member must stay without long context after settings failure: %+v err=%v", saved, err)
	}
	if strings.TrimSpace(a.err) == "" {
		t.Fatal("expected visible error after refusing member toggle")
	}

	a.err = ""
	a.openEditMemberModal(mac)
	a.channels.memModalBillionContext = true
	if a.commitMemberModal() {
		t.Fatal("member modal must reject when settings are not loaded")
	}
	if strings.TrimSpace(a.channels.memModalErr) == "" {
		t.Fatal("member modal must explain the settings failure")
	}
	a.channels.memModalOpen = false

	a.openAddMemberModal(ch.ID)
	a.channels.memModalHandle = "newbot"
	a.channels.memModalDisplay = "NewBot"
	a.channels.memModalRemote = ""
	a.channels.memModalWorkDir = "/srv/app"
	a.channels.memModalBillionContext = true
	if a.commitMemberModal() {
		t.Fatal("new member modal must reject when settings are not loaded")
	}
	if strings.TrimSpace(a.channels.memModalErr) == "" {
		t.Fatal("new member modal must explain the settings failure")
	}
}

func TestEnsureContextEngineDefaultWritesBuiltinAndPreservesExistingMembers(t *testing.T) {
	a, _, _, _ := policyTestApp(t, nil)
	a.settingsValues = map[string]any{}
	a.settingsStore = settings.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err := a.ensureContextEngineDefault(""); err != nil {
		t.Fatal(err)
	}
	if got := acpservice.ContextEngineFromValues(a.settingsValues); got != acpservice.ContextEngineBuiltin {
		t.Fatalf("fresh host should default to builtin, got %q", got)
	}

	// Once a legacy member is enabled on a host with no explicit setting, the
	// default pass must keep the legacy engine instead of rewriting settings.
	a2, ch2, _, _ := policyTestApp(t, nil)
	if _, err := a2.channels.store.AddMember(channels.Member{
		ChannelID: ch2.ID, Handle: "legacy", DisplayName: "Legacy", AgentKind: "claudeCode",
		WorkDir: filepath.Join(t.TempDir(), "legacy"), Enabled: true, BillionContext: true,
	}); err != nil {
		t.Fatal(err)
	}
	a2.settingsValues = map[string]any{}
	a2.settingsStore = settings.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err := a2.ensureContextEngineDefault(""); err != nil {
		t.Fatal(err)
	}
	if got := acpservice.ContextEngineFromValues(a2.settingsValues); got != "" {
		t.Fatalf("host with existing enabled member must keep unset/legacy engine, got %q", got)
	}
}

func TestEnsureContextEngineDefaultReportsLocalWriteFailure(t *testing.T) {
	a, _, _, _ := policyTestApp(t, nil)
	a.settingsValues = map[string]any{}
	a.settingsStore = settings.Open(t.TempDir()) // directory path: writes fail
	if err := a.ensureContextEngineDefault(""); err == nil {
		t.Fatal("expected local settings write failure")
	}
	if got := acpservice.ContextEngineFromValues(a.settingsValues); got != "" {
		t.Fatalf("failed write must not report builtin in memory, got %q", got)
	}
}

func TestEnsureContextEngineDefaultUsesRemoteExecutorSettings(t *testing.T) {
	a, _, vm, _ := policyTestApp(t, nil)
	a.remotesMu.Lock()
	if a.remotes == nil {
		a.remotes = map[string]*remoteBackend{}
	}
	backend := &remoteBackend{
		host: "vm121",
		transport: newDaemonTransport(func(context.Context) (*daemonClient, error) {
			return nil, errors.New("offline")
		}),
	}
	a.remotes["vm121"] = backend
	a.remotesMu.Unlock()

	// Not loaded yet: must fail closed rather than assume legacy/builtin.
	if err := a.ensureContextEngineDefault("vm121"); err == nil {
		t.Fatal("expected error when remote settings are not loaded")
	}
	backend.cacheSettings(map[string]any{}, nil)
	if err := a.ensureContextEngineDefault("vm121"); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("expected remote write failure, got %v", err)
	}
	a.channelSetMemberBillionContext(vm.ChannelID, vm, true)
	saved, err := a.channels.store.GetMember(vm.ID)
	if err != nil || saved.BillionContext {
		t.Fatalf("remote member must not enable after write failure: %+v err=%v", saved, err)
	}
	if strings.TrimSpace(a.err) == "" {
		t.Fatal("expected visible remote write error")
	}
}
