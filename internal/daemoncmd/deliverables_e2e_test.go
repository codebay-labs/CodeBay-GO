package daemoncmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Exercise the exact paired-mobile HTTP entry points, through their real IPC
// backend and scoped handlers, not an Android transport mock.
func TestInProcessBridgeDeliverablesAndSourceArtifact(t *testing.T) {
	e := newBridgeE2E(t)
	s := e.h.channels.Store()
	msg, err := s.AppendMessage(channels.Message{ChannelID: e.channelID, TopicID: e.topicID, SenderType: channels.SenderMember, Text: "fixture result"})
	if err != nil {
		t.Fatal(err)
	}
	old := []byte("before\n")
	next := []byte("after\n")
	oh := sha256.Sum256(old)
	nh := sha256.Sum256(next)
	before, after := hex.EncodeToString(oh[:]), hex.EncodeToString(nh[:])
	d := channels.Deliverable{ID: "fixture-turn", ChannelID: e.channelID, TopicID: e.topicID, MessageID: msg.ID, Kind: "turn", Title: "actual fixture", Status: "done", Version: 1, Coverage: "complete", Changes: []channels.DeliverableChange{{Path: "fixture.txt", Operation: "modified", BeforeBlob: before, AfterBlob: after}}}
	if err = s.PutDeliverable(d, map[string][]byte{before: old, after: next}); err != nil {
		t.Fatal(err)
	}
	big := bytes.Repeat([]byte("SOURCE-ONLY-FIXTURE-BODY"), 140000)
	if err = e.h.channels.Hub().PublishFile(e.topicID, "large-fixture.bin", big); err != nil {
		t.Fatal(err)
	}
	q := url.Values{"group_id": {e.channelID}, "topic_id": {e.topicID}}
	listURL := "/v1/workspace/deliverables?" + q.Encode()
	r := e.expect(http.MethodGet, listURL, "", nil, http.StatusOK, "")
	var listing protocol.DeliverableList
	if err = json.Unmarshal(r.Body.Bytes(), &listing); err != nil {
		t.Fatal(err)
	}
	if len(listing.Items) < 2 {
		t.Fatalf("missing result/archive: %v", listing.Items)
	}
	var art protocol.DeliverableArtifact
	for _, item := range listing.Items {
		for _, a := range item.Artifacts {
			if a.Name == "large-fixture.bin" {
				art = a
			}
		}
	}
	if !art.SourceOnly || art.Size != len(big) {
		t.Fatalf("source-only metadata wrong: %+v", art)
	}
	blobq := url.Values{"group_id": {e.channelID}, "topic_id": {e.topicID}, "deliverable_id": {d.ID}, "hash": {after}}
	var blob protocol.DeliverableBlob
	r = e.expect(http.MethodGet, "/v1/workspace/deliverable/blob?"+blobq.Encode(), "", nil, http.StatusOK, "")
	if err = json.Unmarshal(r.Body.Bytes(), &blob); err != nil || !bytes.Equal(blob.Data, next) || !blob.Done {
		t.Fatalf("bad audited blob: %+v %v", blob, err)
	}
	// The phone reads large bytes only via explicit, authenticated source-local chunks.
	aq := url.Values{"group_id": {e.channelID}, "topic_id": {e.topicID}, "id": {fmt.Sprint(art.ID)}, "version": {fmt.Sprint(art.Version)}, "hash": {art.Digest}, "offset": {"0"}, "limit": {"65536"}}
	aurl := "/v1/workspace/deliverable/artifact/blob?" + aq.Encode()
	r = e.expect(http.MethodGet, aurl, "", nil, http.StatusOK, "")
	if err = json.Unmarshal(r.Body.Bytes(), &blob); err != nil || !bytes.Equal(blob.Data, big[:65536]) || blob.Done || blob.NextOffset != 65536 {
		t.Fatalf("bad source chunk: size=%d offset=%d next=%d done=%t err=%v", len(blob.Data), blob.Offset, blob.NextOffset, blob.Done, err)
	}
	milestone, _ := json.Marshal(map[string]any{"group_id": e.channelID, "topic_id": e.topicID, "title": "phase", "summary": "test result", "result_ids": []string{d.ID}})
	hdr := map[string]string{"Idempotency-Key": "fixture-milestone-1"}
	a := e.expect(http.MethodPost, "/v1/workspace/deliverables/milestone", string(milestone), hdr, http.StatusOK, "")
	b := e.expect(http.MethodPost, "/v1/workspace/deliverables/milestone", string(milestone), hdr, http.StatusOK, "")
	if !bytes.Equal(a.Body.Bytes(), b.Body.Bytes()) {
		t.Fatalf("duplicate milestone differs: %s %s", a.Body, b.Body)
	}
	saved := e.defaultScopes()
	e.setScopes(withoutScope(saved, protocol.ScopeWorkspaceRead))
	e.expect(http.MethodGet, listURL, "", nil, http.StatusForbidden, "")
	e.expect(http.MethodGet, aurl, "", nil, http.StatusForbidden, "")
	e.setScopes(saved)
	blobq.Set("topic_id", e.verifyTopicID)
	e.expect(http.MethodGet, "/v1/workspace/deliverable/blob?"+blobq.Encode(), "", nil, http.StatusNotFound, "")
}
