package channelmcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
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
	emit := func(_ string, p any) { raw, _ := json.Marshal(p); r.Dispatch(raw, rpc) }
	result := b.call(ctx, "member", 1, true, Call{Data: make([]byte, 2*chunk)}, emit)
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
		return withFiles(root, Call{Name: "artifact_read", Args: Args{Action: "download", ID: 1, Path: "report"}}, func(Call) Result { return Result{Data: []byte(data), Digest: digest} })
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

func TestToolsForEightAndDynamicPruning(t *testing.T) {
	all := toolsFor(&capabilities{SharedChat: true, SharedWorkspace: true, SharedFiles: true, Relay: true})
	if len(all) != 8 {
		t.Fatalf("expected 8 consolidated tools, got %d", len(all))
	}
	minimal := toolsFor(&capabilities{})
	names := map[string]bool{}
	for _, raw := range minimal {
		m := raw.(map[string]any)
		names[m["name"].(string)] = true
	}
	if len(names) != 2 || !names["member_list"] || !names["task_report"] {
		t.Fatalf("unexpected minimal tool list: %v", names)
	}
	for _, name := range []string{"workspace_add_fact", "workspace_note", "workspace_get_conclusion", "member_skills", "channel_reply", "channel_read", "verify", "verify_report", "verify_request", "artifact_download", "change_publish", "task_create"} {
		if err := Validate(Call{Name: name, Args: Args{Text: "ok"}}); err == nil || !strings.Contains(err.Error(), "unknown tool") {
			t.Fatalf("old tool still recognized: %s", name)
		}
	}
	for _, call := range []Call{
		{Name: "channel_messages", Args: Args{Mode: "reply", Text: "reply"}},
		{Name: "member_dispatch", Args: Args{Mode: "verify", Target: "qa", Text: "check"}},
		{Name: "member_dispatch", Args: Args{Mode: "typo", Target: "qa", Text: "check"}},
		{Name: "task_report", Args: Args{Status: "pass", Text: "ok"}},
	} {
		if err := Validate(call); err == nil {
			t.Fatalf("invalid call accepted: %v", call)
		}
	}
}

// Exercise the same broker with both a local hub and an SSH owner. Include
// discovery, resource reads/sync and file preflights, not just tools/list.
func TestChannelMCPRoutesEveryOperation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var b Broker
	var r Router
	b.SetDirectHandler(func(_ Ticket, c Call) Result { return Result{Text: "local:" + c.Name} })
	r.Bind("remote", func(tk Ticket, c Call) Result {
		if tk.Turn != 42 || tk.ID != "remote" {
			return Result{Error: "incorrect session or turn"}
		}
		return Result{Text: "owner:" + c.Name}
	})
	emit := func(_ string, p any) {
		raw, _ := json.Marshal(p)
		r.Dispatch(raw, func(_ string, v, out any) error {
			data, _ := json.Marshal(v)
			got, err := b.Exchange(ctx, data)
			if err == nil && out != nil {
				*out.(*Frame) = got.(Frame)
			}
			return err
		})
	}
	names := []string{"_capabilities", "check.artifact_publish"}
	for _, op := range specs {
		names = append(names, op.name)
	}
	for _, name := range names {
		if got := b.call(ctx, "remote", 42, true, Call{Name: name}, emit); got.Text != "owner:"+name {
			t.Fatalf("remote %s: %+v", name, got)
		}
		if got := b.call(ctx, "local", 42, false, Call{Name: name}, nil); got.Text != "local:"+name {
			t.Fatalf("local %s: %+v", name, got)
		}
	}
}

func TestChannelMCPStdioSurface(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var broker Broker
	broker.SetDirectHandler(func(ticket Ticket, call Call) Result {
		switch call.Name {
		case "_capabilities":
			return Result{Text: `{"shared_chat":true,"shared_workspace":true,"shared_files":true,"relay":true}`}
		case "channel_messages":
			return Result{Text: call.Args.Mode}
		}
		return Result{Error: "unexpected call"}
	})
	config, err := broker.Open(ctx, "fixture", t.TempDir(), false, func() int64 { return 7 }, nil)
	if err != nil {
		t.Fatal(err)
	}
	socket := config[0]["args"].([]string)[1]
	input := strings.NewReader(`{"id":1,"method":"tools/list"}
{"id":2,"method":"resources/read","params":{"uri":"codebay://topic/events"}}
{"id":3,"method":"tools/call","params":{"name":"workspace_note","arguments":{"kind":"fact","text":"no"}}}
{"id":4,"method":"tools/call","params":{"name":"workspace_get","arguments":{"section":"conclusion"}}}
{"id":5,"method":"tools/call","params":{"name":"channel_messages","arguments":{"mode":"sync","after":6}}}
`)
	var out strings.Builder
	Serve(socket, input, &out)
	decoder := json.NewDecoder(strings.NewReader(out.String()))
	for id := 1; id <= 5; id++ {
		var response struct {
			ID     int
			Result struct {
				Tools             []struct{ Name string }
				Contents, Content []struct{ Text string }
				IsError           bool
			}
		}
		if err := decoder.Decode(&response); err != nil || response.ID != id {
			t.Fatal(err, response)
		}
		r := response.Result
		switch id {
		case 1:
			var names []string
			for _, tool := range r.Tools {
				names = append(names, tool.Name)
			}
			if strings.Join(names, ",") != "channel_messages,channel_search,workspace_get,member_list,member_dispatch,task_report,artifact_publish,artifact_read" {
				t.Fatal(names)
			}
		case 2:
			if len(r.Contents) != 1 || r.Contents[0].Text != "recent" {
				t.Fatal(r)
			}
		case 3, 4:
			if !r.IsError || len(r.Content) != 1 || !strings.Contains(r.Content[0].Text, "unknown") {
				t.Fatal(r)
			}
		case 5:
			if r.IsError || len(r.Content) != 1 || r.Content[0].Text != "sync" {
				t.Fatal(r)
			}
		}
	}
}
