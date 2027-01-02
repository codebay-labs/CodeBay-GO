package channels

import (
	"context"
	"fmt"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"strings"
	"testing"
)

func TestChannelSharingScopeAndTextRecall(t *testing.T) {
	h, d, c, top, a, b := team(t)
	ctx := context.Background()
	old, err := h.SendUserMessage(ctx, c.ID, top.ID, "first-private")
	if err != nil {
		t.Fatal(err)
	}
	d.pop()
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "old-only-result\n[[证据:old-evidence]]")
	h.OnSessionID(c.ID, top.ID, b.ID, "old-session")
	c.Collaboration = Collaboration{DisableSharedChat: true, DisableSharedWorkspace: true, DisableSharedFiles: true, DisableIncrementalReport: true, DisableDuplicateDetect: true, DisableDecisionPause: true}
	if _, err = h.store.UpdateChannel(c); err != nil {
		t.Fatal(err)
	}
	_, err = h.SendUserMessageWithMentions(ctx, c.ID, top.ID, fmt.Sprintf("current #%d", old.ID), []string{b.ID}, nil)
	next, ok := d.pop()
	if err != nil || !ok || !strings.Contains(next.Prompt, "current") || !next.ResetSession || next.ResumeSessionID != "" {
		t.Fatal("new request missing or old session resumed", err)
	}
	for _, secret := range []string{"first-private", "old-only-result", "old-evidence", "Report results and new changes only", "pause automatic handoffs", "lookup:#", "workspace_get", "artifact_publish", "Avoid duplicate assignments"} {
		if strings.Contains(next.Prompt, secret) {
			t.Fatalf("disabled content in prompt: %s", secret)
		}
	}
	h.OnTurnDone(ctx, c.ID, top.ID, b.ID, "[[查阅:old-only-result]]")
	if _, ok := d.pop(); ok {
		t.Fatal("text lookup bypassed policy")
	}
	if err = h.PublishFile(top.ID, "local.txt", []byte("owner")); err == nil {
		t.Fatal("accepted local file")
	}
	if full, err := h.store.Search(top.ID, "old-only-result"); err != nil || !strings.Contains(full, "old-evidence") {
		t.Fatal("owner timeline lost")
	}
}

func TestChannelSharingIndependentFilters(t *testing.T) {
	h, d, c, top, a, b := team(t)
	c = workerChannel(t, h, c)
	ctx := context.Background()
	h.SendUserMessageWithMentions(ctx, c.ID, top.ID, "user-data", []string{a.ID}, nil)
	first, _ := d.pop()
	ticket := channelmcp.Ticket{ID: first.SessionKey, Turn: first.MessageID}
	call := func(name string, args channelmcp.Args, data string) channelmcp.Result {
		return h.ChannelTool(a.Remote, ticket, channelmcp.Call{Name: name, Args: args, Data: []byte(data)})
	}
	if res := call("artifact_publish", channelmcp.Args{Kind: "patch", Path: "private-change.patch"}, "--- a/x\n+++ b/x\n"); res.Error != "" {
		t.Fatal(res.Error)
	}
	files, err := h.store.Artifacts(top.ID, true)
	if err != nil || len(files) != 1 {
		t.Fatal(err)
	}
	if res := call("task_report", channelmcp.Args{Status: "decision", Text: "sensitive-record"}, ""); res.Error != "" {
		t.Fatal(res.Error)
	}
	c.Collaboration.DisableSharedFiles = true
	if _, err = h.store.UpdateChannel(c); err != nil {
		t.Fatal(err)
	}
	if res := call("member_dispatch", channelmcp.Args{Mode: "verify", Target: b.Handle, ID: files[0].ID, Text: "verify"}, ""); res.Error == "" {
		t.Fatal("requested disabled file")
	}
	if _, ok := d.pop(); ok {
		t.Fatal("started blocked verification")
	}
	for _, name := range []string{"workspace_get", "channel_messages"} {
		r := call(name, channelmcp.Args{}, "")
		if r.Error != "" || strings.Contains(r.Text, "private-change.patch") || !strings.Contains(r.Text, "sensitive-record") {
			t.Fatalf("%s %v", name, r)
		}
	}
	c.Collaboration.DisableSharedWorkspace = true
	if _, err = h.store.UpdateChannel(c); err != nil {
		t.Fatal(err)
	}
	r := call("channel_messages", channelmcp.Args{}, "")
	if r.Error != "" || strings.Contains(r.Text, "sensitive-record") || !strings.Contains(r.Text, "user-data") {
		t.Fatal(r)
	}
	if res := call("channel_search", channelmcp.Args{Text: "sensitive-record"}, ""); res.Error != "" || res.Text != "" {
		t.Fatal(res)
	}
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "普通结论")
	h.SendUserMessageWithMentions(ctx, c.ID, top.ID, "继续", []string{b.ID}, nil)
	req, _ := d.pop()
	if strings.Contains(req.Prompt, "sensitive-record") || strings.Contains(req.Prompt, "private-change.patch") || !strings.Contains(req.Prompt, "普通结论") {
		t.Fatal(req.Prompt)
	}
}

