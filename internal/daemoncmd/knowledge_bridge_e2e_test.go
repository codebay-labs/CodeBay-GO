package daemoncmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestInProcessBridgeGroupKnowledgeSearchAndExactSource(t *testing.T) {
	e := newBridgeE2E(t)
	s := e.h.channels.Store()
	own, err := s.AddKnowledge(channels.KnowledgeItem{ChannelID: e.channelID, TopicID: e.topicID, Title: "fixture design decision", Content: strings.Repeat("fixture knowledge body ", 400), Pinned: true})
	if err != nil {
		t.Fatal(err)
	}
	historic, err := s.AddKnowledge(channels.KnowledgeItem{ChannelID: e.channelID, TopicID: e.topicID, Title: "fixture retired decision", Content: "previous decision", Status: channels.KnowledgeSuperseded})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateChannel(channels.Channel{Name: "separate", ProjectKey: "other-project"})
	if err != nil {
		t.Fatal(err)
	}
	private, err := s.AddKnowledge(channels.KnowledgeItem{ChannelID: other.ID, Title: "fixture outside group", Content: "outside scope"})
	if err != nil {
		t.Fatal(err)
	}
	path := func(group, query string, include bool) string {
		q := url.Values{"group_id": {group}, "q": {query}, "limit": {"20"}}
		if include {
			q.Set("include_history", "true")
		}
		return "/v1/workspace/knowledge?" + q.Encode()
	}
	fetch := func(group, query string, include bool) []channels.KnowledgeItem {
		t.Helper()
		r := e.expect(http.MethodGet, path(group, query, include), "", nil, http.StatusOK, "")
		var out struct {
			Items []channels.KnowledgeItem `json:"items"`
		}
		if err = json.Unmarshal(r.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Items
	}
	items := fetch(e.channelID, "fixture", false)
	if len(items) != 1 || items[0].ID != own.ID || items[0].ChannelID != e.channelID || len(items[0].Content) > 4096 || !items[0].ContentTruncated {
		t.Fatalf("wrong bounded group lookup %+v", items)
	}
	// Toggling a pin from a bounded search result must not truncate the
	// original manually saved knowledge content.
	clipped := items[0]
	clipped.Pinned = false
	if _, perr := vfsRPC(t, e.h, localRPCContext(), protocol.MethodChannelsKnowledgeSave, clipped); perr != nil {
		t.Fatalf("metadata update from excerpt failed: %v", perr)
	}
	full, err := s.GetKnowledge(own.ID)
	if err != nil || full.Content != own.Content || full.Pinned {
		t.Fatalf("compact save corrupted full note length=%d want=%d err=%v", len(full.Content), len(own.Content), err)
	}
	items = fetch(e.channelID, "fixture", true)
	if len(items) != 2 {
		t.Fatalf("history missing %+v", items)
	}
	seenHistory := false
	for _, v := range items {
		if v.ID == historic.ID {
			seenHistory = true
		}
		if v.ID == private.ID {
			t.Fatal("cross-group item")
		}
	}
	if !seenHistory {
		t.Fatal("superseded version absent")
	}
	if items = fetch(other.ID, "fixture", false); len(items) != 1 || items[0].ID != private.ID {
		t.Fatalf("wrong second group %+v", items)
	}
	e.expect(http.MethodGet, path("missing-group", "fixture", false), "", nil, http.StatusNotFound, "")
	e.expect(http.MethodGet, "/v1/workspace/knowledge?group_id="+url.QueryEscape(e.channelID)+"&limit=101", "", nil, http.StatusBadRequest, "")
	// Publish through a genuine live Hub member/MCP ticket on a synthetic
	// remote bridge. Verify the resulting automatic knowledge via paired HTTP.
	body := []byte("source fixture original bytes\n")
	manual := []byte("user file only\n")
	if err = e.h.channels.Hub().PublishFile(e.topicID, "manual-knowledge-fixture.txt", manual); err != nil {
		t.Fatal(err)
	}
	for _, item := range fetch(e.channelID, "manual-knowledge-fixture", false) {
		if item.Artifact != nil && item.Artifact.Name == "manual-knowledge-fixture.txt" {
			t.Fatal("manual publication auto-indexed")
		}
	}
	remote := &knowledgeRemoteFixture{}
	e.h.channels.SetRemoteBridge(remote)
	member, err := s.AddMember(channels.Member{ChannelID: e.channelID, Handle: "fixture-author", AgentKind: "codex", Remote: "fixture-host", WorkDir: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	hub := e.h.channels.Hub()
	if _, err = hub.SendUserMessageWithMentions(ctx, e.channelID, e.topicID, "publish relevant fixture evidence", []string{member.ID}, nil); err != nil {
		t.Fatal(err)
	}
	req := remote.sent
	if req.MessageID <= 0 {
		t.Fatal("fixture member never dispatched")
	}
	ticket := channelmcp.Ticket{ID: req.SessionKey, Turn: req.MessageID, Attempt: req.Attempt}
	sent := hub.ChannelTool(member.Remote, ticket, channelmcp.Call{Name: "artifact_publish", Args: channelmcp.Args{Path: "knowledge-fixture.txt", Name: "knowledge-fixture.txt", Text: "actual source file"}, Data: body})
	if sent.Error != "" {
		t.Fatal(sent.Error)
	}
	hub.CompleteAttempt(ctx, e.channelID, e.topicID, member.ID, req.Attempt, "Completed fixture publication with verified evidence.", 0, nil)
	items = fetch(e.channelID, "knowledge-fixture", false)
	var source *channels.KnowledgeArtifactRef
	for _, item := range items {
		if item.Automatic && item.Artifact != nil && item.Artifact.Name == "knowledge-fixture.txt" {
			source = item.Artifact
			break
		}
	}
	if source == nil || source.TopicID != e.topicID || source.ID <= 0 || source.Version <= 0 || source.MessageID <= 0 || source.Digest == "" {
		t.Fatalf("exact source missing %+v", items)
	}
	query := url.Values{"group_id": {e.channelID}, "topic_id": {source.TopicID}, "id": {fmt.Sprint(source.ID)}, "version": {fmt.Sprint(source.Version)}, "hash": {source.Digest}, "offset": {"0"}, "limit": {"1024"}}
	r := e.expect(http.MethodGet, "/v1/workspace/deliverable/artifact/blob?"+query.Encode(), "", nil, http.StatusOK, "")
	var blob protocol.DeliverableBlob
	if err = json.Unmarshal(r.Body.Bytes(), &blob); err != nil || string(blob.Data) != string(body) || !blob.Done {
		t.Fatalf("exact stored source changed %+v %v", blob, err)
	}
	query.Set("group_id", other.ID)
	e.expect(http.MethodGet, "/v1/workspace/deliverable/artifact/blob?"+query.Encode(), "", nil, http.StatusNotFound, "")
	saved := e.defaultScopes()
	e.setScopes(withoutScope(saved, protocol.ScopeChatRead))
	e.expect(http.MethodGet, path(e.channelID, "fixture", false), "", nil, http.StatusForbidden, "")
	e.setScopes(saved)
	// Existing scoped writes must not use a stale ID belonging to another group.
	if _, perr := vfsRPC(t, e.h, localRPCContext(), protocol.MethodChannelsKnowledgeDelete, map[string]any{"id": private.ID, "channel_id": e.channelID}); perr == nil || perr.Code != protocol.CodeNotFound {
		t.Fatalf("cross-group delete %v", perr)
	}
	if _, perr := vfsRPC(t, e.h, localRPCContext(), protocol.MethodChannelsKnowledgeSave, map[string]any{"id": private.ID, "channel_id": e.channelID, "title": "bad", "content": "bad"}); perr == nil || perr.Code != protocol.CodeNotFound {
		t.Fatalf("cross-group update %v", perr)
	}
	kept, err := s.GetKnowledge(private.ID)
	if err != nil || kept.Content != "outside scope" {
		t.Fatalf("other group's item changed %+v %v", kept, err)
	}
}

// No SSH or model calls: the real daemon driver and Hub dispatch into a test
// transport; publication is then performed with the actual attempt ticket.
type knowledgeRemoteFixture struct{ sent channels.TurnRequest }

func (f *knowledgeRemoteFixture) SendTurn(_ context.Context, req channels.TurnRequest) error {
	f.sent = req
	return nil
}
func (*knowledgeRemoteFixture) CancelMember(string, string) {}
func (*knowledgeRemoteFixture) CloseMember(string, string)  {}
func (*knowledgeRemoteFixture) EnsureWorktree(context.Context, string, string, string, string) (string, string, string, error) {
	return "", "", "", nil
}
func (*knowledgeRemoteFixture) RemoveWorktree(context.Context, string, string, string, bool) error {
	return nil
}
