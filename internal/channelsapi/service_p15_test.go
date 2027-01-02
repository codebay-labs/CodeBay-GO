package channelsapi

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

// p15Events records the broadcast payloads emitted through emitMeta.
type p15Events struct {
	mu   sync.Mutex
	meta []channels.ChangeEvent
}

func (e *p15Events) broadcast(_ string, payload any) {
	ev, ok := payload.(channels.ChangeEvent)
	if !ok {
		return
	}
	e.mu.Lock()
	e.meta = append(e.meta, ev)
	e.mu.Unlock()
}

func (e *p15Events) countMeta(channelID, topicID string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, ev := range e.meta {
		if ev.ChannelID == channelID && ev.TopicID == topicID {
			n++
		}
	}
	return n
}

func (e *p15Events) hasMeta(channelID, topicID string) bool {
	return e.countMeta(channelID, topicID) > 0
}

type p15Response struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *protocol.Error `json:"error"`
}

func p15NewService(t *testing.T) (*Service, *rpc.Registry, *p15Events) {
	t.Helper()
	ev := &p15Events{}
	svc, err := New(Options{
		DBPath:    filepath.Join(t.TempDir(), "channels-p15.sqlite"),
		Broadcast: ev.broadcast,
	})
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	t.Cleanup(svc.Close)
	reg := rpc.NewRegistry()
	svc.Register(reg)
	return svc, reg, ev
}

// p15CreateChannel creates a shared project channel with one online remote
// member whose avatar lives only on the wire projection.
func p15CreateChannel(t *testing.T, svc *Service) (channels.Channel, channels.Member) {
	t.Helper()
	ch, err := svc.store.CreateChannel(channels.Channel{
		ProjectKey:     "work/my-app",
		Name:           "dev-a",
		IsolationMode:  channels.IsolationShared,
		Collaboration:  channels.Collaboration{},
		Members:        nil,
		KnowledgeCount: 0,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	dev, err := svc.store.AddMember(channels.Member{
		ChannelID:   ch.ID,
		Handle:      "dev-a",
		DisplayName: "Dev A",
		AgentKind:   "codex",
		Remote:      "dev-a",
		WorkDir:     t.TempDir(),
		Avatar:      "portrait:p15",
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("add member: %v", err)
	}
	ch, err = svc.store.GetChannel(ch.ID)
	if err != nil {
		t.Fatalf("reload channel: %v", err)
	}
	if len(ch.Topics) == 0 {
		t.Fatalf("channel %s has no main topic", ch.ID)
	}
	return ch, dev
}

// p15UseFakeHub replaces the side-query hub with one that only records turns
// and lets the test complete attempts deterministically.
func p15UseFakeHub(t *testing.T, svc *Service) *fakeDaemonDriver {
	t.Helper()
	drv := &fakeDaemonDriver{}
	hub := channels.NewHub(svc.store, drv, nil)
	hub.SetOnEvent(func(ev channels.ChangeEvent) {
		if svc.broadcast != nil {
			svc.broadcast(protocol.EventChannelEvent, ev)
		}
	})
	svc.hub = hub
	return drv
}

func p15StartTurn(t *testing.T, svc *Service, drv *fakeDaemonDriver, channelID, topicID, memberID, text string) channels.TurnRequest {
	t.Helper()
	ctx := context.Background()
	if _, err := svc.hub.SendUserMessageWithMentions(ctx, channelID, topicID, text, []string{memberID}, nil); err != nil {
		t.Fatalf("send user message: %v", err)
	}
	req, ok := drv.pop()
	if !ok {
		t.Fatal("turn was not routed to the member")
	}
	if req.Member.ID != memberID {
		t.Fatalf("turn routed to member %q, want %q", req.Member.ID, memberID)
	}
	return req
}

func p15Request(t *testing.T, reg *rpc.Registry, ctx context.Context, method string, params any, idemKey string) p15Response {
	t.Helper()
	env := map[string]any{"id": "p15", "method": method}
	if params != nil {
		env["params"] = params
	}
	if idemKey != "" {
		env["idempotency_key"] = idemKey
	}
	payload, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal request %s: %v", method, err)
	}
	var out p15Response
	if err := json.Unmarshal(reg.Handle(ctx, payload), &out); err != nil {
		t.Fatalf("decode response %s: %v", method, err)
	}
	return out
}

func p15OK(t *testing.T, resp p15Response, what string) json.RawMessage {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("%s: unexpected error code=%s message=%s", what, resp.Error.Code, resp.Error.Message)
	}
	return resp.Result
}

func p15Decode[T any](t *testing.T, raw json.RawMessage, what string) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s: decode %T: %v (raw=%s)", what, out, err, raw)
	}
	return out
}

func p15RawMap(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode object: %v (raw=%s)", err, raw)
	}
	return out
}

func p15RawBool(t *testing.T, raw json.RawMessage, key string) bool {
	t.Helper()
	m := p15RawMap(t, raw)
	v, ok := m[key].(bool)
	if !ok {
		t.Fatalf("result %s missing bool %q", raw, key)
	}
	return v
}

func p15AssertMemberAvatar(t *testing.T, channel map[string]any, handle, want string) {
	t.Helper()
	members, _ := channel["members"].([]any)
	for _, item := range members {
		m, _ := item.(map[string]any)
		if m["handle"] != handle {
			continue
		}
		if m["avatar"] != want {
			t.Fatalf("member %s avatar = %v, want %q", handle, m["avatar"], want)
		}
		if _, has := m["Avatar"]; has {
			t.Fatalf("member %s leaked Go field name: %v", handle, m)
		}
		return
	}
	t.Fatalf("member %s missing from channel payload: %v", handle, channel["members"])
}

func p15Append(t *testing.T, svc *Service, msg channels.Message) channels.Message {
	t.Helper()
	msg.Source = channels.SourceCodeBayUI
	msg.Status = channels.MessageDone
	out, err := svc.store.AppendMessage(msg)
	if err != nil {
		t.Fatalf("append message: %v", err)
	}
	return out
}

func p15OpenDM(t *testing.T, reg *rpc.Registry, ctx context.Context, params map[string]any) (string, map[string]any) {
	t.Helper()
	raw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsOpenDM, params, ""), "channels.dm.open")
	out := p15Decode[struct {
		ID      string         `json:"id"`
		Channel map[string]any `json:"channel"`
	}](t, raw, "dm.open")
	if out.ID == "" || out.Channel == nil {
		t.Fatalf("dm.open missing id/channel: %s", raw)
	}
	if out.Channel["id"] != out.ID {
		t.Fatalf("dm.open id=%q channel.id=%v", out.ID, out.Channel["id"])
	}
	return out.ID, out.Channel
}

