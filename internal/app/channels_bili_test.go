package app

import (
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/bilicontext"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/egoist/mygo/ui"
)

func TestChannelBiliWindow(tst *testing.T) {
	raw := &acp.TurnContext{Used: 1006442, Size: 1048576}
	m := channels.Message{SenderID: "member", Status: channels.MessageDone, CreatedAt: time.UnixMilli(10), DurationMs: 25, Context: raw}
	sample := biliHistoryItem{turn: bilicontext.Turn{Session: "session", Start: 10, End: 36}, reading: bilicontext.Reading{Input: 122251, Output: 1859}}
	if applyBiliReading(&m, sample) {
		tst.Fatal("mismatched attempt was accepted")
	}
	sample.turn.End = 35
	if !applyBiliReading(&m, sample) || raw.WindowUsed() != 1006442 || m.Context.WindowUsed() != 124110 {
		tst.Fatalf("raw=%+v enriched=%+v", raw, m.Context)
	}
	if latestBiliContext([]channels.Message{m}, "member") != m.Context {
		tst.Fatal("workspace reading differs from message")
	}
	if latestBiliContext([]channels.Message{m, {Status: channels.MessageDone, SenderID: "member"}}, "member") != nil {
		tst.Fatal("reused a previous turn")
	}
	a := New()
	a.palette = Light()
	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			a.channelContextLabel(*m.Context)
			a.channelContextLabel(acp.TurnContext{Used: 96, Size: 100, Managed: true})
			a.channelContextLabel(*raw)
			a.channelContextLabel(acp.TurnContext{Used: 90, Size: 100, Managed: true, ProxyInput: 20, BuiltinHealth: "ok", FoldedItems: 2, SavedTokens: 70})
		})
	}, 500, 200)
	tt.Frame()
	for _, label := range []string{"Bili 12%", "ACP 96%", "96%", t("内置 20%", "Built-in 20%")} {
		if !tt.HasText(label) {
			tst.Fatalf("missing %q in %v", label, tt.Texts())
		}
	}
}
