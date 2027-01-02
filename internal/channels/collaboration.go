package channels

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

func (c Collaboration) protocol(mcpAttached bool) string {
	var b strings.Builder
	b.WriteString("\n[Topic Protocol]\nOnly perform user-authorized work.\n")
	if mcpAttached {
		b.WriteString("Prefer codebay-channel MCP tools: ")
		var tools []string
		if c.SharedChatEnabled() {
			tools = append(tools, "channel_messages/channel_search")
		}
		if c.SharedWorkspaceEnabled() {
			tools = append(tools, "workspace_get")
		}
		if c.SharedFilesEnabled() {
			tools = append(tools, "artifact_publish/artifact_read")
		}
		tools = append(tools, "member_list", "task_report", "cron_manage")
		if c.Mode != "direct" {
			tools = append(tools, "member_dispatch")
		}
		b.WriteString(strings.Join(tools, ", ") + ".\n")
		if c.Mode != "direct" && c.SharedFilesEnabled() {
			b.WriteString("Use member_dispatch(mode=verify, id=patchID) for patch review and task_report(id=assignmentMessageID, status=pass/fail/blocked) for the verdict.\n")
		}
	} else {
		b.WriteString("MCP unavailable. Put text directives on separate lines:\n")
		if c.SharedChatEnabled() {
			b.WriteString("[[lookup:#id]] / [[lookup:keyword]]\n")
		}
		if c.Mode != "direct" {
			b.WriteString("[[request:@handle task]] / [[request:role:type task]]\n")
		}
		b.WriteString("[[block:reason]] / [[decision:question]] / [[complete:result]]\n")
	}
	if c.DecisionPauseEnabled() {
		b.WriteString("Blockers and pending decisions pause automatic handoffs.\n")
	} else {
		b.WriteString("Continue independent work without assuming user approval.\n")
	}
	if c.DuplicateDetectEnabled() {
		b.WriteString("Avoid duplicate assignments and reports.\n")
	}
	if c.IncrementalReportEnabled() {
		b.WriteString("Report results and new changes only.\n")
	} else {
		b.WriteString("Give a complete report when needed.\n")
	}
	return b.String()
}

func brief(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return s
}
func sameWork(a, b string) bool {
	norm := func(s string) string {
		return strings.Map(func(c rune) rune {
			if unicode.IsSpace(c) || strings.ContainsRune("，。、！？：；,!?;：", c) {
				return -1
			}
			return unicode.ToLower(c)
		}, s)
	}
	return norm(a) == norm(b)
}

func topicResolved(ch Channel, id string) bool {
	top, ok := ch.TopicByID(id)
	return ok && top.Status == TopicResolved
}

var messageCitation = regexp.MustCompile(`#[0-9]+`)
var legacyAsk = regexp.MustCompile(`(?:^|[，。；\s])(?:请\s*@[^\s，。]+\s+|@[^\s，。]+\s+(?:请|用户补充：|接力执行))`)
var writeTask = regexp.MustCompile(`修改|修复|编译|提交|改动|改代码|落地|实现|部署|上线|开改|改完`)

func (w Workspace) stopped(root int64) bool {
	for _, r := range w.Turns {
		if r.Root == root && r.Status == MessageDone && (r.Stop == "待决" || r.Stop == "阻塞" || r.Stop == "暂停") {
			return true
		}
	}
	return false
}

// dispatchTaskInDelta only recognizes the exact wire format emitted by
// structured dispatch. Never normalize task text: case, punctuation, numbers,
// line breaks and code may carry requirements.
func dispatchTaskInDelta(r WorkTurn, delta []Message) bool {
	task := strings.TrimSpace(r.Task)
	if task == "" || r.Trigger <= 0 {
		return false
	}
	for _, msg := range delta {
		if msg.ID != r.Trigger || msg.SenderType != SenderMember {
			continue
		}
		text := strings.TrimSpace(msg.Text)
		return text == task || (r.Author != "" && text == r.Author+" · "+task)
	}
	return false
}