func TestP15WireMetadataAndChannelRPCs(t *testing.T) {
	svc, reg, ev := p15NewService(t)
	ctx := context.Background()
	ch, dev := p15CreateChannel(t, svc)
	mainID := ch.Topics[0].ID

	devB, err := svc.store.AddMember(channels.Member{
		ChannelID:   ch.ID,
		Handle:      "dev-b",
		DisplayName: "Dev B",
		AgentKind:   "codex",
		WorkDir:     t.TempDir(),
		Avatar:      "group:7",
		Enabled:     true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Saving a message populates Channel.KnowledgeCount so the wire wrapper
	// has a non-zero value to transmit.
	msg := p15Append(t, svc, channels.Message{
		ChannelID: ch.ID, TopicID: mainID,
		SenderType: channels.SenderMember, SenderID: dev.ID, SenderName: "Dev A",
		Text: "wire meta snapshot",
	})
	if _, err := svc.store.SaveMessageToKnowledge(ch.ID, mainID, msg.ID); err != nil {
		t.Fatalf("save knowledge: %v", err)
	}
	p15Append(t, svc, channels.Message{
		ChannelID: ch.ID, TopicID: mainID,
		SenderType: channels.SenderMember, SenderID: dev.ID, SenderName: "Dev A",
		Text: "preview line",
	})

	ch, err = svc.store.GetChannel(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ch.KnowledgeCount != 1 {
		t.Fatalf("KnowledgeCount = %d, want 1", ch.KnowledgeCount)
	}

	// The plain channel types keep KnowledgeCount and Member.Avatar hidden so
	// prompts and persisted payloads do not grow.
	plainMember, _ := json.Marshal(ch.Members[0])
	if strings.Contains(string(plainMember), "avatar") || strings.Contains(string(plainMember), "Avatar") {
		t.Fatalf("channels.Member leaked avatar: %s", plainMember)
	}
	plainChannel, _ := json.Marshal(ch)
	if strings.Contains(string(plainChannel), "knowledge_count") || strings.Contains(string(plainChannel), "KnowledgeCount") {
		t.Fatalf("channels.Channel leaked knowledge_count: %s", plainChannel)
	}

	wire := channelWithWireMeta(ch)
	if wire.KnowledgeCount != 1 || len(wire.Members) != len(ch.Members) {
		t.Fatalf("channelWithWireMeta = {knowledge=%d members=%d}", wire.KnowledgeCount, len(wire.Members))
	}
	wireRaw, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	wireMap := p15RawMap(t, wireRaw)
	if wireMap["knowledge_count"] != float64(1) {
		t.Fatalf("wire knowledge_count = %v", wireMap["knowledge_count"])
	}
	if _, has := wireMap["Channel"]; has {
		t.Fatalf("embedded fields were not flattened: %s", wireRaw)
	}
	if _, has := wireMap["KnowledgeCount"]; has {
		t.Fatalf("wire used Go field name: %s", wireRaw)
	}
	p15AssertMemberAvatar(t, wireMap, "dev-a", "portrait:p15")
	p15AssertMemberAvatar(t, wireMap, "dev-b", "group:7")

	// channels.list desktop returns wrapped channels; mobile keeps mobileChannels.
	listRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsList, map[string]any{"mobile": false}, ""), "channels.list")
	listItems := p15Decode[[]map[string]any](t, listRaw, "list")
	if len(listItems) != 1 || listItems[0]["id"] != ch.ID {
		t.Fatalf("channels.list desktop = %s", listRaw)
	}
	if listItems[0]["knowledge_count"] != float64(1) {
		t.Fatalf("list knowledge_count = %v", listItems[0]["knowledge_count"])
	}
	p15AssertMemberAvatar(t, listItems[0], "dev-a", "portrait:p15")

	all, err := svc.store.ListChannels()
	if err != nil {
		t.Fatal(err)
	}
	wantMobile, err := json.Marshal(mobileChannels(all))
	if err != nil {
		t.Fatal(err)
	}
	mobileRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsList, map[string]any{"mobile": true}, ""), "channels.list mobile")
	if string(mobileRaw) != string(wantMobile) {
		t.Fatalf("channels.list mobile drifted:\n got %s\nwant %s", mobileRaw, wantMobile)
	}

	getRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsGet, map[string]any{"id": ch.ID}, ""), "channels.get")
	if string(getRaw) != string(wireRaw) {
		t.Fatalf("channels.get wire mismatch:\n got %s\nwant %s", getRaw, wireRaw)
	}

	// channels.create returns the wrapper too.
	createRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsCreate, map[string]any{
		"project_key": "work/my-app", "name": "dev-create",
	}, ""), "channels.create")
	created := p15Decode[channelRPCResponse](t, createRaw, "create")
	if created.ID == "" || created.Name != "dev-create" || created.ProjectKey != "work/my-app" {
		t.Fatalf("channels.create = %s", createRaw)
	}
	if _, has := p15RawMap(t, createRaw)["Channel"]; has {
		t.Fatalf("channels.create not flattened: %s", createRaw)
	}

	// channels.update returns the wrapper with refreshed member avatars.
	updateRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsUpdate, map[string]any{
		"id": ch.ID, "project_key": "work/my-app", "name": "dev-a-renamed", "isolation_mode": "shared",
	}, ""), "channels.update")
	afterUpdate, err := svc.store.GetChannel(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantUpdate, err := json.Marshal(channelWithWireMeta(afterUpdate))
	if err != nil {
		t.Fatal(err)
	}
	if string(updateRaw) != string(wantUpdate) {
		t.Fatalf("channels.update wire mismatch:\n got %s\nwant %s", updateRaw, wantUpdate)
	}
	if afterUpdate.Name != "dev-a-renamed" {
		t.Fatalf("update name = %q", afterUpdate.Name)
	}
	p15AssertMemberAvatar(t, p15RawMap(t, updateRaw), "dev-a", "portrait:p15")

	// Channel avatar & pinned RPCs each persist and emit metadata.
	metaBefore := ev.countMeta(ch.ID, "")
	avatarRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsSetAvatar, map[string]any{"id": ch.ID, "avatar": "group:42"}, ""), "channels.setAvatar")
	if !p15RawBool(t, avatarRaw, "ok") {
		t.Fatalf("setAvatar = %s", avatarRaw)
	}
	ch, err = svc.store.GetChannel(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ch.Avatar != "group:42" {
		t.Fatalf("avatar = %q", ch.Avatar)
	}
	if ev.countMeta(ch.ID, "") <= metaBefore {
		t.Fatal("setAvatar did not emit meta")
	}
	metaBefore = ev.countMeta(ch.ID, "")
	pinRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsSetPinned, map[string]any{"id": ch.ID, "pinned": true}, ""), "channels.setPinned")
	if !p15RawBool(t, pinRaw, "ok") {
		t.Fatalf("setPinned = %s", pinRaw)
	}
	ch, err = svc.store.GetChannel(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !ch.Pinned {
		t.Fatal("pinned was not persisted")
	}
	if ev.countMeta(ch.ID, "") <= metaBefore {
		t.Fatal("setPinned did not emit meta")
	}
	if resp := p15Request(t, reg, ctx, protocol.MethodChannelsSetAvatar, map[string]any{"id": "ch-missing", "avatar": "x"}, ""); resp.Error == nil {
		t.Fatal("setAvatar on missing channel succeeded")
	}
	if resp := p15Request(t, reg, ctx, protocol.MethodChannelsSetPinned, map[string]any{"id": "ch-missing", "pinned": true}, ""); resp.Error == nil {
		t.Fatal("setPinned on missing channel succeeded")
	}

	// Previews reflect the latest message in the main topic.
	previewRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsChannelPreviews, nil, ""), "channels.channelPreviews")
	previews := p15Decode[map[string]channels.ChannelPreview](t, previewRaw, "channelPreviews")
	pv, ok := previews[ch.ID]
	if !ok || pv.Text != "preview line" {
		t.Fatalf("preview for %s = %+v (all=%+v)", ch.ID, pv, previews)
	}

	// Member and profile reads expose avatars only on the wire.
	prof, _, err := svc.store.PromoteMemberToProfile(dev.ID, "Dev A Profile")
	if err != nil {
		t.Fatal(err)
	}
	profB, _, err := svc.store.PromoteMemberToProfile(devB.ID, "Dev B Profile")
	if err != nil {
		t.Fatal(err)
	}
	memberRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsMemberGet, map[string]any{"member_id": dev.ID}, ""), "channels.member.get")
	memberWire := p15Decode[memberRPCResponse](t, memberRaw, "member.get")
	if memberWire.ID != dev.ID || memberWire.Handle != "dev-a" || memberWire.Avatar != "portrait:p15" {
		t.Fatalf("member.get = %+v", memberWire)
	}
	memberMap := p15RawMap(t, memberRaw)
	if memberMap["avatar"] != "portrait:p15" {
		t.Fatalf("member.get wire avatar = %v", memberMap["avatar"])
	}
	if _, has := memberMap["Avatar"]; has {
		t.Fatalf("member.get used Go field name: %s", memberRaw)
	}
	if resp := p15Request(t, reg, ctx, protocol.MethodChannelsMemberGet, map[string]any{"member_id": "mem-missing"}, ""); resp.Error == nil {
		t.Fatal("member.get on missing member succeeded")
	}

	profileRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsProfilesGet, map[string]any{"id": prof.ID}, ""), "channels.profiles.get")
	gotProf := p15Decode[channels.MemberProfile](t, profileRaw, "profiles.get")
	if gotProf.ID != prof.ID || gotProf.Name != "Dev A Profile" {
		t.Fatalf("profiles.get = %+v", gotProf)
	}
	if resp := p15Request(t, reg, ctx, protocol.MethodChannelsProfilesGet, map[string]any{"id": "prof-missing"}, ""); resp.Error == nil {
		t.Fatal("profiles.get on missing profile succeeded")
	}

	// DM opens keep the legacy id field and add the wrapped channel.
	dmID, dmChannel := p15OpenDM(t, reg, ctx, map[string]any{"profile_id": prof.ID})
	if dmChannel["kind"] != "dm" || dmChannel["dm_profile_id"] != prof.ID {
		t.Fatalf("dm.open(profile) = %+v", dmChannel)
	}
	if !ev.hasMeta(dmID, "") {
		t.Fatal("dm.open(profile) did not emit meta")
	}
	p15AssertMemberAvatar(t, dmChannel, "dev-a", "portrait:p15")
	againID, _ := p15OpenDM(t, reg, ctx, map[string]any{"profile_id": prof.ID})
	if againID != dmID {
		t.Fatalf("dm.open(profile) reused = %q, want %q", againID, dmID)
	}
	groupDMID, groupDM := p15OpenDM(t, reg, ctx, map[string]any{"group_id": ch.ID, "member_id": devB.ID})
	if groupDM["kind"] != "dm" || groupDM["dm_profile_id"] != profB.ID {
		t.Fatalf("dm.open(group) = %+v", groupDM)
	}
	if groupDMID == dmID {
		t.Fatalf("group dm.open reused profile DM %q", dmID)
	}
	p15AssertMemberAvatar(t, groupDM, "dev-b", "group:7")
	if resp := p15Request(t, reg, ctx, protocol.MethodChannelsOpenDM, map[string]any{"group_id": ch.ID, "member_id": "mem-missing"}, ""); resp.Error == nil || resp.Error.Code != protocol.CodeInvalidParams {
		t.Fatalf("dm.open invalid member: %+v", resp.Error)
	}

	// Known sessions start empty and include session ids persisted on topic members.
	emptyKnown := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsKnownSessions, nil, ""), "knownSessions empty")
	if strings.TrimSpace(string(emptyKnown)) != "{}" {
		t.Fatalf("knownSessions empty = %s, want {}", emptyKnown)
	}
	if err := svc.store.UpdateTopicMemberSession(mainID, dev.ID, "sess-p15-known"); err != nil {
		t.Fatal(err)
	}
	knownRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsKnownSessions, nil, "knownSessions"), "knownSessions")
	known := p15Decode[map[string]bool](t, knownRaw, "knownSessions")
	if !known["sess-p15-known"] {
		t.Fatalf("knownSessions = %+v", known)
	}
}

