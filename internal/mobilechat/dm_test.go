package mobilechat

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestDMsRequestAndDecode(t *testing.T) {
	c, rt := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/dms" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+testToken {
			t.Errorf("Authorization = %q", got)
		}
		io.WriteString(w, `{"dms":[{"id":"dm1","topic_id":"tdm1","peer":{"handle":"@Dev","name":"Dev"},"title":"Dev"}]}`)
	})
	dms, err := c.DMs(context.Background())
	if err != nil {
		t.Fatalf("DMs() error = %v", err)
	}
	if len(dms) != 1 || dms[0].ID != "dm1" || dms[0].TopicID != "tdm1" || dms[0].Peer.Handle != "Dev" {
		t.Fatalf("DMs() = %+v", dms)
	}
	reqs := rt.requests()
	if len(reqs) != 1 || reqs[0].Host != "100.64.0.10:8080" {
		t.Fatalf("requests = %+v", reqs)
	}
	if strings.Contains(reqs[0].Path+"?"+reqs[0].Query, testToken) {
		t.Fatal("token must never appear in URL")
	}
}

func TestDMsRejectsInvalidAndFillsDefaults(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"dms":[{"id":"dm1","topic_id":"t1","peer":{"handle":"dev","name":""},"title":""}]}`)
	})
	dms, err := c.DMs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if dms[0].Title != "dev" || dms[0].Peer.Name != "dev" {
		t.Fatalf("defaults not filled: %+v", dms[0])
	}
	for _, body := range []string{
		`{"dms":[{"id":"","topic_id":"t1","peer":{"handle":"dev"}}]}`,
		`{"dms":[{"id":"dm1","topic_id":"","peer":{"handle":"dev"}}]}`,
		`{"dms":[{"id":"dm1","topic_id":"t1","peer":{"handle":""}}]}`,
		`{"dms":[{"id":"dm1","topic_id":"t1","peer":{"handle":"a\u0001b"}}]}`,
	} {
		c2, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
		if _, err := c2.DMs(context.Background()); err == nil {
			t.Fatalf("DMs accepted invalid payload %s", body)
		}
	}
}

func TestContactsRequestAndDecode(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/contacts" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		io.WriteString(w, `{"contacts":[{"handle":"dev","name":"Dev"},{"handle":"","name":"skip"},{"handle":"ops","name":""}]}`)
	})
	contacts, err := c.Contacts(context.Background())
	if err != nil {
		t.Fatalf("Contacts() error = %v", err)
	}
	if len(contacts) != 2 || contacts[0] != (Contact{Handle: "dev", Name: "Dev"}) || contacts[1] != (Contact{Handle: "ops", Name: "ops"}) {
		t.Fatalf("Contacts() = %+v", contacts)
	}
}

func TestOpenDMRequestAndValidation(t *testing.T) {
	calls := 0
	c, rt := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/v1/dms" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if r.URL.RawQuery != "" {
			t.Errorf("handle must not appear in URL query: %q", r.URL.RawQuery)
		}
		var body OpenDMRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if body.Handle != "dev" {
			t.Errorf("body = %+v", body)
		}
		io.WriteString(w, `{"id":"dm1","topic_id":"tdm1","peer":{"handle":"dev","name":"Dev"},"title":"Dev"}`)
	})
	dm, err := c.OpenDM(context.Background(), "  @dev  ")
	if err != nil {
		t.Fatalf("OpenDM() error = %v", err)
	}
	if dm.ID != "dm1" || dm.TopicID != "tdm1" || dm.Peer.Name != "Dev" {
		t.Fatalf("DM = %+v", dm)
	}
	if calls != 1 {
		t.Fatalf("calls = %d", calls)
	}
	reqs := rt.requests()
	if len(reqs) != 1 || strings.Contains(reqs[0].Path+"?"+reqs[0].Query, "dev") {
		t.Fatalf("requests = %+v", reqs)
	}
	// Validation happens before any network call.
	for _, bad := range []string{"", "  @ ", "a\x01b", strings.Repeat("x", MaxIDBytes+1)} {
		if _, err := c.OpenDM(context.Background(), bad); err == nil {
			t.Fatalf("OpenDM accepted invalid handle %q", bad)
		}
	}
	if calls != 1 {
		t.Fatalf("invalid handles must not hit the network, calls = %d", calls)
	}
}

func TestOpenDMNotRetriedAndBadResponseRejected(t *testing.T) {
	calls := 0
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, `{"error":"upstream unavailable"}`, http.StatusBadGateway)
	})
	if _, err := c.OpenDM(context.Background(), "dev"); err == nil {
		t.Fatal("expected OpenDM to fail")
	}
	if calls != 1 {
		t.Fatalf("OpenDM must not retry, calls = %d", calls)
	}
	for _, body := range []string{
		`{"id":"","topic_id":"t1","peer":{"handle":"dev"}}`,
		`{"id":"dm1","topic_id":"","peer":{"handle":"dev"}}`,
		`{"id":"dm1","topic_id":"t1","peer":{"handle":""}}`,
	} {
		c2, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
		if _, err := c2.OpenDM(context.Background(), "dev"); err == nil {
			t.Fatalf("OpenDM accepted invalid response %s", body)
		}
	}
}

func TestManageDMsAndContacts(t *testing.T) {
	m := NewManager()
	m.SetGroups([]Group{{ID: "g1", Name: "G"}})
	m.SetTopics("g1", []Topic{{ID: "t1", Title: "T"}})
	m.SetDMs([]DM{{ID: "dm1", Peer: Member{Handle: "dev", Name: "Dev"}, TopicID: "tdm1", Title: "Dev"}})
	m.SetContacts([]Contact{{Handle: "dev", Name: "Dev"}})
	if dm, ok := m.DM("dm1"); !ok || dm.Peer.Handle != "dev" {
		t.Fatalf("DM() = %+v, %v", dm, ok)
	}
	if _, ok := m.DM("missing"); ok {
		t.Fatal("DM found a missing conversation")
	}
	m.AddDM(DM{ID: "dm1", Peer: Member{Handle: "dev", Name: "Dev2"}, TopicID: "tdm1", Title: "Dev2"})
	m.AddDM(DM{ID: "dm2", Peer: Member{Handle: "ops", Name: "Ops"}, TopicID: "tdm2", Title: "Ops"})
	if dms := m.DMs(); len(dms) != 2 || dms[0].ID != "dm2" || dms[1].Title != "Dev2" {
		t.Fatalf("DMs() = %+v", dms)
	}
	if contacts := m.Contacts(); len(contacts) != 1 || contacts[0].Handle != "dev" {
		t.Fatalf("Contacts() = %+v", contacts)
	}
	// Copies are isolated from the caller's slices.
	dms := m.DMs()
	dms[0].Title = "changed"
	if m.DMs()[0].Title == "changed" {
		t.Fatal("DMs() returned the manager's own slice")
	}
	contacts := m.Contacts()
	contacts[0].Name = "changed"
	if m.Contacts()[0].Name == "changed" {
		t.Fatal("Contacts() returned the manager's own slice")
	}
	if chat := m.Chat("dm1", "tdm1"); chat == nil {
		t.Fatal("DM chat not managed")
	}
}
