package sidequery

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

type fakeDriver struct{ started, cancelled int }

func (d *fakeDriver) SendTurn(context.Context, channels.TurnRequest) error { d.started++; return nil }
func (d *fakeDriver) CancelMember(string, string, string)                  { d.cancelled++ }
func (d *fakeDriver) CloseMember(string, string, string)                   {}
func fixture(t *testing.T) (*Engine, *channels.Store, *channels.Hub, *fakeDriver, channels.Channel, channels.Topic, channels.Member) {
	t.Helper()
	store, err := channels.Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ch, err := store.CreateChannel(channels.Channel{Name: "研发", ProjectKey: "project"})
	if err != nil {
		t.Fatal(err)
	}
	top, err := store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "测试"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev", DisplayName: "打杂的", AgentKind: "claudeCode", WorkDir: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	d := &fakeDriver{}
	hub := channels.NewHub(store, d, nil)
	e := New(store, hub, nil)
	e.enabled = func() bool { return true }
	return e, store, hub, d, ch, top, m
}
func TestSideQueryDoesNotInterruptOrQueue(t *testing.T) {
	e, store, hub, d, ch, top, m := fixture(t)
	ctx := context.Background()
	for _, task := range []string{"准备测试", "排队任务"} {
		if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, task, []string{m.ID}, nil); err != nil {
			t.Fatal(err)
		}
	}
	before := hub.MemberStatus(ch.ID, top.ID, m.ID)
	messages, _ := store.ListTopicMessages(top.ID, 0)
	e.model = func(_ context.Context, prompt string) (string, error) {
		if !strings.Contains(prompt, "准备测试") || strings.Contains(prompt, "排队任务") {
			t.Errorf("wrong evidence: %s", prompt)
		}
		return "当前任务是准备测试 [1]", nil
	}
	principal := Principal{Key: "desktop"}
	r := Request{RequestID: "progress", ChannelID: ch.ID, TopicID: top.ID, Target: "打杂的", Kind: "progress"}
	result, err := e.Query(ctx, principal, r)
	if err != nil || len(result.Members) != 1 || *result.Members[0].Queue != 1 || result.Members[0].State != channels.MemberRunning {
		t.Fatalf("%+v %v", result, err)
	}
	r.Kind = "btw"
	r.Question = "为什么？"
	r.RequestID = "ask"
	result, err = e.Query(ctx, principal, r)
	if err != nil || result.Answer == "" {
		t.Fatalf("%+v %v", result, err)
	}
	r.Previous = &FollowUp{MemberID: m.ID, SnapshotID: result.Members[0].SnapshotID, Question: "上轮提问", Answer: "之前的回答 [7]"}
	for _, same := range []bool{true, false} {
		r.RequestID += "x"
		if !same {
			r.Previous.SnapshotID++
		}
		e.model = func(_ context.Context, prompt string) (string, error) {
			if strings.Contains(prompt, "之前的回答") != same || strings.Contains(prompt, "[7]") {
				t.Fatalf("unexpected follow-up context: %s", prompt)
			}
			return "继续测试 [1]", nil
		}
		if _, err := e.Query(ctx, principal, r); err != nil {
			t.Fatal(err)
		}
	}
	after := hub.MemberStatus(ch.ID, top.ID, m.ID)
	now, _ := store.ListTopicMessages(top.ID, 0)
	if !reflect.DeepEqual(before, after) || len(messages) != len(now) || d.started != 1 || d.cancelled != 0 {
		t.Fatalf("task changed before=%+v after=%+v, calls=%+v", before, after, d)
	}
	if _, err := hub.SendUserMessageWithOptions(ctx, ch.ID, top.ID, "/btw 为什么", []string{m.ID}, nil, true); err == nil {
		t.Fatal("side command reached task handler")
	}
	hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "完成")
	if d.started != 2 || d.cancelled != 0 {
		t.Fatalf("queued task did not run exactly once: %+v", d)
	}
	hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "完成排队任务")
}
func TestSideQueryGroupOnlyDeliveredEvidence(t *testing.T) {
	e, store, _, _, ch, top, m := fixture(t)
	ctx := context.Background()
	msg, err := store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderID: m.ID, SenderType: channels.SenderMember, Text: "私密未同步全文", Status: channels.MessageDone})
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	e.model = func(_ context.Context, prompt string) (string, error) {
		calls++
		if strings.Contains(prompt, "私密未同步全文") || strings.Contains(prompt, "sk-secret") || strings.Contains(prompt, "/Users/wu/") {
			t.Errorf("private/secret evidence: %s", prompt)
		}
		if !strings.Contains(prompt, "公开结果") {
			t.Errorf("missing evidence: %s", prompt)
		}
		return "公开结果 [1]", nil
	}
	r := Request{RequestID: "q", ChannelID: ch.ID, TopicID: top.ID, MemberID: m.ID, Kind: "btw", Question: "结果如何"}
	p := Principal{Key: "group", Group: true, Public: func(string) []Reference {
		return []Reference{{msg.ID, "公开结果\napi_key=sk-secret\n/Users/wu/project"}}
	}}
	res, err := e.Query(ctx, p, r)
	if err != nil || res.Degraded == "" || calls != 0 {
		t.Fatalf("disabled %+v %v", res, err)
	}
	p.GroupAI = true
	res, err = e.Query(ctx, p, r)
	if err != nil || res.Answer == "" || calls != 1 || res.Members[0].Queue != nil {
		t.Fatalf("group %+v %v", res, err)
	}
	res, err = e.Query(ctx, p, r)
	if err != nil || res.Degraded == "" || calls != 1 {
		t.Fatalf("duplicate %+v %v", res, err)
	}
}
func TestSideQueryRevocationAndNewTurnDiscard(t *testing.T) {
	e, _, hub, _, ch, top, m := fixture(t)
	ctx := context.Background()
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "task", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	var allowed atomic.Bool
	allowed.Store(true)
	p := Principal{Key: "desktop", Authorize: allowed.Load}
	r := Request{RequestID: "revoked", ChannelID: ch.ID, TopicID: top.ID, MemberID: m.ID, Kind: "btw", Question: "why"}
	e.model = func(context.Context, string) (string, error) { allowed.Store(false); return "result [1]", nil }
	res, err := e.Query(ctx, p, r)
	if err == nil || res.Answer != "" || len(res.Members) != 0 {
		t.Fatalf("revoked result %+v %v", res, err)
	}
	allowed.Store(true)
	r.RequestID = "changed"
	e.model = func(context.Context, string) (string, error) {
		hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "done")
		if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "next", []string{m.ID}, nil); err != nil {
			t.Fatal(err)
		}
		return "old [1]", nil
	}
	res, err = e.Query(ctx, p, r)
	if err != nil || !res.Changed || res.Answer != "" {
		t.Fatalf("old result %+v %v", res, err)
	}
	hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "done")
}
func TestSideJobsCancelIndependentQuery(t *testing.T) {
	e, _, hub, _, ch, top, m := fixture(t)
	ctx := context.Background()
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "task", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	entered, done := make(chan struct{}), make(chan struct{})
	e.model = func(ctx context.Context, _ string) (string, error) {
		close(entered)
		<-ctx.Done()
		close(done)
		return "", ctx.Err()
	}
	j := NewJobs(e)
	defer j.Close()
	p := Principal{Key: "desktop"}
	r := Request{RequestID: "job", ChannelID: ch.ID, TopicID: top.ID, MemberID: m.ID, Kind: "btw", Question: "why"}
	if err := j.Start(p, r); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("model did not start")
	}
	j.Cancel(Principal{Key: "other"}, r.RequestID)
	select {
	case <-done:
		t.Fatal("other actor cancelled")
	default:
	}
	j.Cancel(p, r.RequestID)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("model not cancelled")
	}
	status, err := j.Poll(p, r.RequestID)
	if err != nil || !status.Done || status.Error != "cancelled" || hub.MemberStatus(ch.ID, top.ID, m.ID).State != channels.MemberRunning {
		t.Fatalf("%+v %v", status, err)
	}
	hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "done")
}
