package acpservice

import (
	"encoding/json"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

// Jobs and subagents reach the daemon only as tool calls and result text. The
// fold must track their lifecycle from that traffic, including the job_id the
// call carries but the result update does not.
func TestActivityFoldsJobsAndAgents(t *testing.T) {
	sess := &Session{timeline: acp.NewTimeline()}
	apply := func(u acp.Update) bool {
		changed := false
		for _, c := range sess.timeline.Apply(u) {
			if e := sess.timeline.Entries[c.Index]; e.Kind == acp.EntryTool && e.Tool != nil {
				changed = foldActivity(sess, u, e.Tool) || changed
			}
		}
		return changed
	}
	call := func(id, title, input string) {
		apply(acp.Update{SessionUpdate: "tool_call", ToolCallID: id, Title: title,
			Status: "in_progress", RawInput: json.RawMessage(input)})
	}
	result := func(id, out string) bool {
		content, _ := json.Marshal([]map[string]any{
			{"type": "content", "content": map[string]any{"type": "text", "text": out}},
		})
		return apply(acp.Update{SessionUpdate: "tool_call_update", ToolCallID: id, Status: "completed", Content: content})
	}

	call("b1", "bash", `{"command":"make test","description":"跑全量测试","run_in_background":true}`)
	if !result("b1", "started background job job-1") {
		t.Fatal("background bash did not register a job")
	}
	if len(sess.jobs) != 1 || sess.jobs[0] != (Activity{ID: "job-1", Label: "跑全量测试", Status: "running"}) {
		t.Fatalf("jobs = %+v", sess.jobs)
	}
	call("o1", "job_output", `{"job_id":"job-1"}`)
	if !result("o1", "old quote: [status: running]\nall pass\n[status: completed]") {
		t.Fatal("job_output did not update the job")
	}
	if sess.jobs[0].Status != "completed" || sess.jobs[0].Label != "跑全量测试" {
		t.Fatalf("job after output = %+v", sess.jobs[0])
	}
	if result("o1", "old quote: [status: running]\nall pass\n[status: completed]") {
		t.Fatal("replaying the same result reported a change")
	}
	call("k1", "job_kill", `{"job_id":"job-2"}`)
	result("k1", "requested cancellation of job job-2")
	if len(sess.jobs) != 2 || sess.jobs[1] != (Activity{ID: "job-2", Status: "stopping"}) {
		t.Fatalf("jobs after kill = %+v", sess.jobs)
	}

	call("s1", "subagent", `{"description":"审查登录改动"}`)
	result("s1", "started subagent reviewer")
	if len(sess.agents) != 1 || sess.agents[0] != (Activity{ID: "reviewer", Label: "审查登录改动", Status: "running"}) {
		t.Fatalf("agents = %+v", sess.agents)
	}
	call("la", "list_agents", "{}")
	result("la", "lead [running] — root agent\nreviewer [inactive] — 审查登录改动")
	if len(sess.agents) != 1 || sess.agents[0].Status != "inactive" {
		t.Fatalf("agents after list = %+v", sess.agents)
	}

	call("jl", "job_list", "{}")
	result("jl", "job-1 [bash] completed — 跑全量测试\njob-2 [bash] killed — make test")
	if len(sess.jobs) != 2 || sess.jobs[1].Status != "killed" {
		t.Fatalf("jobs after list = %+v", sess.jobs)
	}
	result("jl", "(no background jobs)")
	if len(sess.jobs) != 0 {
		t.Fatalf("empty job list left %+v", sess.jobs)
	}
}
