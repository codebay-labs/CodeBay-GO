package channelsapi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/sidequery"
)

func TestDaemonSideQueryRPC(t *testing.T) {
	svc, err := New(Options{DBPath: filepath.Join(t.TempDir(), "channels")})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	ch, err := svc.store.CreateChannel(channels.Channel{Name: "研发", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	top := ch.Topics[0]
	m, err := svc.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev", AgentKind: "claudeCode", WorkDir: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	r := sidequery.Request{RequestID: "rpc", Kind: "progress", ChannelID: ch.ID, TopicID: top.ID, MemberID: m.ID}
	body, _ := json.Marshal(r)
	if _, err := svc.sideStart(context.Background(), body); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		raw, err := svc.sidePoll(context.Background(), body)
		if err != nil {
			t.Fatal(err)
		}
		status := raw.(sidequery.JobStatus)
		if status.Done {
			if status.Error != "" || len(status.Result.Members) != 1 || status.Result.Members[0].MemberID != m.ID {
				t.Fatalf("%+v", status)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("query failed to complete")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := svc.sideCancel(context.Background(), body); err != nil {
		t.Fatal(err)
	}
	msgs, _ := svc.store.ListTopicMessages(top.ID, 0)
	if len(msgs) != 0 {
		t.Fatalf("query sent messages: %+v", msgs)
	}
}
