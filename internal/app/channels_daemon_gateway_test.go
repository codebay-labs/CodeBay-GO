package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/channelsapi"
	"github.com/codebay-labs/codebay-go/internal/client"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// gatewayDaemonHarness wires a desktop App in pure daemon-backed mode to a real
// channelsapi.Service over the shared in-process control-plane fixture.
type gatewayDaemonHarness struct {
	app  *App
	svc  *channelsapi.Service
	core *channelsTestDaemon
}

func newGatewayDaemonHarness(t *testing.T) *gatewayDaemonHarness {
	t.Helper()
	core := newChannelsDaemon(t)
	return &gatewayDaemonHarness{app: core.app, svc: core.svc, core: core}
}

func (h *gatewayDaemonHarness) count(method string) int { return h.core.count(method) }

func (h *gatewayDaemonHarness) totalCalls() int { return h.core.totalCalls() }

func (h *gatewayDaemonHarness) snapshot() map[string]int { return h.core.callCounts() }

func TestChannelsDaemonGatewayZeroLocalStore(t *testing.T) {
	h := newGatewayDaemonHarness(t)
	a, svc := h.app, h.svc
	if !a.channelStoreReady() {
		t.Fatal("daemon-backed channel state should be ready")
	}
	a.refreshChannelsCache("", "")
	if len(a.channels.list) != 0 {
		t.Fatalf("expected empty channel list, got %d", len(a.channels.list))
	}

	// Create, update and refresh through RPC.
	ch, err := a.channelGW().CreateChannel(channels.Channel{ProjectKey: "my-app", Name: "gateway-group"})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	top, err := a.channelGW().CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "main topic"}, true)
	if err != nil {
		t.Fatalf("create topic: %v", err)
	}
	if _, err := a.channelGW().UpdateChannel(channels.Channel{ID: ch.ID, ProjectKey: "my-app", Name: "gateway-group-renamed"}); err != nil {
		t.Fatalf("update channel: %v", err)
	}
	if _, err := a.channelGW().UpdateTopic(channels.Topic{ID: top.ID, ChannelID: ch.ID, Title: "renamed topic"}, false); err != nil {
		t.Fatalf("update topic: %v", err)
	}
	if err := a.channelGW().SetChannelPinned(ch.ID, true); err != nil {
		t.Fatalf("pin channel: %v", err)
	}
	if err := a.channelGW().SetChannelAvatar(ch.ID, "avatar-hash"); err != nil {
		t.Fatalf("set channel avatar: %v", err)
	}
	if err := a.channelGW().SetChannelHiddenInAll(ch.ID, true); err != nil {
		t.Fatalf("hide channel: %v", err)
	}
	a.channels.activeID = ch.ID
	a.channels.activeTopicID = top.ID
	a.refreshChannelsCache(ch.ID, top.ID)
	if len(a.channels.list) != 1 || a.channels.list[0].Name != "gateway-group-renamed" || !a.channels.list[0].Pinned {
		t.Fatalf("channel cache not refreshed via RPC: %+v", a.channels.list)
	}
	if a.channels.list[0].Avatar != "avatar-hash" || !a.channels.list[0].HiddenInAll {
		t.Fatalf("wire channel metadata missing avatar/hidden: %+v", a.channels.list[0])
	}
	if err := a.channelGW().SetChannelHiddenInAll(ch.ID, false); err != nil {
		t.Fatalf("unhide channel: %v", err)
	}
	if a.channels.activeID != ch.ID || a.channels.activeTopicID != top.ID {
		t.Fatalf("active channel/topic = %q/%q", a.channels.activeID, a.channels.activeTopicID)
	}
	if a.channels.list[0].KnowledgeCount != 0 {
		t.Fatalf("new channel knowledge_count = %d, want 0", a.channels.list[0].KnowledgeCount)
	}

	// Messages: send without mentions so no agent turn is dispatched.
	if err := a.channelGW().SendUserReply(ch.ID, top.ID, "hello gateway", nil, nil, false, 0); err != nil {
		t.Fatalf("send user reply: %v", err)
	}
	state, err := a.channelGW().TopicState(top.ID, 50)
	if err != nil {
		t.Fatalf("topic state: %v", err)
	}
	var userMsgs []channels.Message
	for _, msg := range state.Messages {
		if msg.SenderType == channels.SenderUser {
			userMsgs = append(userMsgs, msg)
		}
	}
	if len(userMsgs) != 1 || userMsgs[0].Text != "hello gateway" {
		t.Fatalf("user messages = %+v (all=%+v)", userMsgs, state.Messages)
	}
	firstMsg := userMsgs[0]
	beforeReply := len(a.channels.messages[top.ID])
	if err := a.channelGW().SendUserReply(ch.ID, top.ID, "quote reply", nil, nil, false, firstMsg.ID); err != nil {
		t.Fatalf("send quoted reply: %v", err)
	}
	a.refreshChannelsCache(ch.ID, top.ID)
	if len(a.channels.messages[top.ID]) <= beforeReply {
		t.Fatalf("message cache len = %d, want at least %d", len(a.channels.messages[top.ID]), beforeReply+1)
	}
	if src, ok := a.channels.latestMessage(top.ID, firstMsg.ID); !ok || src.Text != "hello gateway" {
		t.Fatalf("cached quote lookup = %+v ok=%v", src, ok)
	}

	// Send idempotency: replaying the same key must not duplicate the message.
	sendParams := map[string]any{
		"channel_id": ch.ID, "topic_id": top.ID, "text": "idem gateway",
		"immediate": false, "reply_to": int64(0),
	}
	key := client.NewIdempotencyKey()
	if err := a.agentRPC.callRPCWithIdempotencyKey(protocol.MethodChannelsSend, sendParams, key, nil); err != nil {
		t.Fatalf("first idempotent send: %v", err)
	}
	if err := a.agentRPC.callRPCWithIdempotencyKey(protocol.MethodChannelsSend, sendParams, key, nil); err != nil {
		t.Fatalf("replayed idempotent send: %v", err)
	}
	state, err = a.channelGW().TopicState(top.ID, 50)
	if err != nil {
		t.Fatalf("topic state after idem send: %v", err)
	}
	var idemMsg channels.Message
	idemCount := 0
	for _, msg := range state.Messages {
		if msg.SenderType == channels.SenderUser && msg.Text == "idem gateway" {
			idemMsg = msg
			idemCount++
		}
	}
	if idemCount != 1 || idemMsg.ID == 0 {
		t.Fatalf("idempotent replay created %d copies of the message, want 1", idemCount)
	}

	// Pagination: newest N with older flag.
	newest, err := a.channelGW().TopicState(top.ID, 1)
	if err != nil {
		t.Fatalf("topic state page: %v", err)
	}
	if len(newest.Messages) != 1 || !newest.Older || newest.Messages[0].ID != state.Messages[len(state.Messages)-1].ID {
		t.Fatalf("newest page = %+v older=%v", newest.Messages, newest.Older)
	}

	// Search and edit preview.
	ids, err := a.channelGW().SearchTopicMessageIDs(top.ID, "idem", 0)
	if err != nil {
		t.Fatalf("search ids: %v", err)
	}
	found := false
	for _, id := range ids {
		if id == idemMsg.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("searchIDs %v missing message %d", ids, idemMsg.ID)
	}
	count, _, err := a.channelGW().EditPreview(top.ID, idemMsg.ID)
	if err != nil {
		t.Fatalf("edit preview: %v", err)
	}
	if count < 1 {
		t.Fatalf("edit preview count = %d, want >= 1", count)
	}

	// Threads.
	thread, err := a.channelGW().FindOrCreateMessageThread(ch.ID, firstMsg)
	if err != nil {
		t.Fatalf("open thread: %v", err)
	}
	if thread.ID == "" || thread.ParentMsgID != firstMsg.ID {
		t.Fatalf("thread = %+v", thread)
	}
	sums, err := a.channelGW().ListThreadSummaries(ch.ID)
	if err != nil {
		t.Fatalf("thread summaries: %v", err)
	}
	if _, ok := sums[firstMsg.ID]; !ok {
		t.Fatalf("thread summaries missing parent %d: %+v", firstMsg.ID, sums)
	}

	// Workspace artifacts.
	if err := svc.Hub().PublishFile(top.ID, "notes.txt", []byte("hello artifact")); err != nil {
		t.Fatalf("publish file: %v", err)
	}
	arts, err := a.channelGW().Artifacts(top.ID, false)
	if err != nil || len(arts) != 1 {
		t.Fatalf("artifacts = %+v err=%v", arts, err)
	}
	art, data, err := a.channelGW().Artifact(top.ID, arts[0].ID, arts[0].Version)
	if err != nil || art.ID == 0 || string(data) != "hello artifact" {
		t.Fatalf("artifact content = %+v %q err=%v", art, string(data), err)
	}
	a.loadTopicWork(top.ID)
	if len(a.channels.artifactsByTopic[top.ID]) != 1 || len(a.channels.dock.artifacts) != 1 {
		t.Fatalf("artifact cache not populated: %d/%d", len(a.channels.artifactsByTopic[top.ID]), len(a.channels.dock.artifacts))
	}

	// Knowledge save + cache.
	item, err := a.channelGW().SaveMessageToKnowledge(ch.ID, top.ID, firstMsg.ID)
	if err != nil {
		t.Fatalf("save knowledge: %v", err)
	}
	if item.ID == "" {
		t.Fatal("saved knowledge has empty id")
	}
	a.refreshChannelsCache(ch.ID, top.ID)
	var active channels.Channel
	for _, c := range a.channels.list {
		if c.ID == ch.ID {
			active = c
		}
	}
	if active.KnowledgeCount < 1 {
		t.Fatalf("knowledge_count after save = %d", active.KnowledgeCount)
	}
	rendered := a.channelGW().RenderKnowledge(active)
	foundManual := false
	for _, k := range rendered {
		if k.ID == item.ID {
			foundManual = true
		}
	}
	if !foundManual {
		t.Fatalf("render knowledge missing manual item: %+v", rendered)
	}
	saved, err := a.channelGW().SavedMessageIDs(ch.ID)
	if err != nil || !saved[firstMsg.ID] {
		t.Fatalf("saved IDs = %v err=%v", saved, err)
	}
	item.Title = "renamed knowledge"
	item, err = a.channelGW().UpdateKnowledge(item)
	if err != nil || item.Title != "renamed knowledge" {
		t.Fatalf("update knowledge = %+v err=%v", item, err)
	}
	if err := a.channelGW().DeleteKnowledge(item.ID, ch.ID); err != nil {
		t.Fatalf("delete knowledge: %v", err)
	}
	a.refreshChannelsCache(ch.ID, top.ID)
	for _, k := range a.channels.knowledgeByChannel[ch.ID] {
		if k.ID == item.ID {
			t.Fatalf("deleted manual item still cached: %+v", k)
		}
	}

	// Members and profiles.
	prof, err := a.channelGW().SaveProfile(channels.MemberProfile{
		Handle: "dev", Name: "Dev", AgentKind: "codex", Remote: "devbox", WorkDir: "/work/my-app",
	})
	if err != nil {
		t.Fatalf("save profile: %v", err)
	}
	if prof.ID == "" {
		t.Fatal("saved profile has empty id")
	}
	prof.Name = "Dev Updated"
	prof, err = a.channelGW().SaveProfile(prof)
	if err != nil || prof.Name != "Dev Updated" {
		t.Fatalf("update profile = %+v err=%v", prof, err)
	}
	gotProf, err := a.channelGW().GetMemberProfile(prof.ID)
	if err != nil || gotProf.Name != "Dev Updated" {
		t.Fatalf("get profile = %+v err=%v", gotProf, err)
	}
	members, err := a.channelGW().AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "dev", DisplayName: "Dev", AgentKind: "codex",
		Remote: "devbox", WorkDir: "/work/my-app", Enabled: true, BillionContext: true,
	})
	if err != nil {
		t.Fatalf("add member: %v", err)
	}
	if members.ID == "" {
		t.Fatal("added member has empty id")
	}
	gotMember, err := a.channelGW().GetMember(members.ID)
	if err != nil || gotMember.Handle != "dev" || !gotMember.BillionContext {
		t.Fatalf("get member = %+v err=%v", gotMember, err)
	}
	gotMember.DisplayName = "Dev Renamed"
	updatedMember, endpointChanged, err := a.channelGW().UpdateMember(gotMember)
	if err != nil || updatedMember.DisplayName != "Dev Renamed" || endpointChanged {
		t.Fatalf("update member = %+v endpoint=%v err=%v", updatedMember, endpointChanged, err)
	}
	if err := a.channelGW().SetMemberEnabled(ch.ID, members.ID, false); err != nil {
		t.Fatalf("disable member: %v", err)
	}
	if got, err := a.channelGW().GetMember(members.ID); err != nil || got.Enabled {
		t.Fatalf("member should be disabled: %+v err=%v", got, err)
	}
	if err := a.channelGW().SetMemberEnabled(ch.ID, members.ID, true); err != nil {
		t.Fatalf("re-enable member: %v", err)
	}
	promoted, promotedMember, err := a.channelGW().PromoteMemberToProfile(members.ID, "Promoted Dev")
	if err != nil || promoted.ID == "" || promotedMember.ProfileID != promoted.ID {
		t.Fatalf("promote member = %+v member=%+v err=%v", promoted, promotedMember, err)
	}
	dup, err := a.channelGW().DuplicateProfile(promoted.ID, "copy")
	if err != nil || dup.ID == "" || dup.ID == promoted.ID {
		t.Fatalf("duplicate profile = %+v err=%v", dup, err)
	}
	dm, err := a.channelGW().OpenDMFromMember(promotedMember)
	if err != nil || dm.ID == "" || !dm.IsDM() {
		t.Fatalf("open dm from member = %+v err=%v", dm, err)
	}
	dmByProfile, err := a.channelGW().OpenDMByProfile(promoted)
	if err != nil || dmByProfile.ID != dm.ID {
		t.Fatalf("open dm by profile = %+v err=%v", dmByProfile, err)
	}
	// The newly opened DM reuses the cached member profile and appears in the
	// channel list without an extra lookup.
	updatedDM, err := a.channelGW().GetChannel(dm.ID)
	if err != nil || !updatedDM.IsDM() {
		t.Fatalf("get dm channel = %+v err=%v", updatedDM, err)
	}
	a.refreshChannelsCache(ch.ID, top.ID)
	if len(a.channels.profiles) != 3 {
		t.Fatalf("profile cache len = %d, want 3", len(a.channels.profiles))
	}
	if _, ok := a.channelGW().RenderMember(promotedMember.ID); !ok {
		t.Fatal("render member missing from cache")
	}
	if _, ok := a.channelGW().RenderProfile(promoted.ID); !ok {
		t.Fatal("render profile missing from cache")
	}
	if _, _, err := a.channelGW().GetTopicMemberState(top.ID, promotedMember.ID); err != nil {
		t.Fatalf("topic member state: %v", err)
	}

	// Policies.
	rule, err := a.channelGW().AddPolicy(policy.Rule{ChannelID: ch.ID, Remote: "devbox", Deny: policy.CapWrite, Why: "no writes"})
	if err != nil {
		t.Fatalf("add policy: %v", err)
	}
	rules, err := a.channelGW().ListPolicies(ch.ID)
	if err != nil || len(rules) != 1 || rules[0].ID != rule.ID {
		t.Fatalf("list policies = %+v err=%v", rules, err)
	}
	rule.Why = "still no writes"
	if updated, err := a.channelGW().UpdatePolicy(rule); err != nil || updated.Why != "still no writes" {
		t.Fatalf("update policy = %+v err=%v", updated, err)
	}
	if err := a.channelGW().RemovePolicy(ch.ID, rule.ID); err != nil {
		t.Fatalf("remove policy: %v", err)
	}
	if rules, err := a.channelGW().ListPolicies(ch.ID); err != nil || len(rules) != 0 {
		t.Fatalf("policies after remove = %+v err=%v", rules, err)
	}

	// Topic verify and archives.
	verifyTopic, err := a.channelGW().CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "verify topic"}, false)
	if err != nil {
		t.Fatalf("create verify topic: %v", err)
	}
	if err := a.channelGW().SendUserReply(ch.ID, verifyTopic.ID, "verify me", nil, nil, false, 0); err != nil {
		t.Fatalf("send verify message: %v", err)
	}
	verified, err := a.channelGW().SetTopicVerify(verifyTopic.ID, ch.ID, channels.Verify{State: channels.VerifyPass, ExitCode: 0, Output: "ok"}, "verified by test")
	if err != nil {
		t.Fatalf("set topic verify: %v", err)
	}
	if verified.Verify.State != channels.VerifyPass {
		t.Fatalf("topic verify = %+v", verified.Verify)
	}
	if _, err := svc.Store().ArchiveAndClearTopic(ch.ID, verifyTopic.ID, "archived verify topic"); err != nil {
		t.Fatalf("archive topic: %v", err)
	}
	archives, err := a.channelGW().ListTopicArchives(ch.ID)
	if err != nil || len(archives) != 1 {
		t.Fatalf("archives = %+v err=%v", archives, err)
	}
	arch, err := a.channelGW().GetTopicArchive(archives[0].ID)
	if err != nil || arch.ID != archives[0].ID {
		t.Fatalf("get archive = %+v err=%v", arch, err)
	}
	if _, err := a.channelGW().DeleteTopicArchive(arch.ID); err != nil {
		t.Fatalf("delete archive: %v", err)
	}
	if archives, err := a.channelGW().ListTopicArchives(ch.ID); err != nil || len(archives) != 0 {
		t.Fatalf("archives after delete = %+v err=%v", archives, err)
	}

	// Workspace actions: bundle loading and searching cached messages.
	bundle, err := a.channelGW().WorkspaceBundle(top.ID)
	if err != nil || bundle.Workspace.Goal == "" && len(bundle.Workspace.Prompts) == 0 && bundle.Latest == 0 {
		t.Fatalf("workspace bundle = %+v err=%v", bundle, err)
	}
	if text, err := a.channelGW().Search(top.ID, "hello gateway"); err != nil || !strings.Contains(text, "hello gateway") {
		t.Fatalf("search = %q err=%v", text, err)
	}

	// Topic status and deletion go through the daemon as well.
	extraTop, err := a.channelGW().CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "extra topic"}, false)
	if err != nil {
		t.Fatalf("create extra topic: %v", err)
	}
	if err := a.channelGW().SetTopicStatus(extraTop.ID, channels.TopicResolved); err != nil {
		t.Fatalf("set topic status: %v", err)
	}
	if got, err := a.channelGW().GetTopic(extraTop.ID); err != nil || got.Status != channels.TopicResolved {
		t.Fatalf("topic after status update = %+v err=%v", got, err)
	}
	if deletedChannelID, err := a.channelGW().DeleteTopic(extraTop.ID); err != nil || deletedChannelID != ch.ID {
		t.Fatalf("delete topic = %q err=%v", deletedChannelID, err)
	}
	if _, err := a.channelGW().GetTopic(extraTop.ID); err == nil {
		t.Fatal("deleted topic should be gone")
	}

	// Channel deletion removes the channel from the daemon.
	doomed, err := a.channelGW().CreateChannel(channels.Channel{ProjectKey: "my-app", Name: "doomed-group"})
	if err != nil {
		t.Fatalf("create doomed channel: %v", err)
	}
	if err := a.channelGW().DeleteChannel(doomed.ID); err != nil {
		t.Fatalf("delete channel: %v", err)
	}
	if _, err := a.channelGW().GetChannel(doomed.ID); err == nil {
		t.Fatal("deleted channel should be gone")
	}

	// Fail closed when the daemon link disappears: no local fallback writes.
	a.refreshChannelsCache(ch.ID, top.ID)
	beforeChannels := len(a.channels.list)
	origRPC := a.agentRPC
	a.agentRPC = nil
	if _, err := a.channelGW().CreateChannel(channels.Channel{ProjectKey: "my-app", Name: "should-fail"}); err == nil {
		t.Fatal("create channel should fail closed without daemon")
	}
	a.deleteChannel(ch.ID)
	if a.err == "" {
		t.Fatal("deleteChannel without daemon should surface an error")
	}
	if _, err := svc.Store().GetChannel(ch.ID); err != nil {
		t.Fatalf("fail-closed delete must not touch daemon store: %v", err)
	}
	if list, err := svc.Store().ListChannels(); err != nil || len(list) != beforeChannels {
		t.Fatalf("channel count after fail-closed delete = %d err=%v, want %d", len(list), err, beforeChannels)
	}

	// daemonUnavailable also fails closed even when an RPC client is present.
	a.agentRPC = origRPC
	a.daemonUnavailable = true
	if a.channelStoreReady() {
		t.Fatal("channelStoreReady must be false while daemon is unavailable")
	}
	if _, err := a.channelGW().CreateChannel(channels.Channel{ProjectKey: "my-app", Name: "still-fail"}); err == nil {
		t.Fatal("create channel should fail closed while daemon is unavailable")
	}
	if list, err := svc.Store().ListChannels(); err != nil || len(list) != beforeChannels {
		t.Fatalf("channel count after unavailable create = %d err=%v, want %d", len(list), err, beforeChannels)
	}
}

