package channels

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"strings"
	"testing"
)

func TestChannelMCPSharedFilesAndJournal(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	h.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "并行核查", []string{a.ID, b.ID}, nil)
	d.pop()
	d.pop()
	ticket := func(m Member) channelmcp.Ticket {
		return channelmcp.Ticket{ID: SessionKey(ch.ID, top.ID, m.ID), Turn: h.MemberStatus(ch.ID, top.ID, m.ID).ActiveMsgID}
	}
	call := func(m Member, name string, args channelmcp.Args, data string) channelmcp.Result {
		t.Helper()
		r := h.ChannelTool("", ticket(m), channelmcp.Call{Name: name, Args: args, Data: []byte(data)})
		if r.Error != "" {
			t.Fatal(name, r.Error)
		}
		return r
	}
	cursor := call(b, "channel_sync", channelmcp.Args{}, "").Cursor
	call(a, "workspace_add_evidence", channelmcp.Args{Text: "补充数据"}, "")
	if r := call(b, "channel_sync", channelmcp.Args{After: cursor}, ""); r.Cursor <= cursor || !strings.Contains(r.Text, "补充数据") {
		t.Fatal(r)
	}
	var obj Artifact
	for i, content := range []string{"1\nkeep", "2\nkeep", "2\nkeep"} {
		r := call(a, "artifact_publish", channelmcp.Args{Path: "report.txt"}, content)
		if err := json.Unmarshal([]byte(r.Text), &obj); err != nil || obj.Version != min(i+1, 2) {
			t.Fatal(r.Text, err)
		}
	}
	if got := call(b, "artifact_read", channelmcp.Args{ID: obj.ID, Version: 1}, ""); got.Text != "1\nkeep" {
		t.Fatal(got)
	}
	if got := call(b, "artifact_diff", channelmcp.Args{ID: obj.ID}, ""); !strings.Contains(got.Text, "-1\n+2") {
		t.Fatal(got)
	}
	if err := h.PublishFile(top.ID, "picked.txt", []byte("from desktop")); err != nil {
		t.Fatal(err)
	}
	files, err := h.store.Artifacts(top.ID, false)
	if err != nil || len(files) != 3 {
		t.Fatal(files, err)
	}
	if got := call(b, "artifact_read", channelmcp.Args{ID: files[0].ID}, ""); got.Text != "from desktop" {
		t.Fatal(got)
	}
	other, err := h.store.CreateTopic(Topic{Title: "isolated", ChannelID: ch.ID})
	if err != nil {
		t.Fatal(err)
	}
	bad := channelmcp.Call{Name: "artifact_read", Args: channelmcp.Args{ID: obj.ID}}
	if h.ChannelTool("wrong-host", ticket(b), bad).Error == "" || h.ChannelTool("", channelmcp.Ticket{ID: SessionKey(ch.ID, other.ID, b.ID)}, bad).Error == "" {
		t.Fatal("file escaped its scope")
	}
	old := ticket(a)
	h.OnTurnDone(context.Background(), ch.ID, top.ID, a.ID, "done")
	if h.ChannelTool("", old, channelmcp.Call{Name: "workspace_add_fact", Args: channelmcp.Args{Text: "late"}}).Error == "" {
		t.Fatal("accepted late write")
	}
	if err = h.ClearTopic(ch.ID, top.ID); err != nil {
		t.Fatal(err)
	}
	files, err = h.store.Artifacts(top.ID, false)
	if err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func TestChannelMCPVerifyPinnedVersion(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	ctx := context.Background()
	h.SendUserMessage(ctx, ch.ID, top.ID, "交付并验收")
	d.pop()
	call := func(m Member, name string, args channelmcp.Args, patch string) string {
		t.Helper()
		r := h.ChannelTool("", channelmcp.Ticket{ID: SessionKey(ch.ID, top.ID, m.ID), Turn: h.MemberStatus(ch.ID, top.ID, m.ID).ActiveMsgID}, channelmcp.Call{Name: name, Args: args, Data: []byte(patch)})
		if r.Error != "" {
			t.Fatal(name, r.Error)
		}
		return r.Text
	}
	var f Artifact
	patch := "--- a/hello\n+++ b/hello\n@@ -1 +1 @@\n-old\n+new\n"
	if err := json.Unmarshal([]byte(call(a, "change_publish", channelmcp.Args{Path: "fix.patch"}, patch)), &f); err != nil {
		t.Fatal(err)
	}
	call(a, "member_notify", channelmcp.Args{Target: "qa", Text: "补丁已上传"}, "")
	if _, ok := d.pop(); ok {
		t.Fatal("notification dispatched")
	}
	var req struct{ ID int64 }
	if err := json.Unmarshal([]byte(call(a, "verify_request", channelmcp.Args{ID: f.ID, Target: "qa", Text: "检查变更"}, "")), &req); err != nil {
		t.Fatal(err)
	}
	next, ok := d.pop()
	if !ok || !strings.Contains(next.Prompt, f.Digest) {
		t.Fatal("missing patch reference")
	}
	call(a, "change_publish", channelmcp.Args{Path: "fix.patch"}, patch+"2")
	call(b, "verify_report", channelmcp.Args{ID: req.ID, Status: "pass", Text: "已核对"}, "")
	w, err := h.store.Workspace(top.ID)
	if err != nil {
		t.Fatal(err)
	}
	if tasks := w.Tasks(); len(tasks) != 1 || tasks[0].Status != "pass" || tasks[0].PatchVersion != 1 {
		t.Fatal(tasks)
	}
	if !strings.Contains(fmt.Sprint(w.Notes), "v1 · pass") {
		t.Fatal(w.Notes)
	}
}
