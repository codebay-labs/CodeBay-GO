package channelmcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestChannelMCPReplayAfterLostReply(t *testing.T) {
	var b Broker
	var r Router
	var calls atomic.Int64
	var drop atomic.Bool
	r.Bind("member", func(_ Ticket, c Call) Result { calls.Add(1); return Result{Data: c.Data} })
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	rpc := func(_ string, p, out any) error {
		f := p.(Frame)
		if f.Push && f.Offset == chunk && !drop.Swap(true) {
			return errors.New("temporary disconnect")
		}
		raw, _ := json.Marshal(f)
		v, err := b.Exchange(ctx, raw)
		if err != nil || out == nil {
			return err
		}
		*out.(*Frame) = v.(Frame)
		return nil
	}
	result := b.call(ctx, "member", 1, Call{Data: make([]byte, 2*chunk)}, func(_ string, p any) { raw, _ := json.Marshal(p); r.Dispatch(raw, rpc) })
	if !drop.Load() || calls.Load() != 1 || len(result.Data) != 2*chunk {
		t.Fatal(result.Error, calls.Load(), len(result.Data))
	}
}
func TestChannelMCPFilesRootAndDigest(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "private"), []byte("private"), 0600)
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skip(err)
	}
	for _, p := range []string{"../private", "/etc/private", ".hidden", "link/private"} {
		r := withFiles(root, Call{Name: "artifact_publish", Args: Args{Path: p}}, func(c Call) Result {
			if c.Name != "check.artifact_publish" {
				t.Fatal("escaped file root")
			}
			return Result{}
		})
		if r.Error == "" {
			t.Fatal(p)
		}
	}
	save := func(data, digest string) Result {
		return withFiles(root, Call{Name: "artifact_download", Args: Args{Path: "report"}}, func(Call) Result { return Result{Data: []byte(data), Digest: digest} })
	}
	if save("one", "bad").Error == "" || save("one", Hash([]byte("one"))).Error != "" || save("two", Hash([]byte("two"))).Error == "" {
		t.Fatal("expected verified non-overwriting download")
	}
}

func TestChannelMCPPublishRequiresPermissionBeforeRead(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "report"), []byte("not shared"), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	res := withFiles(root, Call{Name: "artifact_publish", Args: Args{Path: "report"}}, func(c Call) Result {
		calls++
		if c.Name != "check.artifact_publish" || len(c.Data) > 0 {
			t.Fatal("file transferred before authorization")
		}
		return Result{Error: "disabled"}
	})
	if calls != 1 || res.Error != "disabled" {
		t.Fatal(res, calls)
	}
}

func TestToolsFor12AndDynamicPruning(t *testing.T) {
	all := toolsFor(&capabilities{SharedChat: true, SharedWorkspace: true, SharedFiles: true, Relay: true})
	if len(all) != 12 {
		t.Fatalf("expected 12 consolidated tools, got %d", len(all))
	}
	minimal := toolsFor(&capabilities{})
	names := map[string]bool{}
	for _, raw := range minimal {
		m := raw.(map[string]any)
		names[m["name"].(string)] = true
	}
	if len(names) != 3 || !names["member_list"] || !names["member_skills"] || !names["task_report"] {
		t.Fatalf("unexpected minimal tool list: %v", names)
	}
	// Legacy names remain accepted by Validate for compatibility.
	if err := Validate(Call{Name: "workspace_add_fact", Args: Args{Text: "ok"}}); err != nil {
		t.Fatalf("legacy alias rejected: %v", err)
	}
}