func TestChannelsDaemonGatewayRenderUsesCachesOnly(t *testing.T) {
	h := newGatewayDaemonHarness(t)
	a, svc := h.app, h.svc
	ch, err := svc.Store().CreateChannel(channels.Channel{ProjectKey: "my-app", Name: "render-group"})
	if err != nil {
		t.Fatalf("seed channel: %v", err)
	}
	top, err := svc.Store().CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "render topic", Kind: channels.TopicGeneral, Status: channels.TopicOpen})
	if err != nil {
		t.Fatalf("seed topic: %v", err)
	}
	parent, err := svc.Hub().SendUserReply(context.Background(), ch.ID, top.ID, "render me", nil, nil, false, 0)
	if err != nil {
		t.Fatalf("seed message: %v", err)
	}
	if _, err := svc.Hub().SendUserReply(context.Background(), ch.ID, top.ID, "quoted reply", nil, nil, false, parent.ID); err != nil {
		t.Fatalf("seed quoted reply: %v", err)
	}
	if err := svc.Hub().PublishFile(top.ID, "deliverable.txt", []byte("file body")); err != nil {
		t.Fatalf("seed artifact: %v", err)
	}
	if _, err := svc.Store().AddKnowledge(channels.KnowledgeItem{ChannelID: ch.ID, TopicID: top.ID, Title: "cached knowledge", Content: "remember this"}); err != nil {
		t.Fatalf("seed knowledge: %v", err)
	}
	a.channels.activeID = ch.ID
	a.channels.activeTopicID = top.ID
	a.channels.loaded = true
	a.refreshChannelsCache(ch.ID, top.ID)
	a.loadTopicWork(top.ID)
	h.core.settle()
	foundKnowledge := false
	for _, k := range a.channels.knowledgeByChannel[ch.ID] {
		if k.Title == "cached knowledge" {
			foundKnowledge = true
		}
	}
	if !foundKnowledge {
		t.Fatalf("manual knowledge cache = %+v", a.channels.knowledgeByChannel[ch.ID])
	}
	if len(a.channels.artifactsByTopic[top.ID]) == 0 {
		t.Fatalf("artifact cache empty: %+v", a.channels.artifactsByTopic[top.ID])
	}

	before := h.totalCalls()
	tt := ui.NewTester(bindTestView(a, func() { a.channelsMain() }), 1000, 720)
	tt.Frame()
	tt.Frame()
	after := h.totalCalls()
	if after != before {
		t.Fatalf("render issued %d RPC(s), want 0: methods=%v", after-before, h.snapshot())
	}
	if !tt.HasText("render me") {
		t.Fatalf("render did not show cached channel content: %v", tt.Texts())
	}
	if !tt.HasText("引用") && !tt.HasText("Quoting") {
		t.Fatalf("render did not show cached quote bar: %v", tt.Texts())
	}
}

