package app

import (
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/egoist/mygo/ui"
)

func TestChannelContextWindow(tst *testing.T) {
	raw := &acp.TurnContext{Used: 1006442, Size: 1048576}
	m := channels.Message{SenderID: "member", Status: channels.MessageDone, CreatedAt: time.UnixMilli(10), DurationMs: 25, Context: &acp.TurnContext{Used: raw.Used, Size: raw.Size, ProxyInput: 122251, ProxyOutput: 1859}}
	if latestMeasuredContext([]channels.Message{m}, "member") != m.Context {
		tst.Fatal("workspace reading differs from message")
	}
	if latestMeasuredContext([]channels.Message{m, {Status: channels.MessageDone, SenderID: "member"}}, "member") != nil {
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
	for _, label := range []string{t("实测 12%", "Measured 12%"), t("客户端 96%", "Client 96%"), t("实测 20%", "Measured 20%")} {
		if !tt.HasText(label) {
			tst.Fatalf("missing %q in %v", label, tt.Texts())
		}
	}
}

func TestChannelContextHealthUsesConcreteReason(tst *testing.T) {
	u := acp.TurnContext{Used: 90, Size: 100, Managed: true, BuiltinHealth: "observe", BuiltinReason: "unsupported_request", ProxyUsage: "missing_sample"}
	if got := channelContextSource(u); got != t("客户端 ", "Client ") {
		tst.Fatalf("source = %q", got)
	}
	if got := channelContextProxyDetail(u); !strings.Contains(got, t("请求未返回可识别的用量。", "Request returned no recognizable usage.")) {
		tst.Fatalf("proxy detail = %q", got)
	}
	detail, warning := channelContextHealthDetail(u)
	if warning || !strings.Contains(detail, t("本次请求格式不支持改写。", "This request format does not support rewriting.")) {
		tst.Fatalf("observe detail = %q, warning=%v", detail, warning)
	}
	u.ProxyUsage, u.ProxyInput = "measured", 10
	if got := channelContextSource(u); got != t("实测 ", "Measured ") {
		tst.Fatalf("measured source = %q", got)
	}
	u.BuiltinHealth, u.BuiltinReason = "budget", "over_budget"
	if _, warning := channelContextHealthDetail(u); !warning {
		tst.Fatal("budget warning suppressed")
	}
}