// shortenRelayReport limits only the narrative attached to an explicit
// assignment. The root user request and full structured assignment remain
// authoritative; reports without a separately recoverable assignment stay
// inline. A changed/new session cannot assume the channel MCP is attached.
func shortenRelayReport(w Workspace, r WorkTurn, msg Message, canRead bool) Message {
	if !canRead || msg.ID == r.Root || msg.ID != r.Trigger || msg.SenderType != SenderMember || msg.Status != MessageDone || len(msg.Images) > 0 || utf8.RuneCountInString(msg.Text) <= 2400 {
		return msg
	}
	parent := w.Turn(msg.ID)
	if parent.Status != MessageDone || parent.Action != "" || parent.Verdict != "" || parent.Stop != "" || len(parent.Notes) > 0 || parent.PatchID != 0 || parent.Reference != 0 || parent.RepeatOf != 0 {
		return msg
	}
	assigned := false
	for _, request := range parent.Requests {
		if request.Member == r.Member && request.Text == r.Task && strings.TrimSpace(request.Text) != "" {
			assigned = true
			break
		}
	}
	if !assigned || dispatchTaskInDelta(r, []Message{msg}) {
		return msg
	}
	// Keep a deterministic excerpt rather than inventing a summary; the full
	// original remains in the topic and is available even after acknowledgement.
	msg.Text = handoffExcerpt(msg.Text, 1200) + fmt.Sprintf("\n[Upstream excerpt. Read channel_messages(mode=get,id=%d) before acting on omitted constraints, decisions, evidence, commands, parameters or files. The full assignment and user request remain authoritative.]", msg.ID)
	return msg
}

func (w Workspace) context(ch Channel, r WorkTurn, delta []Message, mcpAttached, includeProtocol bool) string {
	included := map[int64]bool{}
	for _, msg := range delta {
		included[msg.ID] = true
	}
	task := r.Task
	if r.Trigger == r.Root {
		task = "Follow the user request below"
	} else if query, ok := strings.CutPrefix(task, "查阅 "); ok && r.Hop > 0 && r.Member == w.Turn(r.Trigger).Member {
		task = "Look up " + query
	} else if utf8.RuneCountInString(task) > 180 && dispatchTaskInDelta(r, delta) {
		// Structured dispatch publications contain the full task after the
		// target label. Refer to that exact copy instead of appending it twice.
		task = fmt.Sprintf("See full task in #%d", r.Trigger)
	}
	var b strings.Builder
	if includeProtocol {
		b.WriteString(ch.Collaboration.protocol(mcpAttached))
	}
	fmt.Fprintf(&b, "\n[Workspace] User request #%d, trigger #%d, assignment: %s\n", r.Root, r.Trigger, task)
	if ch.Collaboration.SharedChatEnabled() && !included[w.GoalID] && w.GoalID > 0 {
		fmt.Fprintf(&b, "Original goal #%d (later user instructions take priority) %s\n", w.GoalID, brief(w.Goal, 1000))
	}
	if r.ReadOnly {
		b.WriteString("Read-only investigation. Do not make or delegate changes.\n")
	}
	if ch.Collaboration.SharedWorkspaceEnabled() {
		for i, left := len(w.Notes)-1, 4; i >= 0 && left > 0; i-- {
			n := w.Notes[i]
			if (n.Kind == "阻塞" || n.Kind == "待决") && !included[n.Source] && w.Turn(n.Source).Root == r.Root {
				label := "Blocked"
				if n.Kind == "待决" {
					label = "Decision needed"
				}
				fmt.Fprintf(&b, "%s #%d %s\n", label, n.Source, brief(n.Text, 180))
				left--
			}
		}
	}
	if !ch.Collaboration.SharedChatEnabled() || !ch.Collaboration.SharedWorkspaceEnabled() {
		return b.String()
	}
	for _, turn := range w.Turns[max(0, len(w.Turns)-10):] {
		if turn.Status == MessageStreaming || turn.Root == r.Root && !included[turn.ID] {
			fmt.Fprintf(&b, "#%d %s %s %s %s\n", turn.ID, turn.Author, turn.Status, brief(turn.Task, 100), brief(turn.Summary, 120))
		}
	}
	return b.String()
}

func (r *WorkTurn) addRequest(m Member, text string) {
	for i, p := range r.Requests {
		if p.Member == m.ID {
			if !sameWork(p.Text, text) {
				r.Requests[i].Text += "；" + text
			}
			return
		}
	}
	r.Requests = append(r.Requests, Request{m.ID, text})
}

// Reference only byte-identical reports within one user request. Leave
// fenced blocks intact and never normalize case, numbers or code in evidence.
func (w Workspace) compactReport(r *WorkTurn, body string) string {
	if r.Root == 0 || utf8.RuneCountInString(body) < 80 {
		return body
	}
	known := map[string]int64{}
	for _, prev := range w.Turns {
		if prev.Root != r.Root || prev.Status != MessageDone {
			continue
		}
		for _, hash := range prev.Paragraphs {
			known[hash] = prev.ID
		}
	}
	hash := func(v string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(v))) }
	full := hash(body)
	if id := known[full]; id != 0 {
		r.RepeatOf = id
		return fmt.Sprintf("同 #%d", id)
	}
	r.Paragraphs = []string{full}
	if strings.Contains(body, "```") || strings.Contains(body, "~~~") {
		return body
	}
	parts := strings.Split(body, "\n\n")
	for i, part := range parts {
		if utf8.RuneCountInString(part) < 80 || strings.Contains(part, "[[") || strings.HasPrefix(part, "    ") {
			continue
		}
		key := hash(part)
		if id := known[key]; id != 0 {
			parts[i] = fmt.Sprintf("同 #%d", id)
		} else if key != full {
			r.Paragraphs = append(r.Paragraphs, key)
		}
	}
	return strings.Join(parts, "\n\n")
}

