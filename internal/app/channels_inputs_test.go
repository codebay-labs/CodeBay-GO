package app

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestChannelInputTypedSchemaAndVisibleReceipt(tst *testing.T) {
	fields, supported := channelQuestionFields(json.RawMessage(`{"properties":{"plan":{"enum":["A","B"]},"check":{"type":"boolean"},"tags":{"type":"array","items":{"enum":["one","two"]}}},"required":["plan","check"]}`))
	if !supported {
		tst.Fatal("valid schema rejected")
	}
	if _, ok := channelQuestionContent(fields, map[string]string{"plan": "A"}); ok {
		tst.Fatal("submitted missing required boolean")
	}
	out, ok := channelQuestionContent(fields, map[string]string{"plan": "B", "check": "true", "tags": "[\"one\",\"two\"]"})
	if !ok || out["plan"] != "B" || out["check"] != true {
		tst.Fatal(out)
	}
	if _, ok := channelQuestionContent(fields, map[string]string{"plan": "unknown", "check": "true"}); ok {
		tst.Fatal("fabricated answer")
	}
	if _, supported := channelQuestionFields(json.RawMessage(`{"type":"object"}`)); supported {
		tst.Fatal("invented schema field")
	}
	if _, allowed := pickChannelPermissionOption(nil, "allow_once"); allowed {
		tst.Fatal("missing option became authorization")
	}
	if _, allowed := pickChannelPermissionOption([]acp.PermissionOption{{OptionID: "permanent", Kind: "allow_always"}}, "allow_once"); allowed {
		tst.Fatal("once escalated to permanent approval")
	}
	a := New()
	a.palette = Dark()
	key := channels.SessionKey("c", "t", "m")
	a.channels = &channelsState{sessions: map[string]*channelMemberSession{key: {channelID: "c", topicID: "t", memberID: "m", elicit: &agentPendingElicitation{ID: 5, Request: acp.ElicitationRequest{Message: "Choose a plan", RequestedSchema: json.RawMessage(`{"properties":{"plan":{"enum":["A","B"]}},"required":["plan"]}`)}}, elicitDraft: map[string]string{}}}}
	active := channels.Message{ID: 9, ChannelID: "c", TopicID: "t", SenderID: "m", Status: channels.MessageStreaming, Tools: []channels.ToolSummary{{CallID: "channel-input:5", Kind: "channel_question", Name: "Choose a plan", Status: "pending"}}}
	done := channels.Message{ID: 10, ChannelID: "c", TopicID: "t", SenderID: "m", Status: channels.MessageDone, Tools: []channels.ToolSummary{{CallID: "channel-input:6", Kind: "channel_question", Name: "Choose a plan", Status: "answered", Output: "B"}, {CallID: "channel-input:7", Kind: "channel_permission", Name: "Run tests", Status: "allow_once"}}}
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(a.palette.Canvas), style.Padding(16), style.Gap(10)).Children(func() { a.channelInputReceiptCards(active); a.channelInputReceiptCards(done) })
	}, 660, 420)
	tt.SetDark(true)
	tt.Frame()
	if dir := os.Getenv("CODEBAY_INPUT_CAPTURE"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "channel-input-receipts.png"))
		if err != nil {
			tst.Fatal(err)
		}
		if err = png.Encode(f, tt.Image()); err != nil {
			f.Close()
			tst.Fatal(err)
		}
		f.Close()
	}
	for _, want := range []string{"Choose a plan", "A", "B", t("已提交回答", "Answered"), t("选择：", "Selected: ") + "B", t("已允许一次", "Allowed once")} {
		if !tt.HasText(want) {
			tst.Fatalf("missing %q: %v", want, tt.Texts())
		}
	}
}
