package channels

import (
	"errors"
	"strings"
)

// A more restrictive sharing policy must not resume a provider session that
// already contains the now-hidden context.
type sharingScope struct{ chat, workspace, files bool }

func (c Collaboration) scope() sharingScope {
	return sharingScope{c.DisableSharedChat, c.DisableSharedWorkspace, c.DisableSharedFiles}
}
func (s sharingScope) tighterThan(old sharingScope) bool {
	return s.chat && !old.chat || s.workspace && !old.workspace || s.files && !old.files
}

var errFilesOff = errors.New("shared files are disabled for this channel")
var errChatOff = errors.New("shared chat history is disabled for this channel")
var errWorkspaceOff = errors.New("shared workspace is disabled for this channel")

func (c Collaboration) allowTool(name string) error {
	switch name {
	case "channel_read", "channel_get_message", "channel_get_unread", "channel_sync", "channel_search", "channel_reply":
		if c.DisableSharedChat {
			return errChatOff
		}
	case "image_read":
		if c.DisableSharedChat {
			return errChatOff
		}
		if c.DisableSharedFiles {
			return errFilesOff
		}
	case "change_list", "change_publish", "artifact_list", "artifact_read", "artifact_download", "artifact_diff", "artifact_publish", "verify_request", "verify_report":
		if c.DisableSharedFiles {
			return errFilesOff
		}
	case "workspace_get", "workspace_get_conclusion", "workspace_add_fact", "workspace_add_hypothesis", "workspace_add_evidence", "workspace_invalidate", "task_list":
		if c.DisableSharedWorkspace {
			return errWorkspaceOff
		}
	}
	return nil
}

// Only use on member-facing queries. The owner retains the original timeline.
func (c Collaboration) historyFilter() string {
	var filters string
	if c.DisableSharedWorkspace {
		filters += ` AND (work_json='' OR (coalesce(json_array_length(work_json,'$.Notes'),0)=0 AND coalesce(json_extract(work_json,'$.Action'),'') NOT LIKE 'workspace_%'))`
	}
	if c.DisableSharedFiles {
		filters += ` AND source!='channel_file' AND (work_json='' OR coalesce(json_extract(work_json,'$.Action'),'') NOT IN ('artifact_publish','change_publish','verify_request','verify_report'))`
	}
	return filters
}

func fileAction(action string) bool {
	switch action {
	case "artifact_publish", "change_publish", "verify_request", "verify_report":
		return true
	}
	return false
}

// Sanitize a fresh snapshot before exposing it to an agent. Never use this
// projection for internal dispatch, permission checks or the owner's UI.
func (w Workspace) shared(c Collaboration) Workspace {
	if c.DisableSharedChat {
		w.Goal, w.Latest = "", ""
		w.Prompts = nil
	}
	if c.DisableSharedWorkspace {
		w.Notes = nil
	}
	if c.DisableSharedFiles {
		notes := w.Notes[:0]
		for _, n := range w.Notes {
			if !fileAction(w.Turn(n.Source).Action) {
				notes = append(notes, n)
			}
		}
		w.Notes = notes
	}
	turns := w.Turns[:0]
	for _, r := range w.Turns {
		r.HandoffPlan = ""
		if c.DisableSharedFiles && fileAction(r.Action) {
			continue
		}
		if c.DisableSharedWorkspace && (len(r.Notes) > 0 || strings.HasPrefix(r.Action, "workspace_")) {
			continue
		}
		if c.DisableSharedChat {
			r.Summary, r.Task = "", ""
			r.Requests = nil
		}
		turns = append(turns, r)
	}
	w.Turns = turns
	return w
}
