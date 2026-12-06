package acpservice

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

// Activity is one background job or subagent the session started: an id, a
// human label and a lifecycle status, as the activity bar draws them.
type Activity struct {
	ID     string `json:"id"`
	Label  string `json:"label,omitempty"`
	Status string `json:"status"`
}

// DSH reports job and subagent lifecycles only through tool calls and their
// result text, so the fold reads that text back.
// ponytail: a job that finishes but is never read by job_output/job_list
// stays "running" here; live push would need events the ACP bridge lacks.
var (
	jobStartedRe    = regexp.MustCompile(`(?:started background job|moved to background job) (\S+)`)
	subagentStartRe = regexp.MustCompile(`started subagent (\S+)`)
	statusRe        = regexp.MustCompile(`\[status: ([a-z]+)\]`)
	jobListRe       = regexp.MustCompile(`(?m)^(\S+) \[[^\]]+\] (\S+) — (.*)$`)
	agentListRe     = regexp.MustCompile(`(?m)^(\S+) \[([a-z_]+)\](?: — (.*))?$`)
)

// activityInput is what a tool call's input contributes to the activity
// lists: the human label and, for job tools, the job the call names. The
// result update carries no input, so the call stashes both for it.
type activityInput struct {
	Description string `json:"description"`
	JobID       string `json:"job_id"`
}

// foldActivity tracks background jobs and subagents from tool traffic. The
// caller holds sess.mu. It reports whether the activity lists changed.
func foldActivity(sess *Session, u acp.Update, tool *acp.Tool) bool {
	if len(u.RawInput) > 0 {
		var input activityInput
		if json.Unmarshal(u.RawInput, &input) == nil && (input.Description != "" || input.JobID != "") {
			if sess.activityInputs == nil {
				sess.activityInputs = map[string]activityInput{}
			}
			sess.activityInputs[u.ToolCallID] = input
		}
	}
	if (u.Status != "completed" && u.Status != "failed") || tool.Output == "" {
		return false
	}
	out := tool.Output
	in := sess.activityInputs[u.ToolCallID]
	delete(sess.activityInputs, u.ToolCallID)
	label := in.Description
	changed := false
	switch tool.Title {
	case "bash", "terminal_send":
		if m := jobStartedRe.FindStringSubmatch(out); m != nil {
			if label == "" {
				label = firstLine(tool.Command)
			}
			changed = upsertActivity(&sess.jobs, &sess.jobIx, Activity{ID: m[1], Label: label, Status: "running"})
		}
	case "job_output":
		if in.JobID != "" {
			if status := lastStatus(out); status != "" {
				changed = upsertActivity(&sess.jobs, &sess.jobIx, Activity{ID: in.JobID, Status: status})
			}
		}
	case "job_list":
		if strings.Contains(out, "(no background jobs)") {
			if len(sess.jobs) > 0 {
				sess.jobs, sess.jobIx = nil, nil
				changed = true
			}
		} else {
			for _, m := range jobListRe.FindAllStringSubmatch(out, -1) {
				changed = upsertActivity(&sess.jobs, &sess.jobIx, Activity{ID: m[1], Label: m[3], Status: m[2]}) || changed
			}
		}
	case "job_kill":
		if in.JobID != "" {
			status := "stopping"
			if strings.Contains(out, "had already finished") {
				status = lastStatus(out)
			}
			if status != "" {
				changed = upsertActivity(&sess.jobs, &sess.jobIx, Activity{ID: in.JobID, Status: status})
			}
		}
	case "subagent", "subagent_fork":
		if m := subagentStartRe.FindStringSubmatch(out); m != nil {
			changed = upsertActivity(&sess.agents, &sess.agentIx, Activity{ID: m[1], Label: label, Status: "running"})
		}
	case "list_agents":
		for _, m := range agentListRe.FindAllStringSubmatch(out, -1) {
			if m[3] == "root agent" {
				continue
			}
			changed = upsertActivity(&sess.agents, &sess.agentIx, Activity{ID: m[1], Label: m[3], Status: m[2]}) || changed
		}
	}
	return changed
}

// upsertActivity merges one activity into a list, keeping the older label
// when the update carries none. It reports whether anything changed.
func upsertActivity(list *[]Activity, ix *map[string]int, a Activity) bool {
	if *ix == nil {
		*ix = map[string]int{}
	}
	if i, ok := (*ix)[a.ID]; ok {
		old := (*list)[i]
		if a.Label == "" {
			a.Label = old.Label
		}
		if old == a {
			return false
		}
		(*list)[i] = a
		return true
	}
	(*ix)[a.ID] = len(*list)
	*list = append(*list, a)
	return true
}

// lastStatus reads the trailing "[status: …]" line a job tool appends; the
// body above it may quote older status lines, so take the last match.
func lastStatus(out string) string {
	m := statusRe.FindAllStringSubmatch(out, -1)
	if len(m) == 0 {
		return ""
	}
	return m[len(m)-1][1]
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