func TestP15TopicLifecycleAndState(t *testing.T) {
	svc, reg, ev := p15NewService(t)
	ctx := context.Background()
	ch, dev := p15CreateChannel(t, svc)
	mainID := ch.Topics[0].ID

	// channels.topic.get returns the stored topic.
	topRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsTopicGet, map[string]any{"topic_id": mainID}, ""), "topic.get")
	top := p15Decode[channels.Topic](t, topRaw, "topic.get")
	if top.ID != mainID || top.ChannelID != ch.ID || !top.IsMain {
		t.Fatalf("topic.get = %+v", top)
	}

	// topic.default returns the existing main topic without emitting metadata.
	before := ev.countMeta(ch.ID, "")
	defRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsTopicDefault, map[string]any{"channel_id": ch.ID}, ""), "topic.default")
	def := p15Decode[map[string]any](t, defRaw, "topic.default")
	if def["topic_id"] != mainID || len(def) != 1 {
		t.Fatalf("topic.default existing = %s", defRaw)
	}
	if ev.countMeta(ch.ID, "") != before {
		t.Fatal("topic.default emitted meta for an existing topic")
	}

	// Deleting the main topic forces both creation paths. DefaultTopicID creates
	// "默认对话" while EnsureMainTopic creates "群消息".
	if _, err := svc.store.DeleteTopic(mainID); err != nil {
		t.Fatalf("delete main topic: %v", err)
	}
	defRaw = p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsTopicDefault, map[string]any{"channel_id": ch.ID}, ""), "topic.default create")
	def = p15Decode[map[string]any](t, defRaw, "topic.default create")
	defaultID, _ := def["topic_id"].(string)
	if defaultID == "" || len(def) != 1 {
		t.Fatalf("topic.default created = %s", defRaw)
	}
	if !ev.hasMeta(ch.ID, defaultID) {
		t.Fatal("topic.default did not emit meta for the created topic")
	}
	createdTop, err := svc.store.GetTopic(defaultID)
	if err != nil {
		t.Fatal(err)
	}
	if !createdTop.IsMain || createdTop.Title != "默认对话" {
		t.Fatalf("default created topic = %+v", createdTop)
	}
	if _, err := svc.store.DeleteTopic(defaultID); err != nil {
		t.Fatalf("delete default topic: %v", err)
	}

	mainRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsTopicDefault, map[string]any{"channel_id": ch.ID, "ensure_main": true}, ""), "topic.default ensure_main")
	mainOut := p15Decode[struct {
		TopicID string         `json:"topic_id"`
		Topic   channels.Topic `json:"topic"`
	}](t, mainRaw, "topic.default ensure_main")
	if mainOut.TopicID == "" || mainOut.Topic.ID != mainOut.TopicID || !mainOut.Topic.IsMain || mainOut.Topic.Title != "群消息" {
		t.Fatalf("topic.default ensure_main = %s", mainRaw)
	}
	if !ev.hasMeta(ch.ID, mainOut.TopicID) {
		t.Fatal("topic.default ensure_main did not emit meta for the created topic")
	}
	stateTopic := mainOut.TopicID

	// Topic state: pending count, member sync, latest publication and paging.
	drv := p15UseFakeHub(t, svc)
	if err := svc.store.UpdateTopicMemberSession(stateTopic, dev.ID, "sess-p15-state"); err != nil {
		t.Fatal(err)
	}
	req := p15StartTurn(t, svc, drv, ch.ID, stateTopic, dev.ID, "请看这个导出问题")
	svc.hub.CompleteAttempt(ctx, ch.ID, stateTopic, dev.ID, req.Attempt, "[[待决:需要确认导出范围]]\n导出接口已准备好。", 0, nil)

	stateRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsTopicState, map[string]any{"topic_id": stateTopic, "limit": 10}, ""), "topic.state")
	state := p15Decode[topicStateResponse](t, stateRaw, "topic.state")
	if state.PendingCount != 1 {
		t.Fatalf("pending_count = %d, want 1", state.PendingCount)
	}
	if len(state.Messages) != 2 || state.Older {
		t.Fatalf("full page messages=%d older=%v", len(state.Messages), state.Older)
	}
	if state.Messages[0].SenderType != channels.SenderUser || state.Messages[1].SenderType != channels.SenderMember {
		t.Fatalf("message order/senders = %q then %q", state.Messages[0].SenderType, state.Messages[1].SenderType)
	}
	if state.Latest != state.Messages[1].ID {
		t.Fatalf("latest = %d, want %d", state.Latest, state.Messages[1].ID)
	}
	syncEntry, ok := state.Sync[dev.ID]
	if !ok || syncEntry.SessionID != "sess-p15-state" {
		t.Fatalf("sync[%s] = %+v (all=%+v)", dev.ID, syncEntry, state.Sync)
	}
	if syncEntry.LatestMsgID != state.Messages[1].ID || syncEntry.ReadSeq == 0 {
		t.Fatalf("sync entry = %+v", syncEntry)
	}
	rawState := p15RawMap(t, stateRaw)
	if rawState["pending_count"] != float64(1) || rawState["older"] != false || rawState["latest"] != float64(state.Latest) {
		t.Fatalf("topic.state raw fields = %v", rawState)
	}

	// A single-message page reports older=true and drops the oldest message.
	pageRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsTopicState, map[string]any{"topic_id": stateTopic, "limit": 1}, ""), "topic.state page")
	page := p15Decode[topicStateResponse](t, pageRaw, "topic.state page")
	if !page.Older || len(page.Messages) != 1 || page.Messages[0].ID != state.Messages[1].ID {
		t.Fatalf("paged state = %+v", page)
	}
	if page.PendingCount != 1 || page.Latest != state.Latest {
		t.Fatalf("paged counts = pending %d latest %d", page.PendingCount, page.Latest)
	}

	// Member state exposes the session and persisted read cursor.
	if err := svc.store.UpdateTopicMemberLastSeen(stateTopic, dev.ID, state.Latest); err != nil {
		t.Fatal(err)
	}
	memberStateRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsTopicMemberState, map[string]any{
		"topic_id": stateTopic, "member_id": dev.ID,
	}, ""), "topic.memberState")
	memberState := p15Decode[struct {
		SessionID string `json:"session_id"`
		LastSeen  int64  `json:"last_seen"`
	}](t, memberStateRaw, "topic.memberState")
	if memberState.SessionID != "sess-p15-state" || memberState.LastSeen != state.Latest {
		t.Fatalf("topic.memberState = %+v", memberState)
	}
}

func TestP15TopicVerifyAndSystemNote(t *testing.T) {
	svc, reg, ev := p15NewService(t)
	ctx := context.Background()
	ch, _ := p15CreateChannel(t, svc)
	mainID := ch.Topics[0].ID
	p15UseFakeHub(t, svc)

	verifyParams := func(state string, exitCode int) map[string]any {
		return map[string]any{
			"channel_id": ch.ID,
			"topic_id":   mainID,
			"verify": map[string]any{
				"state":     state,
				"exit_code": exitCode,
				"command":   "go test ./internal/channelsapi",
				"output":    "ok",
			},
		}
	}

	failRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsTopicSetVerify, verifyParams(string(channels.VerifyFail), 1), ""), "topic.setVerify fail")
	failed := p15Decode[channels.Topic](t, failRaw, "topic.setVerify fail")
	if failed.ID != mainID || failed.Verify.State != channels.VerifyFail || failed.Status != channels.TopicOpen {
		t.Fatalf("verify fail topic = %+v", failed)
	}
	if failed.Verify.ExitCode != 1 || failed.Verify.Command != "go test ./internal/channelsapi" {
		t.Fatalf("verify payload = %+v", failed.Verify)
	}
	if !ev.hasMeta(ch.ID, mainID) {
		t.Fatal("topic.setVerify did not emit meta")
	}
	msgs, err := svc.store.ListTopicMessages(mainID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 0 {
		t.Fatalf("verify without system_note appended %d messages", len(msgs))
	}

	passParams := verifyParams(string(channels.VerifyPass), 0)
	passParams["system_note"] = "验证通过，可合并。"
	passRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsTopicSetVerify, passParams, ""), "topic.setVerify pass")
	passed := p15Decode[channels.Topic](t, passRaw, "topic.setVerify pass")
	if passed.Verify.State != channels.VerifyPass || passed.Status != channels.TopicResolved {
		t.Fatalf("verify pass topic = %+v", passed)
	}
	msgs, err = svc.store.ListTopicMessages(mainID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("verify with system_note appended %d messages, want 1", len(msgs))
	}
	if msgs[0].SenderType != channels.SenderSystem || msgs[0].SenderName != "System" || msgs[0].Text != "验证通过，可合并。" {
		t.Fatalf("verify system note = %+v", msgs[0])
	}

	noteRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsTopicPostSystemNote, map[string]any{
		"channel_id": ch.ID, "topic_id": mainID, "text": "system note from rpc",
	}, ""), "topic.postSystemNote")
	if !p15RawBool(t, noteRaw, "ok") {
		t.Fatalf("topic.postSystemNote = %s", noteRaw)
	}
	msgs, err = svc.store.ListTopicMessages(mainID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[1].SenderType != channels.SenderSystem || msgs[1].Text != "system note from rpc" {
		t.Fatalf("postSystemNote messages = %+v", msgs)
	}

	// Blank text is rejected by validation.
	if resp := p15Request(t, reg, ctx, protocol.MethodChannelsTopicPostSystemNote, map[string]any{
		"channel_id": ch.ID, "topic_id": mainID, "text": "   ",
	}, ""); resp.Error == nil || resp.Error.Code != protocol.CodeInvalidParams {
		t.Fatalf("blank system note error = %+v", resp.Error)
	}
}