// splitDirectiveTokens splits a trimmed line composed exclusively of one or
// more [[...]] tokens (separated by whitespace) into their inner contents.
func splitDirectiveTokens(s string) ([]string, bool) {
	if !strings.HasPrefix(s, "[[") || !strings.HasSuffix(s, "]]") {
		return nil, false
	}
	var tokens []string
	rest := s
	for rest != "" {
		if !strings.HasPrefix(rest, "[[") {
			return nil, false
		}
		end := strings.Index(rest[2:], "]]")
		if end < 0 {
			return nil, false
		}
		tokens = append(tokens, rest[2:2+end])
		rest = strings.TrimSpace(rest[2+end+2:])
	}
	return tokens, len(tokens) > 0
}

// Only standalone directives outside code and quotes can update shared state.
func (w Workspace) interpret(ch Channel, self Member, r *WorkTurn, body string) (string, []Member) {
	if ch.Collaboration.IncrementalReportEnabled() && ch.Collaboration.DuplicateDetectEnabled() && ch.Collaboration.SharedChatEnabled() {
		body = w.compactReport(r, body)
		if r.RepeatOf != 0 {
			r.Skipped = "重复"
			r.Summary = body
			w.requestReview(ch, self, r)
			return body, w.allowRequests(ch, r)
		}
	}
	var lines []string
	explicit, fenced := false, false
	trimmedBody := strings.TrimSpace(body)
	for _, line := range strings.Split(body, "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") {
			fenced = !fenced
		}
		if fenced {
			lines = append(lines, line)
			continue
		}
		tokens, ok := splitDirectiveTokens(s)
		if !ok {
			lines = append(lines, line)
			continue
		}
		var rewritten []string
		matchedAny := false
		for _, tok := range tokens {
			kind, value, hasSep := strings.Cut(tok, ":")
			if !hasSep {
				kind, value, hasSep = strings.Cut(tok, "：")
			}
			kind = strings.TrimSpace(kind)
			value = strings.TrimSpace(value)
			if !hasSep || value == "" {
				rewritten = append(rewritten, "[["+tok+"]]")
				continue
			}
			// Keep persisted workspace events and legacy directives compatible.
			switch kind {
			case "request":
				kind = "请求"
			case "notify":
				kind = "通知"
			case "lookup":
				kind = "查阅"
			case "block":
				kind = "阻塞"
			case "decision":
				kind = "待决"
			case "complete":
				kind = "完成"
			}
			switch kind {
			case "请求", "通知":
				explicit = true
				matchedAny = true
				if kind == "请求" {
					name, task, has := ch.splitRequest(value)
					if has && strings.HasPrefix(name, "role:") && strings.TrimSpace(task) != "" {
						if m, ok := ch.RouteDuty(RoleKind(strings.TrimPrefix(name, "role:"))); ok && m.ID != self.ID {
							r.addRequest(m, strings.TrimSpace(task))
						} else {
							r.Skipped = "成员不可用"
						}
					} else if has && strings.HasPrefix(name, "@") && strings.TrimSpace(task) != "" {
						members := ExtractMentions(name, ch.Members, self.Handle)
						if len(members) == 1 {
							r.addRequest(members[0], strings.TrimSpace(task))
						} else {
							r.Skipped = "成员不可用"
						}
					}
				}
				rewritten = append(rewritten, kind+" · "+value)
			case "查阅":
				if !ch.Collaboration.SharedChatEnabled() {
					explicit = true
					matchedAny = true
					rewritten = append(rewritten, "频道已关闭历史查阅")
					continue
				}
				if !strings.HasSuffix(trimmedBody, "[["+tok+"]]") {
					rewritten = append(rewritten, "[["+tok+"]]")
					continue
				}
				explicit = true
				matchedAny = true
				r.addRequest(self, "查阅 "+value)
				rewritten = append(rewritten, kind+" · "+value)
			case "完成", "阻塞", "待决":
				explicit = true
				matchedAny = true
				if ((kind == "待决" || kind == "阻塞") && ch.Collaboration.DecisionPauseEnabled()) || (kind == "完成" && r.Stop == "") {
					r.Stop = kind
				}
				if kind == "完成" {
					r.Summary = brief(value, 160)
					rewritten = append(rewritten, value)
					continue
				}
				if !ch.Collaboration.SharedWorkspaceEnabled() {
					rewritten = append(rewritten, kind+" · "+value)
					continue
				}
				duplicate := int64(0)
				for _, p := range w.Notes {
					if ch.Collaboration.DuplicateDetectEnabled() && p.Kind == kind && (p.Text == value || kind == "待决" && sameWork(p.Text, value)) {
						duplicate = p.Source
						break
					}
				}
				if duplicate != 0 {
					rewritten = append(rewritten, fmt.Sprintf("同 #%d（%s）", duplicate, kind))
					continue
				}
				r.Notes = append(r.Notes, Note{kind, value, r.ID})
				rewritten = append(rewritten, kind+" · "+value)
			default:
				rewritten = append(rewritten, "[["+tok+"]]")
			}
		}
		if matchedAny {
			lines = append(lines, rewritten...)
		} else {
			lines = append(lines, line)
		}
	}
	clean := stripCodeSegments(body)
	if ch.Collaboration.EnableLegacyMentionRelay && !explicit && r.Stop == "" {
		for _, line := range strings.Split(clean, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), ">") {
				continue
			}
			for _, loc := range legacyAsk.FindAllStringIndex(line, -1) {
				name := line[loc[0]:loc[1]]
				if members := ExtractMentions(name, ch.Members, self.Handle); len(members) == 1 {
					task := strings.TrimSpace(line[loc[0]:])
					if at := strings.Index(task, "@"); at >= 0 {
						if _, rest, ok := strings.Cut(task[at:], " "); ok {
							task = strings.TrimSpace(strings.TrimPrefix(rest, "请"))
						}
					}
					r.addRequest(members[0], task)
				}
			}
		}
	}
	if r.Summary == "" {
		r.Summary = brief(strings.Join(lines, " "), 160)
	}
	w.requestReview(ch, self, r)
	return strings.Join(lines, "\n"), w.allowRequests(ch, r)
}

