package channelsapi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

func TestMobileOpenDM(t *testing.T) {
	store, err := channels.Open(filepath.Join(t.TempDir(), "chat.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := &Service{store: store}
	ch, err := store.CreateChannel(channels.Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev", AgentKind: "codex", Enabled: true, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	call := func(id string) (any, error) {
		raw, _ := json.Marshal(map[string]string{"group_id": ch.ID, "member_id": id})
		return svc.openDM(context.Background(), raw)
	}
	if _, err := call("missing"); err == nil {
		t.Fatal("unknown member accepted")
	}
	first, err := call(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	again, err := call(m.ID)
	if err != nil || first.(map[string]string)["id"] != again.(map[string]string)["id"] {
		t.Fatal("DM was not reused", err)
	}
}
