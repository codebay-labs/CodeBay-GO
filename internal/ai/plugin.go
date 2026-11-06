package ai

import "strings"

// PluginEvidence is what this machine said about a command before the model is
// asked to describe it as a plugin: the model cannot run anything itself.
type PluginEvidence struct {
	// Command is the name the user typed.
	Command string
	// Path is the resolved absolute executable, empty when it is not installed.
	Path string
	// Help is the head of the command's own --help, which names its flags.
	Help string
	// SessionCandidates are directories or databases that look like a session
	// store: the plugin has to point at one of them.
	SessionCandidates []string
}

// Lines renders the evidence as labelled facts a model can quote back.
func (e PluginEvidence) Lines() []string {
	if e.Command == "" && e.Path == "" && e.Help == "" && len(e.SessionCandidates) == 0 {
		return nil
	}
	var lines []string
	if e.Command != "" {
		lines = append(lines, "Command the user named: "+e.Command)
	}
	if e.Path != "" {
		lines = append(lines, "Resolved executable: "+e.Path)
	} else {
		lines = append(lines, "Resolved executable: NOT INSTALLED on this machine")
	}
	if len(e.SessionCandidates) > 0 {
		lines = append(lines, "Existing session stores on this machine:")
		for _, candidate := range e.SessionCandidates {
			lines = append(lines, "  - "+candidate)
		}
	} else {
		lines = append(lines, "Existing session stores on this machine: none found")
	}
	if e.Help != "" {
		lines = append(lines, "", "The command's own --help:", e.Help)
	}
	return lines
}

// IsEmpty reports whether there is nothing to say.
func (e PluginEvidence) IsEmpty() bool { return len(e.Lines()) == 0 }

// PluginAuthorMessageWithEvidence is the user half of a plugin request with what
// the machine reported: the evidence comes first, so the model reads facts
// before the format it has to fill in.
func PluginAuthorMessageWithEvidence(request, language string, projectContext Context, evidence PluginEvidence) string {
	var lines []string
	if facts := projectContext.Lines(); len(facts) > 0 {
		lines = append(lines, facts...)
		lines = append(lines, "")
	}
	if facts := evidence.Lines(); len(facts) > 0 {
		lines = append(lines, "What this machine reported:", "")
		lines = append(lines, facts...)
		lines = append(lines, "", "Use only these facts. If a session store is not listed, do not invent one.", "")
	}
	if language != "" {
		lines = append(lines, "Write the reply in: "+language, "")
	}
	return strings.Join(append(lines, "The plugin to write:", request), "\n")
}