func TestChannelsDaemonGatewayResendAndEditFailClosed(t *testing.T) {
	h := newGatewayDaemonHarness(t)
	a := h.app
	ch, err := h.svc.Store().CreateChannel(channels.Channel{ProjectKey: "my-app", Name: "fail-closed"})
	if err != nil {
		t.Fatalf("seed channel: %v", err)
	}
	top, err := h.svc.Store().CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "fail-closed topic", Kind: channels.TopicGeneral, Status: channels.TopicOpen})
	if err != nil {
		t.Fatalf("seed topic: %v", err)
	}
	live := a.agentRPC
	rpcCount := func() int {
		return h.count(protocol.MethodChannelsResend) + h.count(protocol.MethodChannelsEditAndRerun)
	}
	cases := []struct {
		name  string
		setup func()
	}{
		{"daemonBacked without agentRPC", func() { a.agentRPC = nil }},
		{"daemonUnavailable with stale agentRPC", func() { a.agentRPC = live; a.daemonUnavailable = true }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a.daemonUnavailable = false
			a.agentRPC = live
			tc.setup()
			before := rpcCount()
			if err := a.channelGW().ResendMessage(ch.ID, top.ID, 42); err == nil {
				t.Fatal("ResendMessage succeeded without a live daemon link")
			}
			called := false
			var editErr error
			a.submitChannelEdit(&channelEdit{request: channels.EditRequest{
				ChannelID: ch.ID, TopicID: top.ID, MessageID: 42, Text: "retry",
			}}, func(err error) {
				called = true
				editErr = err
			})
			if !called || editErr == nil {
				t.Fatalf("submitChannelEdit called=%v err=%v, want fail-closed error", called, editErr)
			}
			if got := rpcCount() - before; got != 0 {
				t.Fatalf("fail-closed calls issued %d RPC(s), want 0", got)
			}
		})
	}
}

