package app

import (
	"encoding/json"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/egoist/mygo/ui"
	"testing"
)

func promptTestHost(a *App, host string) {
	raw, _ := json.Marshal(hostAuthPayload{Host: host, Attempt: 1, ChallengeID: "challenge"})
	a.applyHostEvent(protocol.Event{Type: protocol.EventHostAuthRequired, Payload: raw})
}
func TestPasswordPendingParksReconnect(t *testing.T) {
	a := &App{}
	const host = "codebay-pw-park"
	promptTestHost(a, host)
	if _, err := a.ensureRemoteBackend(host); err != errSSHPasswordPending {
		t.Fatalf("ensure must park on the pending password, got %v", err)
	}
	a.remotesMu.Lock()
	leaked := a.remoteBoots[host] != nil
	a.remotesMu.Unlock()
	if leaked {
		t.Fatal("parking for a password must not leave a half-open bootstrap")
	}
	a.kickRemoteConnect(host)
	if connecting, _ := a.remoteConnection(host); connecting {
		t.Fatal("a parked host must not flip back to connecting")
	}
}

// A password-only refusal must open the modal regardless of the current view:
// Channels and other pages never render the connection view that used to own
// the modal, so the window itself has to show it as soon as the host asks.
func TestRemotePasswordModalOpensOnAnyScreen(t *testing.T) {
	root, project := dockTestRepo(t)
	a := dockTestApp(t, project, root)
	const host = "codebay-pw-any-screen"
	promptTestHost(a, host)
	tt := ui.NewTester(a.View, 1400, 860)
	tt.Frame()
	if !tt.HasText(tr("SSH 密码", "SSH password")) || !tt.HasText(host) {
		t.Fatalf("password modal must open over the current view; texts = %v", tt.Texts())
	}
	if a.pwModalHost != host || !a.pwModalAsked[host] {
		t.Fatalf("password modal state host=%q asked=%v, want %q asked", a.pwModalHost, a.pwModalAsked, host)
	}
	if err := tt.Click(tr("取消", "Cancel")); err != nil {
		t.Fatalf("password modal cancel button missing: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if a.pwModalHost != "" {
		t.Fatalf("cancelling the password modal must close it, host=%q", a.pwModalHost)
	}
}