func TestP15MessagesRPCs(t *testing.T) {
	svc, reg, _ := p15NewService(t)
	ctx := context.Background()
	ch, dev := p15CreateChannel(t, svc)
	mainID := ch.Topics[0].ID

	older := p15Append(t, svc, channels.Message{
		ChannelID: ch.ID, TopicID: mainID,
		SenderType: channels.SenderUser, SenderName: "User",
		Text: "old message about exports",
	})
	latest := p15Append(t, svc, channels.Message{
		ChannelID: ch.ID, TopicID: mainID,
		SenderType: channels.SenderMember, SenderID: dev.ID, SenderName: "Dev A",
		Text: "latest message about exports",
	})

	// Topic-scoped and id-only message reads.
	msgRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsMessagesGet, map[string]any{
		"topic_id": mainID, "message_id": latest.ID,
	}, ""), "messages.get topic")
	got := p15Decode[channels.Message](t, msgRaw, "messages.get topic")
	if got.ID != latest.ID || got.Text != latest.Text || got.TopicID != mainID {
		t.Fatalf("messages.get topic = %+v", got)
	}
	msgRaw = p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsMessagesGet, map[string]any{
		"message_id": older.ID,
	}, ""), "messages.get id")
	got = p15Decode[channels.Message](t, msgRaw, "messages.get id")
	if got.ID != older.ID || got.Text != older.Text {
		t.Fatalf("messages.get id = %+v", got)
	}
	other, _ := p15CreateChannel(t, svc)
	if resp := p15Request(t, reg, ctx, protocol.MethodChannelsMessagesGet, map[string]any{
		"topic_id": other.Topics[0].ID, "message_id": latest.ID,
	}, ""); resp.Error == nil {
		t.Fatal("messages.get with mismatched topic unexpectedly succeeded")
	}

	// Search IDs matches text and supports before_id paging.
	searchRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsMessagesSearchIDs, map[string]any{
		"topic_id": mainID, "query": "exports",
	}, ""), "messages.searchIDs")
	allIDs := p15Decode[[]int64](t, searchRaw, "messages.searchIDs")
	if !reflect.DeepEqual(allIDs, []int64{older.ID, latest.ID}) {
		t.Fatalf("searchIDs = %v, want [%d %d]", allIDs, older.ID, latest.ID)
	}
	searchRaw = p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsMessagesSearchIDs, map[string]any{
		"topic_id": mainID, "query": "exports", "before_id": latest.ID,
	}, ""), "messages.searchIDs before")
	beforeIDs := p15Decode[[]int64](t, searchRaw, "messages.searchIDs before")
	if !reflect.DeepEqual(beforeIDs, []int64{older.ID}) {
		t.Fatalf("searchIDs before = %v, want [%d]", beforeIDs, older.ID)
	}

	// Edit preview reports how many later messages and the last id it reaches.
	previewRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsEditPreview, map[string]any{
		"topic_id": mainID, "message_id": older.ID,
	}, ""), "editPreview")
	preview := p15Decode[editPreviewResponse](t, previewRaw, "editPreview")
	if preview.Count != 1 || preview.Through != latest.ID {
		t.Fatalf("editPreview = %+v, want count=1 through=%d", preview, latest.ID)
	}
	previewRaw = p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsEditPreview, map[string]any{
		"topic_id": mainID, "message_id": latest.ID,
	}, ""), "editPreview tail")
	preview = p15Decode[editPreviewResponse](t, previewRaw, "editPreview tail")
	if preview.Count != 0 || preview.Through != latest.ID {
		t.Fatalf("editPreview tail = %+v", preview)
	}
}

func TestP15ThreadAndKnowledgeRPCs(t *testing.T) {
	svc, reg, _ := p15NewService(t)
	ctx := context.Background()
	ch, dev := p15CreateChannel(t, svc)
	mainID := ch.Topics[0].ID

	// No threads yet: the summary map serializes as an empty object.
	sumRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsThreadSummaries, map[string]any{"channel_id": ch.ID}, ""), "thread.summaries empty")
	if strings.TrimSpace(string(sumRaw)) != "{}" {
		t.Fatalf("thread.summaries empty = %s, want {}", sumRaw)
	}

	parent := p15Append(t, svc, channels.Message{
		ChannelID: ch.ID, TopicID: mainID,
		SenderType: channels.SenderMember, SenderID: dev.ID, SenderName: "Dev A",
		Text: "Parent message that needs a focused discussion thread about exports",
	})
	other, otherDev := p15CreateChannel(t, svc)
	foreign := p15Append(t, svc, channels.Message{
		ChannelID: other.ID, TopicID: other.Topics[0].ID,
		SenderType: channels.SenderMember, SenderID: otherDev.ID, SenderName: "Dev A",
		Text: "foreign message",
	})

	openParams := map[string]any{"channel_id": ch.ID, "message_id": parent.ID}
	openRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsThreadOpen, openParams, ""), "thread.open")
	thread := p15Decode[channels.Topic](t, openRaw, "thread.open")
	if thread.ID == "" || thread.ParentMsgID != parent.ID || thread.ChannelID != ch.ID {
		t.Fatalf("thread.open = %+v", thread)
	}
	if thread.ParentMsgID != parent.ID {
		t.Fatalf("thread parent = %d, want %d", thread.ParentMsgID, parent.ID)
	}
	againRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsThreadOpen, openParams, ""), "thread.open reuse")
	again := p15Decode[channels.Topic](t, againRaw, "thread.open reuse")
	if again.ID != thread.ID {
		t.Fatalf("thread.open reused %q, want %q", again.ID, thread.ID)
	}

	// Cross-channel message ids are rejected without creating a thread.
	beforeThreads, err := svc.store.ListThreadSummaries(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if resp := p15Request(t, reg, ctx, protocol.MethodChannelsThreadOpen, map[string]any{
		"channel_id": ch.ID, "message_id": foreign.ID,
	}, ""); resp.Error == nil || resp.Error.Code != protocol.CodeInvalidParams {
		t.Fatalf("cross-channel thread.open error = %+v", resp.Error)
	}
	afterThreads, err := svc.store.ListThreadSummaries(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterThreads) != len(beforeThreads) {
		t.Fatalf("rejected thread.open created a topic: before=%d after=%d", len(beforeThreads), len(afterThreads))
	}
	if resp := p15Request(t, reg, ctx, protocol.MethodChannelsThreadOpen, map[string]any{
		"channel_id": ch.ID, "message_id": 999999,
	}, ""); resp.Error == nil || resp.Error.Code != protocol.CodeNotFound {
		t.Fatalf("missing message thread.open error = %+v", resp.Error)
	}

	// A reply in the thread shows up in the summary.
	p15Append(t, svc, channels.Message{
		ChannelID: ch.ID, TopicID: thread.ID,
		SenderType: channels.SenderMember, SenderID: dev.ID, SenderName: "Dev A",
		Text: "thread reply",
	})
	sumRaw = p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsThreadSummaries, map[string]any{"channel_id": ch.ID}, ""), "thread.summaries")
	summaries := p15Decode[map[int64]channels.ThreadSummary](t, sumRaw, "thread.summaries")
	summary, ok := summaries[parent.ID]
	if !ok {
		t.Fatalf("summary for parent %d missing: %+v", parent.ID, summaries)
	}
	if summary.TopicID != thread.ID || summary.ReplyCount != 1 {
		t.Fatalf("thread summary = %+v", summary)
	}

	// Knowledge saves require done non-system messages from group channels.
	saveRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsKnowledgeSaveMessage, map[string]any{
		"channel_id": ch.ID, "topic_id": mainID, "message_id": parent.ID,
	}, ""), "knowledge.saveMessage")
	item := p15Decode[channels.KnowledgeItem](t, saveRaw, "knowledge.saveMessage")
	if item.ID == "" || item.SourceMsgID != parent.ID || item.ChannelID != ch.ID || item.TopicID != mainID {
		t.Fatalf("knowledge item = %+v", item)
	}
	if item.Content != parent.Text {
		t.Fatalf("knowledge content = %q, want %q", item.Content, parent.Text)
	}
	savedRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsKnowledgeSavedIDs, map[string]any{"channel_id": ch.ID}, ""), "knowledge.savedIDs")
	saved := p15Decode[map[int64]bool](t, savedRaw, "knowledge.savedIDs")
	if !saved[parent.ID] {
		t.Fatalf("savedIDs = %+v", saved)
	}
	rawSaved := p15RawMap(t, savedRaw)
	if rawSaved[fmt.Sprintf("%d", parent.ID)] != true {
		t.Fatalf("savedIDs wire keys = %v", rawSaved)
	}

	systemNote := p15Append(t, svc, channels.Message{
		ChannelID: ch.ID, TopicID: mainID,
		SenderType: channels.SenderSystem, SenderName: "System",
		Text: "system message should not be saved",
	})
	if resp := p15Request(t, reg, ctx, protocol.MethodChannelsKnowledgeSaveMessage, map[string]any{
		"channel_id": ch.ID, "topic_id": mainID, "message_id": systemNote.ID,
	}, ""); resp.Error == nil {
		t.Fatal("saving a system message to knowledge unexpectedly succeeded")
	}
	if resp := p15Request(t, reg, ctx, protocol.MethodChannelsKnowledgeSaveMessage, map[string]any{
		"channel_id": ch.ID, "topic_id": mainID, "message_id": 999999,
	}, ""); resp.Error == nil {
		t.Fatal("saving a missing message to knowledge unexpectedly succeeded")
	}
}

func TestP15AutoTitleReachesHub(t *testing.T) {
	svc, reg, _ := p15NewService(t)
	ctx := context.Background()
	ch, dev := p15CreateChannel(t, svc)
	drv := p15UseFakeHub(t, svc)

	// Create with auto_title enables hub-driven title adoption, which only
	// happens once a completed turn emits the topic meta marker.
	createRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsTopicCreate, map[string]any{
		"channel_id": ch.ID, "title": "探索订单导出问题", "auto_title": true,
	}, ""), "topic.create auto_title")
	created := p15Decode[channels.Topic](t, createRaw, "topic.create auto_title")
	req := p15StartTurn(t, svc, drv, ch.ID, created.ID, dev.ID, "看看订单导出接口")
	svc.hub.CompleteAttempt(ctx, ch.ID, created.ID, dev.ID, req.Attempt, "[[topic:feature|订单导出接口开发]]\n接口已梳理完成。", 0, nil)
	top, err := svc.store.GetTopic(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if top.Title != "订单导出接口开发" || top.Kind != channels.TopicFeature {
		t.Fatalf("auto title after create = title %q kind %q", top.Title, top.Kind)
	}

	// Update with auto_title re-arms the provisional title for the new heading.
	updateRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsTopicUpdate, map[string]any{
		"id": created.ID, "title": "继续排查导出超时", "auto_title": true,
	}, ""), "topic.update auto_title")
	updated := p15Decode[channels.Topic](t, updateRaw, "topic.update auto_title")
	if updated.ID != created.ID || updated.Title != "继续排查导出超时" {
		t.Fatalf("topic.update auto_title = %+v", updated)
	}
	req = p15StartTurn(t, svc, drv, ch.ID, created.ID, dev.ID, "继续排查超时")
	svc.hub.CompleteAttempt(ctx, ch.ID, created.ID, dev.ID, req.Attempt, "[[topic:bug|修复订单导出超时]]\n已定位并修复。", 0, nil)
	top, err = svc.store.GetTopic(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if top.Title != "修复订单导出超时" || top.Kind != channels.TopicBug {
		t.Fatalf("auto title after update = title %q kind %q", top.Title, top.Kind)
	}
}

