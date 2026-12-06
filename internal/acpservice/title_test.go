package acpservice

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// DSH never sends session_info_update, so the daemon must name the session
// after its first user message; an agent-reported title still wins.
func TestTitleSeedsFromFirstUserMessage(t *testing.T) {
	var titles []string
	s := New(func(kind string, payload any) {
		if kind == protocol.EventAgentStatus {
			titles = append(titles, payload.(StatusEvent).Title)
		}
	})
	sess := &Session{id: "s1", title: "DeepSeek · 10856733", timeline: acp.NewTimeline(), replaying: true}
	chunk := func(text string) acp.Update {
		content, _ := json.Marshal(map[string]any{"type": "text", "text": text})
		return acp.Update{SessionUpdate: "user_message_chunk", Content: content}
	}
	s.onUpdate(sess, chunk("你好\n第二行"))
	if sess.title != "你好" {
		t.Fatalf("title = %q, want the first user message's first line", sess.title)
	}
	if len(titles) == 0 || titles[len(titles)-1] != "你好" {
		t.Fatalf("status titles = %v", titles)
	}
	// A later user message must not rename the session.
	s.onUpdate(sess, chunk("another question"))
	if sess.title != "你好" {
		t.Fatalf("title = %q after second message", sess.title)
	}
	// The agent's own title wins over the seeded one.
	s.onUpdate(sess, acp.Update{SessionUpdate: "session_info_update", Title: "agent title"})
	if sess.title != "agent title" {
		t.Fatalf("title = %q, want the agent's own", sess.title)
	}
	sess.replaying = false
	s.onUpdate(sess, chunk("live echo"))
	if sess.title != "agent title" {
		t.Fatalf("title = %q after agent title", sess.title)
	}
	// Long first lines are capped on runes, not bytes.
	sess2 := &Session{title: "fallback", timeline: acp.NewTimeline()}
	long := strings.Repeat("汉", 60)
	if !sess2.seedTitle(long) || sess2.title != strings.Repeat("汉", 48)+"…" {
		t.Fatalf("long title = %q", sess2.title)
	}
}
