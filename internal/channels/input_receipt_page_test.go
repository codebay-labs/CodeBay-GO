package channels

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestInputReceiptsBoundedAcrossTopics(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "chat.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ch, err := st.CreateChannel(Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateChannel(Channel{ProjectKey: "demo", Name: "other"})
	if err != nil {
		t.Fatal(err)
	}
	appendMsg := func(ch Channel, who SenderType, tools []ToolSummary) Message {
		t.Helper()
		m, err := st.AppendMessage(Message{ChannelID: ch.ID, TopicID: ch.Topics[0].ID, SenderType: who, SenderID: "member", SenderName: "Developer", Text: "TOP-SECRET", Tools: tools})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	receipt := func(id int) ToolSummary {
		return ToolSummary{CallID: fmt.Sprintf("channel-input:%d", id), Kind: "channel_question", Status: "answered", Name: "PRIVATE QUESTION", Output: "SECRET ANSWER", StartedMs: 123, EndedMs: 456}
	}
	oldest := appendMsg(ch, SenderMember, []ToolSummary{receipt(42)})
	for i := 0; i < inputReceiptScan; i++ {
		appendMsg(ch, SenderUser, nil)
	}
	unrelated := appendMsg(other, SenderMember, []ToolSummary{receipt(43)})
	// Never project a non-member or non-reserved tool, even if their status matches.
	appendMsg(ch, SenderUser, []ToolSummary{receipt(44)})
	forged := receipt(45)
	forged.CallID = "ordinary-tool"
	invalid := receipt(46)
	invalid.CallID = "channel-input:forged"
	appendMsg(ch, SenderMember, []ToolSummary{forged, invalid})
	newest := appendMsg(ch, SenderMember, []ToolSummary{receipt(47)})
	first, err := st.InputReceipts(ctx, "", "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Items) != 2 || first.Items[0].MessageID != newest.ID || first.Items[1].MessageID != unrelated.ID || first.NextBeforeID <= oldest.ID {
		t.Fatalf("first page %+v", first)
	}
	next, err := st.InputReceipts(ctx, "", "", first.NextBeforeID, first.NextBeforeTool)
	if err != nil || len(next.Items) != 1 || next.Items[0].MessageID != oldest.ID || next.NextBeforeID != 0 {
		t.Fatalf("next %+v %v", next, err)
	}
	raw, _ := json.Marshal(first)
	for _, secret := range []string{"TOP-SECRET", "SECRET ANSWER", "PRIVATE QUESTION"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("leaked %q", secret)
		}
	}
	scoped, err := st.InputReceipts(ctx, other.ID, other.Topics[0].ID, 0, 0)
	if err != nil || len(scoped.Items) != 1 || scoped.Items[0].MessageID != unrelated.ID {
		t.Fatalf("scoped %+v %v", scoped, err)
	}
	mismatch, err := st.InputReceipts(ctx, ch.ID, other.Topics[0].ID, 0, 0)
	if err != nil || len(mismatch.Items) != 0 || mismatch.NextBeforeID != 0 {
		t.Fatalf("scope mismatch %+v %v", mismatch, err)
	}
	// More than one result page of receipts within one message: no dropped/duplicate item.
	many := make([]ToolSummary, inputReceiptLimit+7)
	for i := range many {
		many[i] = receipt(1000 + i)
	}
	large := appendMsg(other, SenderMember, many)
	var found []int64
	var id int64
	var tool int
	for i := 0; i < 4; i++ {
		p, err := st.InputReceipts(ctx, other.ID, "", id, tool)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Items) > inputReceiptLimit {
			t.Fatal("unbounded page")
		}
		for _, r := range p.Items {
			if r.MessageID == large.ID {
				found = append(found, r.RequestID)
			}
		}
		id, tool = p.NextBeforeID, p.NextBeforeTool
		if id == 0 {
			break
		}
	}
	if len(found) != len(many) {
		t.Fatalf("wanted %d receipts; got %d", len(many), len(found))
	}
	for i, id := range found {
		if want := int64(1000 + len(many) - i - 1); id != want {
			t.Fatalf("receipt %d=%d want %d", i, id, want)
		}
	}
}