type p15PolicyCall struct {
	remote       string
	remotePolicy string
	sessionKey   string
	policies     []policy.Rule
	policyHost   string
}

type p15RemoteBridge struct {
	noopRemoteBridge
	ch chan p15PolicyCall
}

func (b *p15RemoteBridge) SetPolicies(_ context.Context, remote, sessionKey string, policies []policy.Rule, policyHost string) error {
	b.ch <- p15PolicyCall{remote: remote, sessionKey: sessionKey, policies: policies, policyHost: policyHost}
	return nil
}

func (b *p15RemoteBridge) waitCall(t *testing.T) p15PolicyCall {
	t.Helper()
	select {
	case call := <-b.ch:
		return call
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for remote policy push")
		return p15PolicyCall{}
	}
}

func TestP15PolicyChangesPushChannelPolicies(t *testing.T) {
	svc, reg, ev := p15NewService(t)
	ctx := context.Background()
	ch, dev := p15CreateChannel(t, svc)
	mainID := ch.Topics[0].ID

	devB, err := svc.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "dev-b", DisplayName: "Dev B",
		AgentKind: "codex", WorkDir: t.TempDir(), Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	bridge := &p15RemoteBridge{ch: make(chan p15PolicyCall, 8)}
	svc.SetRemoteBridge(bridge)

	// One online remote session for dev-a and one for a disabled dev-b that
	// must not receive policy pushes.
	svc.driver.mu.Lock()
	svc.driver.sess[channels.SessionKey(ch.ID, mainID, dev.ID)] = &daemonSession{remote: "dev-a", started: true}
	svc.driver.sess[channels.SessionKey(ch.ID, mainID, devB.ID)] = &daemonSession{remote: "dev-b", started: true}
	svc.driver.mu.Unlock()
	if err := svc.store.SetMemberEnabled(ch.ID, devB.ID, false); err != nil {
		t.Fatal(err)
	}
	devKey := channels.SessionKey(ch.ID, mainID, dev.ID)

	// policy.add
	addRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsPolicyAdd, map[string]any{
		"channel_id": ch.ID, "remote": "dev-a", "deny": "exec", "why": "keep production hosts untouched",
	}, ""), "policy.add")
	rule := p15Decode[policy.Rule](t, addRaw, "policy.add")
	if rule.ID == "" || rule.Deny != policy.CapExec {
		t.Fatalf("policy.add = %+v", rule)
	}
	call := bridge.waitCall(t)
	fresh, err := svc.store.GetChannel(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	freshDev, _ := fresh.MemberByID(dev.ID)
	wantRules := channels.MemberEffectivePolicies(fresh, freshDev)
	if call.remote != "dev-a" || call.sessionKey != devKey || call.policyHost != "dev-a" {
		t.Fatalf("policy.add push = %+v", call)
	}
	if !reflect.DeepEqual(call.policies, wantRules) || len(call.policies) != 1 {
		t.Fatalf("policy.add pushed %+v, want %+v", call.policies, wantRules)
	}
	if !ev.hasMeta(ch.ID, "") {
		t.Fatal("policy.add did not emit meta")
	}

	// policy.update
	updateRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsPolicyUpdate, map[string]any{
		"id": rule.ID, "channel_id": ch.ID, "remote": "dev-a", "deny": "write", "why": "no direct writes without review",
	}, ""), "policy.update")
	updatedRule := p15Decode[policy.Rule](t, updateRaw, "policy.update")
	if updatedRule.ID != rule.ID || updatedRule.Deny != policy.CapWrite {
		t.Fatalf("policy.update = %+v", updatedRule)
	}
	call = bridge.waitCall(t)
	if call.sessionKey != devKey || call.remote != "dev-a" || call.policyHost != "dev-a" {
		t.Fatalf("policy.update push = %+v", call)
	}
	if len(call.policies) != 1 || call.policies[0].Deny != policy.CapWrite {
		t.Fatalf("policy.update pushed %+v", call.policies)
	}

	// policy.remove pushes the empty rule set.
	removeRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsPolicyRemove, map[string]any{
		"channel_id": ch.ID, "id": rule.ID,
	}, ""), "policy.remove")
	if !p15RawBool(t, removeRaw, "ok") {
		t.Fatalf("policy.remove = %s", removeRaw)
	}
	call = bridge.waitCall(t)
	if len(call.policies) != 0 || call.sessionKey != devKey {
		t.Fatalf("policy.remove pushed %+v", call)
	}

	// Remote sessions without a bridge or driver do not panic and emit nothing.
	svc.SetRemoteBridge(noopRemoteBridge{})
	noBridgeRaw := p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsPolicyAdd, map[string]any{
		"channel_id": ch.ID, "remote": "dev-a", "deny": "install", "why": "no package installs on shared host",
	}, ""), "policy.add without bridge")
	noBridgeRule := p15Decode[policy.Rule](t, noBridgeRaw, "policy.add without bridge")
	// Local-only sessions without an attached agent are skipped cleanly too.
	svc.driver.mu.Lock()
	svc.driver.sess[channels.SessionKey(ch.ID, mainID, devB.ID)] = &daemonSession{remote: "", started: true}
	svc.driver.mu.Unlock()
	if err := svc.store.SetMemberEnabled(ch.ID, devB.ID, true); err != nil {
		t.Fatal(err)
	}
	if resp := p15Request(t, reg, ctx, protocol.MethodChannelsPolicyUpdate, map[string]any{
		"id": noBridgeRule.ID, "channel_id": ch.ID, "remote": "dev-a", "deny": "build", "why": "no local builds during review",
	}, ""); resp.Error != nil {
		t.Fatalf("policy.update with local session: %+v", resp.Error)
	}
}

func TestP15ValidationErrors(t *testing.T) {
	svc, reg, _ := p15NewService(t)
	ctx := context.Background()
	ch, _ := p15CreateChannel(t, svc)
	mainID := ch.Topics[0].ID

	cases := []struct {
		name   string
		method string
		params any
	}{
		{"setAvatar missing id", protocol.MethodChannelsSetAvatar, map[string]any{"avatar": "group:1"}},
		{"setPinned missing id", protocol.MethodChannelsSetPinned, map[string]any{"pinned": true}},
		{"topicDefault missing channel", protocol.MethodChannelsTopicDefault, map[string]any{}},
		{"topicGet missing topic", protocol.MethodChannelsTopicGet, map[string]any{}},
		{"topicState missing topic", protocol.MethodChannelsTopicState, map[string]any{}},
		{"topicMemberState missing topic", protocol.MethodChannelsTopicMemberState, map[string]any{"member_id": "m"}},
		{"topicMemberState missing member", protocol.MethodChannelsTopicMemberState, map[string]any{"topic_id": mainID}},
		{"topicSetVerify missing channel", protocol.MethodChannelsTopicSetVerify, map[string]any{"topic_id": mainID}},
		{"topicSetVerify missing topic", protocol.MethodChannelsTopicSetVerify, map[string]any{"channel_id": ch.ID}},
		{"topicPostSystemNote missing channel", protocol.MethodChannelsTopicPostSystemNote, map[string]any{"topic_id": mainID, "text": "x"}},
		{"topicPostSystemNote missing topic", protocol.MethodChannelsTopicPostSystemNote, map[string]any{"channel_id": ch.ID, "text": "x"}},
		{"topicPostSystemNote missing text", protocol.MethodChannelsTopicPostSystemNote, map[string]any{"channel_id": ch.ID, "topic_id": mainID}},
		{"threadSummaries missing channel", protocol.MethodChannelsThreadSummaries, map[string]any{}},
		{"threadOpen missing channel", protocol.MethodChannelsThreadOpen, map[string]any{"message_id": 1}},
		{"threadOpen missing message", protocol.MethodChannelsThreadOpen, map[string]any{"channel_id": ch.ID}},
		{"memberGet missing member", protocol.MethodChannelsMemberGet, map[string]any{}},
		{"profilesGet missing id", protocol.MethodChannelsProfilesGet, map[string]any{}},
		{"messagesGet missing message", protocol.MethodChannelsMessagesGet, map[string]any{}},
		{"messagesSearchIDs missing topic", protocol.MethodChannelsMessagesSearchIDs, map[string]any{"query": "x"}},
		{"editPreview missing topic", protocol.MethodChannelsEditPreview, map[string]any{"message_id": 1}},
		{"editPreview missing message", protocol.MethodChannelsEditPreview, map[string]any{"topic_id": mainID}},
		{"knowledgeSaveMessage missing channel", protocol.MethodChannelsKnowledgeSaveMessage, map[string]any{"topic_id": mainID, "message_id": 1}},
		{"knowledgeSaveMessage missing topic", protocol.MethodChannelsKnowledgeSaveMessage, map[string]any{"channel_id": ch.ID, "message_id": 1}},
		{"knowledgeSaveMessage missing message", protocol.MethodChannelsKnowledgeSaveMessage, map[string]any{"channel_id": ch.ID, "topic_id": mainID}},
		{"knowledgeSavedIDs missing channel", protocol.MethodChannelsKnowledgeSavedIDs, map[string]any{}},
		{"malformed params", protocol.MethodChannelsTopicGet, "not-an-object"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := p15Request(t, reg, ctx, tc.method, tc.params, "")
			if resp.Error == nil {
				t.Fatalf("%s succeeded with result %s", tc.method, resp.Result)
			}
			if resp.Error.Code != protocol.CodeInvalidParams {
				t.Fatalf("%s error code = %q, want %q (message=%s)", tc.method, resp.Error.Code, protocol.CodeInvalidParams, resp.Error.Message)
			}
		})
	}
}