func TestChannelCustomKeywordAndSpacedRoles(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	ctx := context.Background()
	ch.Collaboration = Collaboration{RoutesCustomized: true, Routes: []TaskRoute{{Name: "Data QA", Keywords: []string{"trace", "jd"}, Description: "核验数据", MemberID: b.ID}, {Name: "Data", Keywords: []string{"trace"}, MemberID: a.ID}}}
	if _, err := h.store.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	if _, ok := ch.RouteDuty(RoleDev); ok {
		t.Fatal("deleted builtin still routes")
	}
	if _, ok := ch.MatchTask("trace"); ok {
		t.Fatal("ambiguous keywords")
	}
	h.SendUserMessage(ctx, ch.ID, top.ID, "JD Trace")
	req, ok := d.pop()
	if !ok || req.Member.ID != b.ID || !strings.Contains(req.Prompt, "核验数据") {
		t.Fatal("keyword route failed")
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, b.ID, "done")
	h.SendUserMessage(ctx, ch.ID, top.ID, "@dev JD Trace")
	req, ok = d.pop()
	if !ok || req.Member.ID != a.ID {
		t.Fatal("explicit mention lost")
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, a.ID, "[[请求:role:Data QA verify this]]")
	req, ok = d.pop()
	if !ok || req.Member.ID != b.ID || !strings.Contains(req.Prompt, "assignment: verify this") {
		t.Fatal("spaced role not resolved")
	}
	if _, err := h.store.DeleteMember(b.ID); err != nil {
		t.Fatal(err)
	}
	fresh, err := h.store.GetChannel(ch.ID)
	if err != nil || fresh.Collaboration.Routes[0].MemberID != "" {
		t.Fatal("orphaned member", err)
	}
	fresh.Collaboration.Routes = append(fresh.Collaboration.Routes, TaskRoute{Name: " data   qa "})
	if _, err = h.store.UpdateChannel(fresh); err == nil {
		t.Fatal("duplicate route saved")
	}
}

func TestChannelDecisionAndDuplicateSwitches(t *testing.T) {
	h, d, c, top, a, b := team(t)
	c.Collaboration.DisableDecisionPause = true
	c.Collaboration.DisableDuplicateDetect = true
	if _, err := h.store.UpdateChannel(c); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	h.SendUserMessage(ctx, c.ID, top.ID, "核实")
	d.pop()
	for i := 0; i < 2; i++ {
		h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "[[待决:是否继续]]\n[[请求:@qa 查日志]]")
		if req, ok := d.pop(); !ok || req.Member.ID != b.ID {
			t.Fatal("request stopped", i)
		}
		h.OnTurnDone(ctx, c.ID, top.ID, b.ID, "[[请求:@dev 核实]]")
		if req, ok := d.pop(); !ok || req.Member.ID != a.ID {
			t.Fatal("return request stopped", i)
		}
	}
	w, err := h.store.Workspace(top.ID)
	if err != nil || len(w.Notes) != 2 {
		t.Fatal(w.Notes, err)
	}
}