// TestChannelsDaemonGatewayControlFailClosedWithStaleClient proves the
// approval, elicitation, and member-disable controls fail closed when the
// daemon link is reported offline while a stale agentRPC handle is still set:
// no RPC leaves the app and pending approval/elicitation cards stay intact.
func TestChannelsDaemonGatewayControlFailClosedWithStaleClient(t *testing.T) {
	h := newGatewayDaemonHarness(t)
	a, svc := h.app, h.svc
	ch, err := svc.Store().CreateChannel(channels.Channel{ProjectKey: "my-app", Name: "control-fail-closed"})
	if err != nil {
		t.Fatalf("seed channel: %v", err)
	}
	top, err := svc.Store().CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "control-fail-closed topic", Kind: channels.TopicGeneral, Status: channels.TopicOpen})
	if err != nil {
		t.Fatalf("seed topic: %v", err)
	}
	key := channels.SessionKey(ch.ID, top.ID, "member-1")
	emit := func(kind string, payload any) {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("encode event payload: %v", err)
		}
		a.applyAgentEvent(protocol.Event{Type: kind, Payload: raw})
	}
	emit(protocol.EventChannelApproval, acpservice.RequestEvent{
		ID: key, ChannelAttempt: "turn-1", RequestID: 11,
		Request: acp.PermissionRequest{ToolCall: acp.ToolCall{Title: "approve"}, Options: []acp.PermissionOption{{OptionID: "allow", Kind: "allow_once"}}},
	})
	emit(protocol.EventChannelApproval, acpservice.ElicitEvent{
		ID: key, ChannelAttempt: "turn-1", RequestID: 12,
		Request: acp.ElicitationRequest{Message: "question"},
	})
	sess := a.channels.sessions[key]
	if sess == nil || sess.request == nil || sess.elicit == nil {
		t.Fatalf("pending input not mirrored: %+v", sess)
	}
	if got := len(a.channelPendingApprovals()); got != 1 {
		t.Fatalf("channelPendingApprovals() = %d, want 1", got)
	}

	// Simulate a dropped daemon link whose client handle is still cached.
	a.daemonUnavailable = true
	beforeTotal := h.totalCalls()
	beforeApprove := h.count(protocol.MethodAgentApprove)
	beforeElicit := h.count(protocol.MethodAgentElicit)
	beforeCancel := h.count(protocol.MethodChannelsCancelMember)

	a.err = ""
	a.channelApprove(ch.ID, top.ID, "member-1", "allow")
	if a.err == "" {
		t.Fatal("channelApprove did not report the offline daemon")
	}
	a.err = ""
	a.channelElicitAnswer(ch.ID, top.ID, "member-1", "accept", map[string]any{"answer": "yes"})
	if a.err == "" {
		t.Fatal("channelElicitAnswer did not report the offline daemon")
	}
	a.channelMemberDisabled(ch.ID, "member-1")
	time.Sleep(40 * time.Millisecond) // let any stray goroutine RPC surface

	if got := h.totalCalls() - beforeTotal; got != 0 {
		t.Fatalf("offline controls issued %d RPC(s), want 0: %v", got, h.snapshot())
	}
	if h.count(protocol.MethodAgentApprove) != beforeApprove ||
		h.count(protocol.MethodAgentElicit) != beforeElicit ||
		h.count(protocol.MethodChannelsCancelMember) != beforeCancel {
		t.Fatalf("offline controls reached unexpected RPCs: %v", h.snapshot())
	}
	sess = a.channels.sessions[key]
	if sess == nil || sess.request == nil || sess.elicit == nil || sess.requestPending != 1 || sess.elicitPending != 1 {
		t.Fatalf("offline controls must preserve pending cards, got %+v", sess)
	}
	if got := len(a.channelPendingApprovals()); got != 1 {
		t.Fatalf("offline controls dropped pending cards: got %d", got)
	}

	// The harness has no active provider request. Once the link is live
	// again the stale approval reaches RPC and is rejected; keep it until
	// an authoritative close event arrives.
	a.daemonUnavailable = false
	a.err = ""
	a.channelApprove(ch.ID, top.ID, "member-1", "allow")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if h.count(protocol.MethodAgentApprove) > beforeApprove && a.err != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if h.count(protocol.MethodAgentApprove) <= beforeApprove {
		t.Fatal("channelApprove did not reach the daemon after the link recovered")
	}
	if a.channels.sessions[key].request == nil || a.err == "" {
		t.Fatal("failed approval erased the pending request instead of reporting the error")
	}
	emit(protocol.EventChannelInputClosed, acpservice.ChannelInputClosedEvent{ID: key, ChannelAttempt: "turn-1", RequestID: 11, Outcome: "cancelled"})
	if a.channels.sessions[key].request != nil {
		t.Fatal("authoritative close did not clear the pending request")
	}
}