func TestP15AuthAndIdempotency(t *testing.T) {
	svc, reg, _ := p15NewService(t)
	ctx := context.Background()
	ch, _ := p15CreateChannel(t, svc)
	mainID := ch.Topics[0].ID

	adminScopes := append(protocol.DefaultMobileScopes(),
		protocol.ScopeRuntimeControl,
		protocol.ScopeMembersWrite,
		protocol.ScopeProfilesWrite,
		protocol.ScopeFilesWrite,
	)
	readerScopes := protocol.DefaultMobileScopes()
	validator := func(deviceID string) (rpc.DeviceSnapshot, bool) {
		switch deviceID {
		case "dev-reader":
			return rpc.DeviceSnapshot{DeviceID: "dev-reader", Scopes: readerScopes, ScopeRev: 2, Paired: true}, true
		case "dev-admin":
			return rpc.DeviceSnapshot{DeviceID: "dev-admin", Scopes: adminScopes, ScopeRev: 2, Paired: true}, true
		case "dev-stale":
			return rpc.DeviceSnapshot{DeviceID: "dev-stale", Scopes: adminScopes, ScopeRev: 3, Paired: true}, true
		default:
			return rpc.DeviceSnapshot{}, false
		}
	}
	idem, err := rpc.OpenIdempotencyStore(filepath.Join(t.TempDir(), "idem.sqlite"))
	if err != nil {
		t.Fatalf("open idempotency store: %v", err)
	}
	t.Cleanup(func() { _ = idem.Close() })
	reg.Use(rpc.AuthMiddleware(reg, validator))
	reg.Use(rpc.IdempotencyMiddleware(reg, idem, time.Now))

	localCtx := protocol.WithCaller(context.Background(), &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
	readerCtx := protocol.WithCaller(context.Background(), &protocol.CallerContext{
		Kind: protocol.CallerPairedDevice, DeviceID: "dev-reader", Scopes: readerScopes, ScopeRev: 2,
	})
	adminCtx := protocol.WithCaller(context.Background(), &protocol.CallerContext{
		Kind: protocol.CallerPairedDevice, DeviceID: "dev-admin", Scopes: adminScopes, ScopeRev: 2,
	})
	staleCtx := protocol.WithCaller(context.Background(), &protocol.CallerContext{
		Kind: protocol.CallerPairedDevice, DeviceID: "dev-stale", Scopes: adminScopes, ScopeRev: 2,
	})
	unknownCtx := protocol.WithCaller(context.Background(), &protocol.CallerContext{
		Kind: protocol.CallerPairedDevice, DeviceID: "dev-unknown", Scopes: adminScopes, ScopeRev: 2,
	})

	// Local IPC bypasses scopes but still obeys local_only and reads.
	p15OK(t, p15Request(t, reg, localCtx, protocol.MethodChannelsKnownSessions, nil, ""), "local knownSessions")

	// Missing caller and unknown devices are rejected.
	if resp := p15Request(t, reg, ctx, protocol.MethodChannelsChannelPreviews, nil, ""); resp.Error == nil || resp.Error.Code != protocol.CodeUnauthorized {
		t.Fatalf("missing caller error = %+v", resp.Error)
	}
	if resp := p15Request(t, reg, unknownCtx, protocol.MethodChannelsChannelPreviews, nil, ""); resp.Error == nil || resp.Error.Code != protocol.CodeUnauthorized {
		t.Fatalf("unknown device error = %+v", resp.Error)
	}
	if resp := p15Request(t, reg, staleCtx, protocol.MethodChannelsChannelPreviews, nil, ""); resp.Error == nil || resp.Error.Code != protocol.CodeForbiddenScope {
		t.Fatalf("stale scope revision error = %+v", resp.Error)
	}

	// Reader can read channels/topics but cannot mutate or hit local-only RPCs.
	p15OK(t, p15Request(t, reg, readerCtx, protocol.MethodChannelsChannelPreviews, nil, ""), "reader channelPreviews")
	p15OK(t, p15Request(t, reg, readerCtx, protocol.MethodChannelsTopicGet, map[string]any{"topic_id": mainID}, ""), "reader topic.get")
	p15OK(t, p15Request(t, reg, readerCtx, protocol.MethodChannelsList, map[string]any{"mobile": true}, ""), "reader list")
	if resp := p15Request(t, reg, readerCtx, protocol.MethodChannelsSetAvatar, map[string]any{"id": ch.ID, "avatar": "group:1"}, ""); resp.Error == nil || resp.Error.Code != protocol.CodeForbiddenScope {
		t.Fatalf("reader setAvatar error = %+v", resp.Error)
	}
	if resp := p15Request(t, reg, readerCtx, protocol.MethodChannelsSetPinned, map[string]any{"id": ch.ID, "pinned": true}, ""); resp.Error == nil || resp.Error.Code != protocol.CodeForbiddenScope {
		t.Fatalf("reader setPinned error = %+v", resp.Error)
	}
	if resp := p15Request(t, reg, readerCtx, protocol.MethodChannelsKnowledgeSaveMessage, map[string]any{"channel_id": ch.ID, "topic_id": mainID, "message_id": 1}, ""); resp.Error == nil || resp.Error.Code != protocol.CodeForbiddenScope {
		t.Fatalf("reader knowledge.saveMessage error = %+v", resp.Error)
	}
	if resp := p15Request(t, reg, readerCtx, protocol.MethodChannelsKnownSessions, nil, ""); resp.Error == nil || resp.Error.Code != protocol.CodeLocalOnly {
		t.Fatalf("reader knownSessions error = %+v", resp.Error)
	}
	if resp := p15Request(t, reg, readerCtx, protocol.MethodChannelsTopicSetVerify, map[string]any{"channel_id": ch.ID, "topic_id": mainID}, ""); resp.Error == nil || resp.Error.Code != protocol.CodeLocalOnly {
		t.Fatalf("reader topic.setVerify error = %+v", resp.Error)
	}
	if resp := p15Request(t, reg, readerCtx, protocol.MethodChannelsTopicPostSystemNote, map[string]any{"channel_id": ch.ID, "topic_id": mainID, "text": "x"}, ""); resp.Error == nil || resp.Error.Code != protocol.CodeLocalOnly {
		t.Fatalf("reader topic.postSystemNote error = %+v", resp.Error)
	}
	if resp := p15Request(t, reg, readerCtx, protocol.MethodChannelsTopicMemberState, map[string]any{"topic_id": mainID, "member_id": "m"}, ""); resp.Error == nil || resp.Error.Code != protocol.CodeLocalOnly {
		t.Fatalf("reader topic.memberState error = %+v", resp.Error)
	}

	// Mutating idempotent RPC: replay returns the cached result and does not
	// run the handler again.
	avatarParams := map[string]any{"id": ch.ID, "avatar": "group:3"}
	first := p15Request(t, reg, adminCtx, protocol.MethodChannelsSetAvatar, avatarParams, "avatar-key-1")
	p15OK(t, first, "admin setAvatar first")
	if err := svc.store.SetChannelAvatar(ch.ID, "group:4"); err != nil {
		t.Fatal(err)
	}
	replay := p15Request(t, reg, adminCtx, protocol.MethodChannelsSetAvatar, avatarParams, "avatar-key-1")
	p15OK(t, replay, "admin setAvatar replay")
	if string(replay.Result) != string(first.Result) {
		t.Fatalf("avatar replay result = %s, want %s", replay.Result, first.Result)
	}
	stored, err := svc.store.GetChannel(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Avatar != "group:4" {
		t.Fatalf("replayed setAvatar re-ran handler: avatar = %q, want group:4", stored.Avatar)
	}
	conflict := p15Request(t, reg, adminCtx, protocol.MethodChannelsSetAvatar, map[string]any{"id": ch.ID, "avatar": "group:5"}, "avatar-key-1")
	if conflict.Error == nil || conflict.Error.Code != protocol.CodeIdempotencyConflict {
		t.Fatalf("avatar conflict error = %+v", conflict.Error)
	}
	// Idempotent mutating RPCs do not require a key.
	p15OK(t, p15Request(t, reg, adminCtx, protocol.MethodChannelsSetPinned, map[string]any{"id": ch.ID, "pinned": true}, ""), "admin setPinned no key")
	// Local-only mutating RPCs stay local-only even for an admin device.
	if resp := p15Request(t, reg, adminCtx, protocol.MethodChannelsTopicSetVerify, map[string]any{"channel_id": ch.ID, "topic_id": mainID}, ""); resp.Error == nil || resp.Error.Code != protocol.CodeLocalOnly {
		t.Fatalf("admin topic.setVerify error = %+v", resp.Error)
	}

	// Non-idempotent paired calls need an idempotency key; replay must not
	// create a second topic and conflicting params must be rejected.
	createParams := map[string]any{"channel_id": ch.ID, "title": "幂等话题"}
	if resp := p15Request(t, reg, adminCtx, protocol.MethodChannelsTopicCreate, createParams, ""); resp.Error == nil || resp.Error.Code != protocol.CodeInvalidParams {
		t.Fatalf("paired topic.create without key error = %+v", resp.Error)
	}
	createKey := "topic-key-1"
	createdResp := p15Request(t, reg, adminCtx, protocol.MethodChannelsTopicCreate, createParams, createKey)
	createdRaw := p15OK(t, createdResp, "paired topic.create first")
	createdTop := p15Decode[channels.Topic](t, createdRaw, "paired topic.create first")
	topicsBefore, err := svc.store.ListTopics(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	replayCreate := p15Request(t, reg, adminCtx, protocol.MethodChannelsTopicCreate, createParams, createKey)
	p15OK(t, replayCreate, "paired topic.create replay")
	if string(replayCreate.Result) != string(createdResp.Result) {
		t.Fatalf("topic.create replay result = %s, want %s", replayCreate.Result, createdResp.Result)
	}
	topicsAfter, err := svc.store.ListTopics(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(topicsAfter) != len(topicsBefore) {
		t.Fatalf("replayed topic.create created another topic: before=%d after=%d", len(topicsBefore), len(topicsAfter))
	}
	replayedTop, err := svc.store.GetTopic(createdTop.ID)
	if err != nil {
		t.Fatal(err)
	}
	if replayedTop.Title != "幂等话题" {
		t.Fatalf("replayed topic title = %q", replayedTop.Title)
	}
	conflictCreate := p15Request(t, reg, adminCtx, protocol.MethodChannelsTopicCreate, map[string]any{"channel_id": ch.ID, "title": "另一个话题"}, createKey)
	if conflictCreate.Error == nil || conflictCreate.Error.Code != protocol.CodeIdempotencyConflict {
		t.Fatalf("topic.create conflict error = %+v", conflictCreate.Error)
	}
}

const p15FrameLimit = 4 << 20

func p15RawFrame(t *testing.T, reg *rpc.Registry, ctx context.Context, method string, params any) (p15Response, int) {
	t.Helper()
	env := map[string]any{"id": "p15", "method": method}
	if params != nil {
		env["params"] = params
	}
	payload, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal request %s: %v", method, err)
	}
	raw := reg.Handle(ctx, payload)
	var out p15Response
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode response %s: %v", method, err)
	}
	return out, len(raw)
}

type p15DesktopPage struct {
	Messages []channels.Message `json:"messages"`
	Older    bool               `json:"older"`
	Newer    bool               `json:"newer"`
}

func p15DesktopMessage(t *testing.T, svc *Service, ch channels.Channel, topicID, text, payload string) channels.Message {
	t.Helper()
	return p15Append(t, svc, channels.Message{
		ChannelID: ch.ID, TopicID: topicID,
		SenderType: channels.SenderMember, SenderName: "Dev A",
		Text: text,
		Tools: []channels.ToolSummary{{
			Name: "bash", Kind: "exec", Status: "done",
			Detail: "run build", Output: payload,
		}},
	})
}

// TestP15DesktopPageRespectsIPCFrameBudget replays postmortem 015 for the
// desktop channel path: large tool logs must never make topic.state or a
// desktop messages.page exceed the 4 MiB IPC frame limit, and paging must
// still walk every message without gaps.
func TestP15DesktopPageRespectsIPCFrameBudget(t *testing.T) {
	svc, reg, _ := p15NewService(t)
	ctx := context.Background()
	ch, _ := p15CreateChannel(t, svc)
	mainID := ch.Topics[0].ID

	const bigOutput = 900 * 1024
	payload := strings.Repeat("x", bigOutput)
	var ids []int64
	for i := 0; i < 8; i++ {
		m := p15DesktopMessage(t, svc, ch, mainID, fmt.Sprintf("bulk %d", i), payload)
		ids = append(ids, m.ID)
	}

	// Latest page via channels.topic.state.
	resp, frameLen := p15RawFrame(t, reg, ctx, protocol.MethodChannelsTopicState, map[string]any{
		"topic_id": mainID, "limit": 200,
	})
	if resp.Error != nil {
		t.Fatalf("topic.state error: code=%s message=%s", resp.Error.Code, resp.Error.Message)
	}
	if frameLen >= p15FrameLimit {
		t.Fatalf("topic.state frame = %d bytes, want < %d", frameLen, p15FrameLimit)
	}
	var state topicStateResponse
	if err := json.Unmarshal(resp.Result, &state); err != nil {
		t.Fatalf("decode topic.state: %v", err)
	}
	if !state.Older {
		t.Fatal("topic.state older = false, want true when the page was byte-bounded")
	}
	if len(state.Messages) == 0 || len(state.Messages) >= len(ids) {
		t.Fatalf("topic.state returned %d messages, want 1..%d", len(state.Messages), len(ids)-1)
	}
	got := make([]int64, 0, len(ids))
	for _, m := range state.Messages {
		got = append(got, m.ID)
	}
	wantSuffix := ids[len(ids)-len(got):]
	if !reflect.DeepEqual(got, wantSuffix) {
		t.Fatalf("topic.state ids = %v, want newest suffix %v", got, wantSuffix)
	}

	// Walk backwards with channels.messages.page(forward=false).
	anchor := state.Messages[0].ID - 1
	older := state.Older
	backPages := 0
	for older {
		pageResp, size := p15RawFrame(t, reg, ctx, protocol.MethodChannelsMessagesPage, map[string]any{
			"topic_id": mainID, "anchor": anchor, "forward": false, "limit": 200,
		})
		if pageResp.Error != nil {
			t.Fatalf("messages.page backward error: code=%s message=%s", pageResp.Error.Code, pageResp.Error.Message)
		}
		if size >= p15FrameLimit {
			t.Fatalf("messages.page backward frame = %d bytes, want < %d", size, p15FrameLimit)
		}
		var page p15DesktopPage
		if err := json.Unmarshal(pageResp.Result, &page); err != nil {
			t.Fatalf("decode backward page: %v", err)
		}
		if len(page.Messages) == 0 {
			t.Fatal("backward page empty while older=true")
		}
		prefix := make([]int64, 0, len(page.Messages)+len(got))
		for _, m := range page.Messages {
			prefix = append(prefix, m.ID)
		}
		got = append(prefix, got...)
		anchor = page.Messages[0].ID - 1
		older = page.Older
		backPages++
		if backPages > 10 {
			t.Fatal("backward pagination did not terminate")
		}
	}
	if backPages == 0 {
		t.Fatal("expected at least one bounded backward page")
	}
	if !reflect.DeepEqual(got, ids) {
		t.Fatalf("backward union = %v, want %v", got, ids)
	}

	// Walk forwards with channels.messages.page(forward=true).
	var forward []int64
	anchor = ids[0]
	newer := true
	forwardPages := 0
	for newer {
		pageResp, size := p15RawFrame(t, reg, ctx, protocol.MethodChannelsMessagesPage, map[string]any{
			"topic_id": mainID, "anchor": anchor, "forward": true, "limit": 200,
		})
		if pageResp.Error != nil {
			t.Fatalf("messages.page forward error: code=%s message=%s", pageResp.Error.Code, pageResp.Error.Message)
		}
		if size >= p15FrameLimit {
			t.Fatalf("messages.page forward frame = %d bytes, want < %d", size, p15FrameLimit)
		}
		var page p15DesktopPage
		if err := json.Unmarshal(pageResp.Result, &page); err != nil {
			t.Fatalf("decode forward page: %v", err)
		}
		if len(page.Messages) == 0 {
			t.Fatal("forward page empty while newer=true")
		}
		if forwardPages == 0 && !page.Newer {
			t.Fatal("first forward page newer = false, want true when the page was byte-bounded")
		}
		for _, m := range page.Messages {
			forward = append(forward, m.ID)
		}
		anchor = page.Messages[len(page.Messages)-1].ID + 1
		newer = page.Newer
		forwardPages++
		if forwardPages > 10 {
			t.Fatal("forward pagination did not terminate")
		}
	}
	if forwardPages <= 1 {
		t.Fatalf("forward pages = %d, want multiple pages for > 3 MiB of messages", forwardPages)
	}
	if !reflect.DeepEqual(forward, ids) {
		t.Fatalf("forward union = %v, want %v", forward, ids)
	}
}

// TestP15DesktopPageClipsSingleHugeMessage verifies that one message larger
// than the whole budget is returned as a clipped copy instead of an empty page
// or payload_too_large, and that the stored row stays intact.
func TestP15DesktopPageClipsSingleHugeMessage(t *testing.T) {
	svc, reg, _ := p15NewService(t)
	ctx := context.Background()
	ch, _ := p15CreateChannel(t, svc)
	mainID := ch.Topics[0].ID

	const huge = 5_500 * 1024
	big := p15DesktopMessage(t, svc, ch, mainID, "huge tool log", strings.Repeat("z", huge))

	check := func(name, method string, params map[string]any, frameLimit int) {
		t.Helper()
		resp, size := p15RawFrame(t, reg, ctx, method, params)
		if resp.Error != nil {
			t.Fatalf("%s error: code=%s message=%s", name, resp.Error.Code, resp.Error.Message)
		}
		if size >= frameLimit {
			t.Fatalf("%s frame = %d bytes, want < %d", name, size, frameLimit)
		}
		var page p15DesktopPage
		if err := json.Unmarshal(resp.Result, &page); err != nil {
			t.Fatalf("%s decode: %v", name, err)
		}
		if len(page.Messages) != 1 || page.Messages[0].ID != big.ID {
			t.Fatalf("%s messages = %d, want single message %d", name, len(page.Messages), big.ID)
		}
		if page.Older || page.Newer {
			t.Fatalf("%s older=%v newer=%v, want both false for a single message", name, page.Older, page.Newer)
		}
		out := page.Messages[0].Tools[0].Output
		if len(out) >= huge {
			t.Fatalf("%s output len = %d, want clipped below %d", name, len(out), huge)
		}
		if !strings.Contains(out, desktopTruncatedMarker) {
			t.Fatalf("%s clipped output missing truncation marker", name)
		}
		// Tail-preserving clipping keeps the end of the log.
		if !strings.HasSuffix(out, strings.Repeat("z", 64)) {
			t.Fatalf("%s clipped output lost the log tail", name)
		}
	}

	check("topic.state", protocol.MethodChannelsTopicState, map[string]any{
		"topic_id": mainID, "limit": 200,
	}, p15FrameLimit)
	check("messages.page backward", protocol.MethodChannelsMessagesPage, map[string]any{
		"topic_id": mainID, "anchor": big.ID, "forward": false, "limit": 200,
	}, p15FrameLimit)
	check("messages.page forward", protocol.MethodChannelsMessagesPage, map[string]any{
		"topic_id": mainID, "anchor": big.ID, "forward": true, "limit": 200,
	}, p15FrameLimit)

	stored, err := svc.store.TopicMessage(mainID, big.ID)
	if err != nil {
		t.Fatalf("reload stored message: %v", err)
	}
	if got := len(stored.Tools[0].Output); got != huge {
		t.Fatalf("stored tool output len = %d, want %d (row must stay intact)", got, huge)
	}
}

// TestP15NotFoundErrorCodes verifies that missing rows map to the standard
// not_found RPC code instead of internal_error.
func TestP15NotFoundErrorCodes(t *testing.T) {
	svc, reg, _ := p15NewService(t)
	ctx := context.Background()
	ch, _ := p15CreateChannel(t, svc)
	mainID := ch.Topics[0].ID

	cases := []struct {
		name   string
		method string
		params map[string]any
	}{
		{"topic.get", protocol.MethodChannelsTopicGet, map[string]any{"topic_id": "missing-topic"}},
		{"member.get", protocol.MethodChannelsMemberGet, map[string]any{"member_id": "missing-member"}},
		{"profiles.get", protocol.MethodChannelsProfilesGet, map[string]any{"id": "missing-profile"}},
		{"messages.get", protocol.MethodChannelsMessagesGet, map[string]any{"topic_id": mainID, "message_id": 99999999}},
		{"messages.get id only", protocol.MethodChannelsMessagesGet, map[string]any{"message_id": 99999999}},
	}
	for _, tc := range cases {
		resp := p15Request(t, reg, ctx, tc.method, tc.params, "")
		if resp.Error == nil {
			t.Fatalf("%s unexpectedly succeeded", tc.name)
		}
		if resp.Error.Code != protocol.CodeNotFound {
			t.Fatalf("%s error code = %q, want %q (message=%s)", tc.name, resp.Error.Code, protocol.CodeNotFound, resp.Error.Message)
		}
	}
}

// TestP15PublishFilePathSecurity proves that reading host files by path is
// restricted to the local IPC socket: a paired device with files:write may
// still publish inline bytes, but it can never point the daemon at a host
// path. The desktop keeps its 16 MiB shared-file capability because the local
// IPC caller can hand over a path instead of base64 inside one RPC frame.
func TestP15PublishFilePathSecurity(t *testing.T) {
	svc, reg, _ := p15NewService(t)
	ch, _ := p15CreateChannel(t, svc)
	mainID := ch.Topics[0].ID

	adminScopes := append(protocol.DefaultMobileScopes(),
		protocol.ScopeRuntimeControl,
		protocol.ScopeFilesWrite,
	)
	validator := func(deviceID string) (rpc.DeviceSnapshot, bool) {
		if deviceID == "dev-admin" {
			return rpc.DeviceSnapshot{DeviceID: "dev-admin", Scopes: adminScopes, ScopeRev: 1, Paired: true}, true
		}
		return rpc.DeviceSnapshot{}, false
	}
	idem, err := rpc.OpenIdempotencyStore(filepath.Join(t.TempDir(), "idem.sqlite"))
	if err != nil {
		t.Fatalf("open idempotency store: %v", err)
	}
	t.Cleanup(func() { _ = idem.Close() })
	reg.Use(rpc.AuthMiddleware(reg, validator))
	reg.Use(rpc.IdempotencyMiddleware(reg, idem, time.Now))

	localCtx := protocol.WithCaller(context.Background(), &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
	pairedCtx := protocol.WithCaller(context.Background(), &protocol.CallerContext{
		Kind: protocol.CallerPairedDevice, DeviceID: "dev-admin", Scopes: adminScopes, ScopeRev: 1,
	})

	dir := t.TempDir()
	hostPath := filepath.Join(dir, "report.txt")
	hostData := []byte("hello from the host")
	if err := os.WriteFile(hostPath, hostData, 0o600); err != nil {
		t.Fatalf("write host file: %v", err)
	}

	// A paired device holding files:write still must not read host paths, but
	// inline bytes remain allowed.
	if resp := p15Request(t, reg, pairedCtx, protocol.MethodChannelsPublishFile, map[string]any{
		"topic_id": mainID, "name": "remote.txt", "path": hostPath,
	}, "paired-path-1"); resp.Error == nil || resp.Error.Code != protocol.CodeLocalOnly {
		t.Fatalf("paired path publish error = %+v, want %q", resp.Error, protocol.CodeLocalOnly)
	}
	p15OK(t, p15Request(t, reg, pairedCtx, protocol.MethodChannelsPublishFile, map[string]any{
		"topic_id": mainID, "name": "mobile.txt", "data": []byte("mobile bytes"),
	}, "paired-inline-1"), "paired inline publish")

	// Local IPC may publish by path and the artifact content matches the file.
	p15OK(t, p15Request(t, reg, localCtx, protocol.MethodChannelsPublishFile, map[string]any{
		"topic_id": mainID, "path": hostPath,
	}, ""), "local path publish")

	// Invalid parameter combinations fail loudly.
	if resp := p15Request(t, reg, localCtx, protocol.MethodChannelsPublishFile, map[string]any{
		"topic_id": mainID, "name": "x.txt", "path": hostPath, "data": []byte("inline"),
	}, ""); resp.Error == nil || resp.Error.Code != protocol.CodeInvalidParams {
		t.Fatalf("data+path error = %+v, want %q", resp.Error, protocol.CodeInvalidParams)
	}
	if resp := p15Request(t, reg, localCtx, protocol.MethodChannelsPublishFile, map[string]any{
		"topic_id": mainID, "path": filepath.Join(dir, "missing.txt"),
	}, ""); resp.Error == nil || resp.Error.Code != protocol.CodeInvalidParams {
		t.Fatalf("missing path error = %+v, want %q", resp.Error, protocol.CodeInvalidParams)
	}

	// Oversized host files are rejected before being read into memory.
	bigPath := filepath.Join(dir, "big.bin")
	f, err := os.Create(bigPath)
	if err != nil {
		t.Fatalf("create oversized file: %v", err)
	}
	if err := f.Truncate(int64(channelmcp.MaxFile) + 1); err != nil {
		_ = f.Close()
		t.Fatalf("truncate oversized file: %v", err)
	}
	_ = f.Close()
	if resp := p15Request(t, reg, localCtx, protocol.MethodChannelsPublishFile, map[string]any{
		"topic_id": mainID, "path": bigPath,
	}, ""); resp.Error == nil || resp.Error.Code != protocol.CodePayloadTooLarge {
		t.Fatalf("oversized path error = %+v, want %q", resp.Error, protocol.CodePayloadTooLarge)
	}

	artifacts, err := svc.store.Artifacts(mainID, false)
	if err != nil {
		t.Fatalf("list artifacts: %v", err)
	}
	byName := map[string]channels.Artifact{}
	for _, art := range artifacts {
		byName[art.Name] = art
	}
	if _, ok := byName["remote.txt"]; ok {
		t.Fatal("paired host-path publish must not create an artifact")
	}
	if _, ok := byName["mobile.txt"]; !ok {
		t.Fatalf("missing paired inline artifact; artifacts=%v", byName)
	}
	localArt, ok := byName["report.txt"]
	if !ok {
		t.Fatalf("missing local path artifact; artifacts=%v", byName)
	}
	_, body, err := svc.store.Artifact(mainID, localArt.ID, localArt.Version)
	if err != nil {
		t.Fatalf("read local artifact: %v", err)
	}
	if string(body) != string(hostData) {
		t.Fatalf("local artifact content = %q, want %q", body, hostData)
	}
}

func TestP15AutoTitleRetriesAfterMissingAndProtectsManualTitle(t *testing.T) {
	svc, reg, _ := p15NewService(t)
	ctx := context.Background()
	ch, dev := p15CreateChannel(t, svc)
	drv := p15UseFakeHub(t, svc)
	created := p15Decode[channels.Topic](t, p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsTopicCreate, map[string]any{"channel_id": ch.ID, "title": "搜索接口排查", "auto_title": true}, ""), "topic.create"), "topic")
	req := p15StartTurn(t, svc, drv, ch.ID, created.ID, dev.ID, "排查搜索接口")
	if !strings.Contains(req.Prompt, "[[topic:kind|title]]") {
		t.Fatal("auto title hint not injected")
	}
	svc.hub.CompleteAttempt(ctx, ch.ID, created.ID, dev.ID, req.Attempt, "这次没有生成命名标记", 0, nil)
	req = p15StartTurn(t, svc, drv, ch.ID, created.ID, dev.ID, "继续核查")
	if !strings.Contains(req.Prompt, "[[topic:kind|title]]") {
		t.Fatal("second normal turn didn't retry")
	}
	svc.hub.CompleteAttempt(ctx, ch.ID, created.ID, dev.ID, req.Attempt, "[[topic:investigate|搜索结果核查]]\n处理完毕", 0, nil)
	got, err := svc.store.GetTopic(created.ID)
	if err != nil || got.Title != "搜索结果核查" {
		t.Fatal(got, err)
	}
	req = p15StartTurn(t, svc, drv, ch.ID, created.ID, dev.ID, "补充说明")
	if strings.Contains(req.Prompt, "[[topic:kind|title]]") {
		t.Fatal("successful generation still requesting title")
	}
	svc.hub.CompleteAttempt(ctx, ch.ID, created.ID, dev.ID, req.Attempt, "[[topic:general|不应接受的名称]]\n说明", 0, nil)
	got, err = svc.store.GetTopic(created.ID)
	if err != nil || got.Title != "搜索结果核查" {
		t.Fatal(got, err)
	}
	// Re-arm the title, then change it while the real member is running.
	p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsTopicUpdate, map[string]any{"id": created.ID, "title": "自动命名候选", "auto_title": true}, ""), "topic.update")
	req = p15StartTurn(t, svc, drv, ch.ID, created.ID, dev.ID, "继续")
	p15OK(t, p15Request(t, reg, ctx, protocol.MethodChannelsTopicUpdate, map[string]any{"id": created.ID, "title": "我的标题", "auto_title": false}, ""), "manual title")
	svc.hub.CompleteAttempt(ctx, ch.ID, created.ID, dev.ID, req.Attempt, "[[topic:feature|过期的自动命名]]\n完成", 0, nil)
	got, err = svc.store.GetTopic(created.ID)
	if err != nil || got.Title != "我的标题" {
		t.Fatal(got, err)
	}
}
