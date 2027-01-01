package channels

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPromptDeduplicatesOnlyExactDispatch(t *testing.T) {
	ch := Channel{Name: "team"}
	task := strings.Repeat("必须保留 EXACT-42 参数；\n执行前校验依赖。", 32)
	root := Message{ID: 1, SenderType: SenderUser, Text: "根用户原话，不可替换。"}
	r := WorkTurn{Root: 1, Trigger: 2, Author: "开发", Member: "dev", Task: task, ReadOnly: true}
	self := Member{ID: "dev", DisplayName: "开发", Enabled: true}
	ch.Members = []Member{self, {ID: "peer", DisplayName: "同伴", Enabled: true}}
	for _, cold := range []bool{false, true} {
		for _, mcp := range []bool{false, true} {
			msg := Message{ID: 2, SenderType: SenderMember, Text: "开发 · " + task}
			delta := []Message{root, msg}
			w := Workspace{}
			prompt := buildTurnPrompt(ch, Topic{Title: "任务"}, self, delta, nil, cold, false, cold, w.context(ch, r, delta, mcp, cold))
			if strings.Count(prompt, task) != 1 || !strings.Contains(prompt, root.Text) || !strings.Contains(prompt, "See full task in #2") || !strings.Contains(prompt, "Read-only investigation") {
				t.Fatal("exact dispatch was duplicated or requirements lost")
			}
		}
	}
	// A near match, a different target, and a missing message must retain
	// the structured task: a single number, newline or target can be material.
	for _, msg := range []Message{
		{ID: 2, SenderType: SenderMember, Text: "开发 · " + strings.Replace(task, "EXACT-42", "EXACT-43", 1)},
		{ID: 2, SenderType: SenderMember, Text: "同伴 · " + task},
		{ID: 3, SenderType: SenderMember, Text: task},
		{ID: 2, SenderType: SenderUser, Text: task},
	} {
		if got := (Workspace{}).context(ch, r, []Message{root, msg}, true, false); !strings.Contains(got, task) {
			t.Fatal("non-identical task was dropped")
		}
	}
}

func TestLongRelayReportRequiresRecoverableWarmAssignment(t *testing.T) {
	body := strings.Repeat("multilingual 证据和命令；", 400)
	task := "完整任务：检查结果、保留用户授权并返回验证结论"
	root := Message{ID: 1, SenderType: SenderUser, Text: strings.Repeat("完整用户原话", 500), Status: MessageDone}
	msg := Message{ID: 2, SenderType: SenderMember, Text: body, Status: MessageDone}
	r := WorkTurn{Root: 1, Trigger: 2, Member: "dev", Author: "开发", Task: task}
	parent := WorkTurn{ID: 2, Root: 1, Status: MessageDone, Requests: []Request{{Member: "dev", Text: task}}}
	w := Workspace{Turns: []WorkTurn{parent}}
	shorter := shortenRelayReport(w, r, msg, true)
	if utf8.RuneCountInString(shorter.Text) >= utf8.RuneCountInString(msg.Text) || !strings.Contains(shorter.Text, "channel_messages(mode=get,id=2)") {
		t.Fatal("recoverable report was not shortened")
	}
	if got := shortenRelayReport(w, r, root, true); got.Text != root.Text {
		t.Fatal("root user message shortened")
	}
	if got := shortenRelayReport(w, r, msg, false); got.Text != msg.Text {
		t.Fatal("cold or missing MCP shortened report")
	}
	for _, unsafe := range []WorkTurn{
		{ID: 2, Status: MessageDone},
		{ID: 2, Status: MessageDone, Requests: []Request{{Member: "other", Text: task}}},
		{ID: 2, Status: MessageDone, Requests: parent.Requests, Notes: []Note{{Kind: "待决", Text: "需批准"}}},
		{ID: 2, Status: MessageDone, Requests: parent.Requests, PatchID: 5},
		{ID: 2, Status: MessageDone, Requests: parent.Requests, Action: "member_assign"},
	} {
		if got := shortenRelayReport(Workspace{Turns: []WorkTurn{unsafe}}, r, msg, true); got.Text != msg.Text {
			t.Fatal("unsafe report shortened")
		}
	}
	ch := Channel{Name: "team"}
	self := Member{ID: "dev", DisplayName: "开发", Enabled: true}
	delta := []Message{root, shorter}
	prompt := buildTurnPrompt(ch, Topic{}, self, delta, nil, false, false, false, w.context(ch, r, delta, true, false))
	if !strings.Contains(prompt, root.Text) || !strings.Contains(prompt, task) {
		t.Fatal("user root or full assigned task lost")
	}
	t.Logf("report before_chars=%d after_chars=%d", utf8.RuneCountInString(msg.Text), utf8.RuneCountInString(shorter.Text))
}

func TestDispatchPromptSavings(t *testing.T) {
	ch := Channel{Name: "test"}
	self := Member{ID: "dev", DisplayName: "开发", Enabled: true}
	task := strings.Repeat("任", 517)
	msg := Message{ID: 2, SenderType: SenderMember, Text: fmt.Sprintf("%s · %s", self.Label(), task)}
	r := WorkTurn{Root: 1, Trigger: 2, Member: self.ID, Author: self.Label(), Task: task}
	delta := []Message{{ID: 1, SenderType: SenderUser, Text: strings.Repeat("测", 20)}, msg}
	w := Workspace{}
	after := buildTurnPrompt(ch, Topic{}, self, delta, nil, false, false, false, w.context(ch, r, delta, true, false))
	before := strings.Replace(after, "See full task in #2", task, 1)
	t.Logf("dispatch before_chars=%d after_chars=%d saved=%d", utf8.RuneCountInString(before), utf8.RuneCountInString(after), utf8.RuneCountInString(before)-utf8.RuneCountInString(after))
	if utf8.RuneCountInString(before)-utf8.RuneCountInString(after) < 490 {
		t.Fatal("dispatch savings too small")
	}
}