func (w Workspace) allowRequests(ch Channel, r *WorkTurn) []Member {
	w.Mode = ch.RelayMode(w.Mode)
	if len(r.Requests) > 0 && r.Stop == "" {
		switch {
		case ch.Collaboration.DecisionPauseEnabled() && w.stopped(r.Root):
			r.Stop = "暂停"
		case w.Mode == "direct" || w.Mode == "once" && r.Hop >= 1:
			r.Stop = "策略"
		case r.Hop >= ch.EffectiveMaxAutoHops():
			r.Stop = "上限"
		}
	}
	var targets []Member
	requests := r.Requests
	r.Requests = nil
	if r.Stop == "" {
		for _, req := range requests {
			if r.ReadOnly && writeTask.MatchString(req.Text) && !strings.HasPrefix(req.Text, "查阅 ") {
				r.Skipped = "只读"
				continue
			}
			if ch.Collaboration.DuplicateDetectEnabled() {
				exists := false
				for _, prev := range w.Turns {
					if prev.Root != r.Root {
						continue
					}
					for _, old := range prev.Requests {
						if old.Member == req.Member && sameWork(old.Text, req.Text) {
							exists = true
						}
					}
				}
				if exists {
					r.Skipped = "重复"
					continue
				}
			}
			if m, ok := ch.MemberByID(req.Member); ok && m.Enabled {
				targets = append(targets, m)
				r.Requests = append(r.Requests, req)
			} else {
				r.Skipped = "成员不可用"
			}
		}
	}
	return targets
}

// Only a direct reply to an opted-in assignment can schedule acceptance.
func (w Workspace) requestReview(ch Channel, self Member, r *WorkTurn) {
	if r.Stop != "" || r.Trigger == 0 || ch.IsDM() || w.Mode == "direct" {
		return
	}
	assignment := w.Turn(r.Trigger)
	if assignment.DispatchMode != "assign_review" || assignment.Action != "member_assign" || assignment.Root != r.Root || assignment.Member == self.ID || w.assignmentOwner(assignment) != self.ID {
		return
	}
	owner, ok := ch.MemberByID(assignment.Member)
	if !ok || !owner.Enabled {
		return
	}
	for _, req := range r.Requests {
		if req.Member == owner.ID {
			return
		}
	}
	for _, turn := range w.Turns {
		if turn.Group == r.Group && r.Group != "" && turn.Member == self.ID {
			for _, req := range turn.Requests {
				if req.Member == owner.ID {
					return
				}
			}
		}
	}
	if ch.IsCoordinator(owner) {
		r.addRequest(owner, fmt.Sprintf("Summarize confirmed progress from assignment #%d and reply #%d. Report open issues; delegate any further work, do not execute verification yourself.", assignment.ID, r.ID))
	} else {
		r.addRequest(owner, fmt.Sprintf("Review assignment #%d and reply #%d independently. Verify results and report unfinished work.", assignment.ID, r.ID))
	}
}
