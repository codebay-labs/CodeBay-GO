package channels

import (
	"strings"
	"testing"
	"unicode"

	"github.com/codebay-labs/codebay-go/internal/policy"
)

func TestGroupChannelInstructions(t *testing.T) {
	self := Member{ID: "lead", Handle: "lead", Enabled: true, RoleKind: RoleDev}
	peer := Member{ID: "review", Handle: "review", Enabled: true, RoleKind: RoleReview}
	ch := Channel{Name: "team", LeadMemberID: self.ID, Members: []Member{self, peer}, Policies: []policy.Rule{{Deny: policy.CapBuild, Reroute: "review"}}}
	req := TurnRequest{Channel: ch, Member: self}
	system := req.SessionInstructions()
	if system == "" || !strings.Contains(system, "user's language") {
		t.Fatal("missing channel instructions")
	}
	for _, attached := range []bool{true, false} {
		extra := Workspace{}.context(ch, WorkTurn{ReadOnly: true}, nil, attached, true)
		body := buildTurnPrompt(ch, Topic{Title: "Review"}, self, nil, nil, true, true, true, extra)
		if strings.Contains(body, system) || strings.Contains(body, "managed worktrees") {
			t.Fatal("standing instructions leaked into dynamic context")
		}
		if strings.Contains(body, "[[request:") == attached {
			t.Fatal("wrong tool protocol")
		}
		if strings.IndexFunc(system+body, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0 {
			t.Fatalf("unexpected built-in Chinese text: %s", body)
		}
	}
	req.Member.Persona = "成员偏好"
	req.Channel.Collaboration.Instructions = "频道约定"
	req.Prompt = BuildPrompt(req.Channel, Topic{}, req.Member, []Message{{SenderType: SenderUser, Text: "用户原文"}}, nil, true, false)
	if system != req.SessionInstructions() {
		t.Fatal("dynamic text entered system instructions")
	}
	for _, s := range []string{"成员偏好", "频道约定", "用户原文"} {
		if !strings.Contains(req.Prompt, s) {
			t.Fatal("missing original text", s)
		}
	}
	req.Channel.Kind = ChannelDM
	if req.SessionInstructions() != "" {
		t.Fatal("DM received group injection")
	}
}

func TestEnglishChannelDirectives(t *testing.T) {
	lead := Member{ID: "a", Handle: "lead", Enabled: true}
	peer := Member{ID: "b", Handle: "peer", Enabled: true}
	ch := Channel{Members: []Member{lead, peer}}
	for _, pair := range [][2]string{{"request:@peer verify", "请求:@peer verify"}, {"block:waiting", "阻塞:waiting"}, {"decision:choose", "待决:choose"}, {"complete:done", "完成:done"}, {"lookup:#7", "查阅:#7"}} {
		var a, b WorkTurn
		en, _ := (Workspace{}).interpret(ch, lead, &a, "[["+pair[0]+"]]")
		zh, _ := (Workspace{}).interpret(ch, lead, &b, "[["+pair[1]+"]]")
		if en != zh || a.Stop != b.Stop || len(a.Notes) != len(b.Notes) || len(a.Requests) != len(b.Requests) || strings.Contains(en, "[[") {
			t.Fatalf("%v: %q %q", pair, en, zh)
		}
	}
}
