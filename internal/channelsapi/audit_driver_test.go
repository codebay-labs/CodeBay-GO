package channelsapi

import (
	"context"
	"errors"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/snapshot"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type auditRemoteFixture struct {
	noopRemoteBridge
	auditor *snapshot.Auditor
	sent    channels.TurnRequest
	fail    bool
}

func (a *auditRemoteFixture) BeginWorkspaceAudit(ctx context.Context, remote, dir, tree string) (string, error) {
	if remote != "dev-server" {
		return "", errors.New("unexpected host")
	}
	return a.auditor.BeginTree(ctx, dir, tree)
}
func (a *auditRemoteFixture) FinishWorkspaceAudit(ctx context.Context, remote, id, tree string) (snapshot.AuditResult, error) {
	if remote != "dev-server" {
		return snapshot.AuditResult{}, errors.New("unexpected host")
	}
	return a.auditor.FinishTree(ctx, id, tree), nil
}
func (a *auditRemoteFixture) DiscardWorkspaceAudit(_ context.Context, _, id string) {
	a.auditor.Discard(id)
}
func (a *auditRemoteFixture) SendTurn(_ context.Context, req channels.TurnRequest) error {
	a.sent = req
	if err := os.WriteFile(filepath.Join(req.EffectiveWorkDir, "a.txt"), []byte("after\n"), 0600); err != nil {
		return err
	}
	if a.fail {
		return errors.New("fixture execution failed")
	}
	return nil
}

func TestAuditDriverLocalAndRemoteTerminal(t *testing.T) {
	ctx := context.Background()
	t.Run("local", func(t *testing.T) {
		d := newDaemonDriver(&Service{})
		dir := t.TempDir()
		p := filepath.Join(dir, "a.txt")
		if err := os.WriteFile(p, []byte("before\n"), 0600); err != nil {
			t.Fatal(err)
		}
		token, err := d.BeginWorkspaceAudit(ctx, "", dir, "")
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(p, []byte("after\n"), 0600); err != nil {
			t.Fatal(err)
		}
		r, err := d.FinishWorkspaceAudit(ctx, "", token, "")
		if err != nil || len(r.Changes) != 1 || string(r.Blobs[r.Changes[0].BeforeBlob]) != "before\n" {
			t.Fatalf("local result=%+v err=%v", r, err)
		}
	})
	for _, status := range []string{"done", "error", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			svc, err := New(Options{DBPath: filepath.Join(t.TempDir(), "channels")})
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			remote := &auditRemoteFixture{auditor: snapshot.NewAuditor(), fail: status == "error"}
			svc.driver.setRemote(remote)
			ch, err := svc.store.CreateChannel(channels.Channel{Name: "fixture", ProjectKey: "my-app"})
			if err != nil {
				t.Fatal(err)
			}
			top := ch.Topics[0]
			dir := t.TempDir()
			if err = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("before\n"), 0600); err != nil {
				t.Fatal(err)
			}
			m, err := svc.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev", AgentKind: "claudeCode", Remote: "dev-server", WorkDir: dir, Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = svc.hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "change one file", []string{m.ID}, nil); err != nil {
				t.Fatal(err)
			}
			if remote.sent.MessageID <= 0 {
				t.Fatal("actual driver did not dispatch")
			}
			if status == "done" {
				svc.hub.CompleteAttempt(ctx, ch.ID, top.ID, m.ID, remote.sent.Attempt, "Updated fixture", 0, nil)
			} else if status == "cancelled" {
				svc.hub.CancelMember(ch.ID, top.ID, m.ID)
			}
			deadline := time.Now().Add(4 * time.Second)
			for {
				list, e := svc.store.Deliverables(ch.ID, top.ID, 0, "", 10)
				if e != nil {
					t.Fatal(e)
				}
				if len(list.Items) > 0 && list.Items[0].Status == status {
					d := list.Items[0]
					if len(d.Changes) != 1 || d.Version != 2 || d.Host != "dev-server" || d.AgentKind != "claudeCode" {
						t.Fatalf("wrong deliverable %+v", d)
					}
					c := d.Changes[0]
					before, e := svc.store.ReadDeliverableBlob(ch.ID, top.ID, d.ID, c.BeforeBlob, 0, 1024)
					if e != nil || string(before.Data) != "before\n" {
						t.Fatalf("before=%q err=%v", before.Data, e)
					}
					after, e := svc.store.ReadDeliverableBlob(ch.ID, top.ID, d.ID, c.AfterBlob, 0, 1024)
					if e != nil || string(after.Data) != "after\n" {
						t.Fatalf("after=%q err=%v", after.Data, e)
					}
					if status != "done" && c.Attribution != "unattributed" {
						t.Fatal("partial terminal attributed changes")
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("missing terminal %s: %+v", status, list.Items)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}