func TestChannelsDaemonGatewayThreadArtifactsPreheated(t *testing.T) {
	h := newGatewayDaemonHarness(t)
	a, svc := h.app, h.svc
	ch, err := svc.Store().CreateChannel(channels.Channel{ProjectKey: "my-app", Name: "thread-artifacts"})
	if err != nil {
		t.Fatalf("seed channel: %v", err)
	}
	mainTop, ok := ch.MainTopic()
	if !ok {
		t.Fatalf("seeded channel has no main topic: %+v", ch.Topics)
	}
	mainID := mainTop.ID
	parent, err := svc.Hub().SendUserReply(context.Background(), ch.ID, mainID, "thread parent", nil, nil, false, 0)
	if err != nil {
		t.Fatalf("seed parent: %v", err)
	}
	threadTop, err := svc.Store().FindOrCreateMessageThread(ch.ID, parent)
	if err != nil {
		t.Fatalf("seed thread: %v", err)
	}
	if err := svc.Hub().PublishFile(threadTop.ID, "thread-deliverable.txt", []byte("thread body")); err != nil {
		t.Fatalf("seed thread artifact: %v", err)
	}
	if err := svc.Hub().PublishFile(mainID, "main-deliverable.txt", []byte("main body")); err != nil {
		t.Fatalf("seed main artifact: %v", err)
	}
	a.channels.activeID = ch.ID
	a.channels.activeTopicID = mainID
	a.channels.loaded = true
	a.refreshChannelsCache(ch.ID, mainID)
	a.openThreadDrawer(ch.ID, threadTop.ID)

	threadArts := a.channels.artifactsByTopic[threadTop.ID]
	if len(threadArts) == 0 {
		t.Fatalf("thread artifacts cache empty after opening drawer: %+v", a.channels.artifactsByTopic)
	}
	rendered := a.channelGW().RenderArtifacts(threadTop.ID)
	if len(rendered) != len(threadArts) || rendered[0].Name != "thread-deliverable.txt" {
		t.Fatalf("RenderArtifacts(thread) = %+v, want thread-deliverable.txt", rendered)
	}
	if a.channels.dock.topicID != mainID {
		t.Fatalf("thread preheat overwrote main dock topic: %q, want %q", a.channels.dock.topicID, mainID)
	}
	if got := a.channels.dock.artifacts; len(got) == 0 || got[0].Name != "main-deliverable.txt" {
		t.Fatalf("main dock artifacts overwritten by thread preheat: %+v", got)
	}

	h.core.settle()
	before := h.totalCalls()
	tt := ui.NewTester(bindTestView(a, func() { a.channelsDock() }), 360, 900)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("话题串") && !tt.HasText("Thread") {
		t.Fatalf("thread drawer did not render: %v", tt.Texts())
	}
	// Give any stray background fetch time to reach the daemon pipe.
	time.Sleep(50 * time.Millisecond)
	tt.Frame()
	if got := h.totalCalls() - before; got != 0 {
		t.Fatalf("thread drawer render issued %d RPC(s), want 0: %v", got, h.snapshot())
	}
}
func TestChannelsDaemonGatewayDeletedQuoteNegativeCache(t *testing.T) {
	h := newGatewayDaemonHarness(t)
	a, svc := h.app, h.svc
	ch, err := svc.Store().CreateChannel(channels.Channel{ProjectKey: "my-app", Name: "deleted-quote"})
	if err != nil {
		t.Fatalf("seed channel: %v", err)
	}
	top, err := svc.Store().CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "quotes", Kind: channels.TopicGeneral, Status: channels.TopicOpen})
	if err != nil {
		t.Fatalf("seed topic: %v", err)
	}
	ctx := context.Background()
	parent, err := svc.Hub().SendUserReply(ctx, ch.ID, top.ID, "parent to delete", nil, nil, false, 0)
	if err != nil {
		t.Fatalf("seed parent: %v", err)
	}
	if _, err := svc.Hub().SendUserReply(ctx, ch.ID, top.ID, "reply keeps quote", nil, nil, false, parent.ID); err != nil {
		t.Fatalf("seed reply: %v", err)
	}
	if err := svc.Store().DeleteMessage(parent.ID); err != nil {
		t.Fatalf("delete parent: %v", err)
	}
	a.channels.activeID = ch.ID
	a.channels.activeTopicID = top.ID
	a.channels.loaded = true
	a.refreshChannelsCache(ch.ID, top.ID)
	h.core.settle()

	before := h.count(protocol.MethodChannelsMessagesGet)
	tt := ui.NewTester(bindTestView(a, func() { a.channelsMain() }), 1000, 720)
	tt.Frame()
	key := top.ID + ":" + itoa64(parent.ID)
	missingCached := func() bool {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
		return a.channels.quotedMissing[key]
	}
	waitForCondition(t, tt, missingCached, "deleted quote negative cache")
	for i := 0; i < 4; i++ {
		tt.Frame()
		time.Sleep(5 * time.Millisecond)
	}
	if got := h.count(protocol.MethodChannelsMessagesGet) - before; got != 1 {
		t.Fatalf("deleted quote render issued %d channels.messages.get RPC(s), want 1", got)
	}
	if !tt.HasText("原消息不可用") && !tt.HasText("Original message unavailable") {
		t.Fatalf("deleted quote did not render fallback preview: %v", tt.Texts())
	}

	// Offline daemon: a cold cache must not spawn RPCs from View().
	a.stateMu.Lock()
	delete(a.channels.quotedMissing, key)
	a.channels.quotedMsgs = map[string]map[int64]channels.Message{}
	a.channels.quotedFetching = map[string]bool{}
	a.stateMu.Unlock()
	a.daemonUnavailable = true
	beforeOffline := h.count(protocol.MethodChannelsMessagesGet)
	ttOffline := ui.NewTester(bindTestView(a, func() { a.channelsMain() }), 1000, 720)
	for i := 0; i < 4; i++ {
		ttOffline.Frame()
		time.Sleep(5 * time.Millisecond)
	}
	if got := h.count(protocol.MethodChannelsMessagesGet) - beforeOffline; got != 0 {
		t.Fatalf("offline render issued %d channels.messages.get RPC(s), want 0", got)
	}
}
