package contextengine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// foldUnit is one completed tool result that may be replaced with a summary.
// Apply mutates the decoded request tree in place when invoked.
type foldUnit struct {
	Key      string
	Batch    int
	Pos      int
	Text     string
	Tokens   int
	Apply    func(summary string)
	Reason   string // why the unit is protected; empty while foldable
	Foldable bool
	Dialogue bool
}

type foldBatch struct {
	ID       int
	Signed   bool // parallel calls carry provider signatures; fold whole batch only
	Order    int
	Expected int
	Units    []*foldUnit
	Complete bool
	AllText  bool
	CallIDs  []string // call ids in assistant declaration order
	Next     int      // next expected result index in CallIDs
}

type parsedRequest struct {
	Protocol   string
	Model      string
	Main       bool
	CanRewrite bool
	Reason     string
	Raw        []byte
	Root       map[string]json.RawMessage
	Units      []*foldUnit
	Batches    []*foldBatch
	System     string
	FirstUser  string
	Query      string

	sources   map[string]string
	taskIndex int
	changed   bool
	write     func() []byte
}

func newParsedRequest(raw []byte, protocol string) (*parsedRequest, error) {
	p := &parsedRequest{Protocol: protocol, Raw: raw, CanRewrite: true}
	if err := json.Unmarshal(raw, &p.Root); err != nil {
		return nil, err
	}
	return p, nil
}

// finalize applies replacement summaries to the decoded tree. It returns the
// original bytes and false when nothing changed.
func (p *parsedRequest) finalize(apply map[string]string) ([]byte, bool) {
	if p == nil || !p.CanRewrite {
		return nil, false
	}
	for _, u := range p.Units {
		if u.Apply == nil || !u.Foldable {
			continue
		}
		if replacement, ok := apply[u.Key]; ok {
			u.Apply(replacement)
			p.changed = true
		}
	}
	if !p.changed || p.write == nil {
		return p.Raw, false
	}
	return p.write(), true
}

func marshalJSON(v any) json.RawMessage {
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return json.RawMessage(strings.TrimRight(buf.String(), "\n"))
}

func rawString(m map[string]json.RawMessage, key string) string {
	raw, ok := m[key]
	if !ok {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// parseRequest extracts foldable tool outputs from a supported request body.
// Unsupported protocols or request shapes return CanRewrite=false and the
// caller forwards the original bytes untouched.
func parseRequest(raw []byte, protocol, pathHint, modelHint string) (*parsedRequest, error) {
	switch protocol {
	case "anthropic":
		return parseAnthropic(raw)
	case "openai":
		if strings.Contains(pathHint, "/responses") {
			return parseResponses(raw, modelHint)
		}
		return parseChatCompletions(raw, modelHint)
	case "google":
		return parseGoogle(raw, pathHint, modelHint)
	default:
		p, err := newParsedRequest(raw, protocol)
		if err != nil {
			return nil, err
		}
		p.CanRewrite = false
		p.Reason = "unsupported protocol"
		return p, nil
	}
}

func extractModel(root map[string]json.RawMessage, hint string) string {
	if m := rawString(root, "model"); m != "" {
		return m
	}
	return hint
}

func classifyMain(model string) bool {
	lower := strings.ToLower(model)
	if strings.Contains(lower, "worker") {
		return false
	}
	return true
}

func finishBatches(p *parsedRequest) {
	sort.SliceStable(p.Units, func(i, j int) bool { return p.Units[i].Pos < p.Units[j].Pos })
	keyCount := map[string]int{}
	for _, u := range p.Units {
		if u.Key != "" {
			keyCount[u.Key]++
		}
	}
	for _, u := range p.Units {
		if u.Key != "" && keyCount[u.Key] > 1 {
			u.Foldable = false
			if u.Reason == "" {
				u.Reason = "duplicate call id"
			}
		}
	}
	for _, b := range p.Batches {
		if len(b.Units) != b.Expected {
			b.Complete = false
		}
		if !b.Complete {
			for _, u := range b.Units {
				if u.Reason == "" {
					u.Reason = "incomplete tool batch"
				}
				u.Foldable = false
			}
			continue
		}
		if !b.AllText {
			for _, u := range b.Units {
				if u.Reason == "" {
					u.Reason = "media or unknown content"
				}
				u.Foldable = false
			}
			continue
		}
		for _, u := range b.Units {
			if u.Reason == "" && (u.Apply == nil || strings.TrimSpace(u.Text) == "") {
				u.Reason = "empty or unsupported content"
				u.Foldable = false
			}
		}
	}
	for _, u := range p.Units {
		if u.Foldable && strings.Contains(u.Text, "[context-engine]") {
			u.Foldable = false
			if u.Reason == "" {
				u.Reason = "already compressed"
			}
		}
	}
	// Keep the most recent two tool batches untouched so the model always sees
	// the freshest tool results verbatim.
	ordered := make([]*foldBatch, 0, len(p.Batches))
	for _, b := range p.Batches {
		if b != nil && len(b.Units) > 0 {
			ordered = append(ordered, b)
		}
	}
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Order < ordered[j].Order })
	protectFrom := len(ordered) - 2
	if protectFrom < 0 {
		protectFrom = 0
	}
	for i := protectFrom; i < len(ordered); i++ {
		b := ordered[i]
		for _, u := range b.Units {
			if u.Reason == "" {
				u.Reason = "recent"
			}
			u.Foldable = false
		}
	}
}

// ---------- Anthropic Messages ----------

type anthMessage struct {
	raw    map[string]json.RawMessage
	blocks []json.RawMessage
	mod    bool
}

func parseAnthropic(raw []byte) (*parsedRequest, error) {
	p, err := newParsedRequest(raw, "anthropic")
	if err != nil {
		return nil, err
	}
	p.Model = extractModel(p.Root, "")
	p.Main = classifyMain(p.Model)
	if !p.Main {
		// Auxiliary model requests are metered but never rewritten. Avoid
		// recursively decoding their history under the route plan lock.
		return p, nil
	}
	var msgsRaw []json.RawMessage
	if err := json.Unmarshal(p.Root["messages"], &msgsRaw); err != nil || len(msgsRaw) == 0 {
		p.CanRewrite = false
		p.Reason = "no messages"
		return p, nil
	}
	p.System = anthropicSystem(p.Root)
	msgs := make([]*anthMessage, 0, len(msgsRaw))
	for _, mr := range msgsRaw {
		m := map[string]json.RawMessage{}
		if err := json.Unmarshal(mr, &m); err != nil {
			p.CanRewrite = false
			p.Reason = "invalid message"
			return p, nil
		}
		am := &anthMessage{raw: m}
		role := rawString(m, "role")
		if role == "user" && p.FirstUser == "" {
			p.FirstUser = anthropicFirstUser(m)
		}
		var blocks []json.RawMessage
		if json.Unmarshal(m["content"], &blocks) == nil {
			am.blocks = blocks
		}
		msgs = append(msgs, am)
	}
	pending := map[string]*foldBatch{}
	allCalls := map[string]*foldBatch{}
	batchSeq := 0
	for i, am := range msgs {
		role := rawString(am.raw, "role")
		if role == "assistant" {
			var uses []string
			for _, br := range am.blocks {
				bm := map[string]json.RawMessage{}
				if json.Unmarshal(br, &bm) != nil {
					continue
				}
				if rawString(bm, "type") == "tool_use" {
					if id := rawString(bm, "id"); id != "" {
						p.sourceName(id, bm["input"])
						uses = append(uses, id)
					}
				}
			}
			if len(uses) > 0 {
				batchSeq++
				b := &foldBatch{ID: batchSeq, Order: i, Expected: len(uses), Complete: true, AllText: true, CallIDs: append([]string(nil), uses...)}
				for _, id := range uses {
					if pending[id] != nil || allCalls[id] != nil {
						b.Complete = false
					}
					pending[id] = b
					if allCalls[id] == nil {
						allCalls[id] = b
					}
				}
				p.Batches = append(p.Batches, b)
			}
			continue
		}
		if role != "user" {
			continue
		}
		hasResults := false
		for _, br := range am.blocks {
			bm := map[string]json.RawMessage{}
			if json.Unmarshal(br, &bm) != nil {
				continue
			}
			if rawString(bm, "type") == "tool_result" {
				hasResults = true
				break
			}
		}
		if !hasResults {
			continue
		}
		for j, br := range am.blocks {
			bm := map[string]json.RawMessage{}
			if json.Unmarshal(br, &bm) != nil {
				// Sibling blocks (system reminders, images) are never rewritten
				// and must not poison an otherwise valid tool_result batch.
				continue
			}
			if rawString(bm, "type") != "tool_result" {
				continue
			}
			id := rawString(bm, "tool_use_id")
			b := pending[id]
			if b == nil {
				if owner := allCalls[id]; owner != nil {
					owner.Complete = false
				}
				continue
			}
			if b.Next < len(b.CallIDs) && b.CallIDs[b.Next] != id {
				b.Complete = false
			}
			b.Next++
			text, ok := anthropicResultText(bm["content"])
			u := &foldUnit{Key: id, Batch: b.ID, Pos: i, Text: text, Tokens: EstimateTokens(text), Foldable: ok}
			if !ok {
				b.AllText = false
			}
			msgIdx, blockIdx := i, j
			u.Apply = func(summary string) {
				mb := msgs[msgIdx]
				blkMap := map[string]json.RawMessage{}
				if json.Unmarshal(mb.blocks[blockIdx], &blkMap) != nil {
					return
				}
				blkMap["content"] = marshalJSON(summary)
				mb.blocks[blockIdx] = marshalJSON(blkMap)
				mb.mod = true
			}
			b.Units = append(b.Units, u)
			p.Units = append(p.Units, u)
			delete(pending, id)
		}
	}
	finishBatches(p)
	p.addDialogue(msgsRaw, "content")
	p.write = func() []byte {
		for i, am := range msgs {
			if !am.mod {
				continue
			}
			am.raw["content"] = marshalJSON(am.blocks)
			msgsRaw[i] = marshalJSON(am.raw)
		}
		p.Root["messages"] = marshalJSON(msgsRaw)
		return marshalJSON(p.Root)
	}
	return p, nil
}

func anthropicSystem(root map[string]json.RawMessage) string {
	raw := root["system"]
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil {
		var b strings.Builder
		for _, blk := range blocks {
			b.WriteString(blk.Text)
			b.WriteByte('\n')
		}
		return b.String()
	}
	return ""
}

func anthropicFirstUser(m map[string]json.RawMessage) string {
	var s string
	if json.Unmarshal(m["content"], &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(m["content"], &blocks) == nil {
		for _, blk := range blocks {
			if blk.Type == "text" {
				return blk.Text
			}
		}
	}
	return ""
}

// anthropicResultText returns the textual tool result when every content block
// is plain text. Images, signatures, and unknown blocks make it unfoldable.
func anthropicResultText(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, true
	}
	var blocks []json.RawMessage
	if err := json.Unmarshal(raw, &blocks); err != nil || len(blocks) == 0 {
		return "", false
	}
	var parts []string
	for _, br := range blocks {
		bm := map[string]json.RawMessage{}
		if json.Unmarshal(br, &bm) != nil {
			return "", false
		}
		if rawString(bm, "type") != "text" {
			return "", false
		}
		var text string
		if json.Unmarshal(bm["text"], &text) != nil {
			return "", false
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, "\n"), true
}

// instructionScope forms a stable, order-sensitive identity without storing
// instruction text in the plan key. JSON object order is not semantic; array
// order (including the ordering of system/developer messages) is semantic.
// Keep transport metadata such as message IDs and status out of this identity.
type instructionScope struct {
	Kind    string `json:"kind"`
	Name    string `json:"name,omitempty"`
	Content any    `json:"content"`
}

func appendInstruction(scope []instructionScope, kind, name string, raw json.RawMessage) []instructionScope {
	var content any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if decoder.Decode(&content) != nil || content == nil {
		return scope
	}
	return append(scope, instructionScope{Kind: kind, Name: name, Content: content})
}

func appendRoleInstruction(scope []instructionScope, message map[string]json.RawMessage) []instructionScope {
	role := rawString(message, "role")
	if role != "system" && role != "developer" {
		return scope
	}
	return appendInstruction(scope, role, rawString(message, "name"), message["content"])
}

func systemScopeIdentity(protocol string, scope []instructionScope) string {
	if len(scope) == 0 {
		return "" // Preserve existing identities for requests without instructions.
	}
	canonical, err := json.Marshal(scope)
	if err != nil {
		// The scope is built only from decoded JSON; this is defensive.
		return ""
	}
	return "scope-v1:" + protocol + ":" + sha256Hex(string(canonical))
}

// ---------- OpenAI Chat Completions ----------

type chatMessage struct {
	raw map[string]json.RawMessage
	mod bool
}

func parseChatCompletions(raw []byte, modelHint string) (*parsedRequest, error) {
	p, err := newParsedRequest(raw, "openai")
	if err != nil {
		return nil, err
	}
	p.Model = extractModel(p.Root, modelHint)
	p.Main = classifyMain(p.Model)
	if !p.Main {
		// Auxiliary model requests are metered but never rewritten. Avoid
		// recursively decoding their history under the route plan lock.
		return p, nil
	}
	var msgsRaw []json.RawMessage
	if err := json.Unmarshal(p.Root["messages"], &msgsRaw); err != nil || len(msgsRaw) == 0 {
		p.CanRewrite = false
		p.Reason = "no messages"
		return p, nil
	}
	msgs := make([]*chatMessage, 0, len(msgsRaw))
	var scope []instructionScope
	for _, mr := range msgsRaw {
		m := map[string]json.RawMessage{}
		if err := json.Unmarshal(mr, &m); err != nil {
			p.CanRewrite = false
			p.Reason = "invalid message"
			return p, nil
		}
		if rawString(m, "role") == "user" && p.FirstUser == "" {
			p.FirstUser = openAITextOrEmpty(m["content"])
		}
		scope = appendRoleInstruction(scope, m)
		msgs = append(msgs, &chatMessage{raw: m})
	}
	p.System = systemScopeIdentity("chat", scope)
	pending := map[string]*foldBatch{}
	batchSeq := 0
	for i := range msgs {
		m := msgs[i]
		role := rawString(m.raw, "role")
		switch role {
		case "assistant":
			var calls []struct {
				ID       string `json:"id"`
				Function struct {
					Arguments json.RawMessage `json:"arguments"`
				} `json:"function"`
			}
			if json.Unmarshal(m.raw["tool_calls"], &calls) == nil && len(calls) > 0 {
				batchSeq++
				b := &foldBatch{ID: batchSeq, Order: i, Expected: len(calls), Complete: true, AllText: true}
				for _, c := range calls {
					p.sourceName(c.ID, c.Function.Arguments)
					b.CallIDs = append(b.CallIDs, c.ID)
					if c.ID == "" || pending[c.ID] != nil {
						b.Complete = false
						continue
					}
					pending[c.ID] = b
				}
				// Duplicate call IDs in the same batch also invalidate it.
				seen := map[string]bool{}
				for _, c := range calls {
					if seen[c.ID] {
						b.Complete = false
					}
					seen[c.ID] = true
				}
				for id, owner := range pending {
					if owner == b {
						pending[id] = b
					}
				}
				p.Batches = append(p.Batches, b)
			}
		case "tool":
			id := rawString(m.raw, "tool_call_id")
			b := pending[id]
			if b == nil {
				continue
			}
			if b.Next < len(b.CallIDs) && b.CallIDs[b.Next] != id {
				b.Complete = false
			}
			b.Next++
			text, ok := openAITextContent(m.raw["content"])
			u := &foldUnit{Key: id, Batch: b.ID, Pos: i, Text: text, Tokens: EstimateTokens(text), Foldable: ok}
			if !ok {
				b.AllText = false
			}
			msg := m
			u.Apply = func(summary string) {
				msg.raw["content"] = marshalJSON(summary)
				msg.mod = true
			}
			b.Units = append(b.Units, u)
			p.Units = append(p.Units, u)
			delete(pending, id)
		}
	}
	finishBatches(p)
	p.addDialogue(msgsRaw, "content")
	p.write = func() []byte {
		for i, m := range msgs {
			if m.mod {
				msgsRaw[i] = marshalJSON(m.raw)
			}
		}
		p.Root["messages"] = marshalJSON(msgsRaw)
		return marshalJSON(p.Root)
	}
	return p, nil
}

func openAITextContent(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, true
	}
	var parts []json.RawMessage
	if json.Unmarshal(raw, &parts) != nil || len(parts) == 0 {
		return "", false
	}
	var out []string
	for _, pr := range parts {
		pm := map[string]json.RawMessage{}
		if json.Unmarshal(pr, &pm) != nil {
			return "", false
		}
		typ := rawString(pm, "type")
		if typ != "text" && typ != "input_text" && typ != "output_text" {
			return "", false
		}
		var text string
		if json.Unmarshal(pm["text"], &text) != nil {
			return "", false
		}
		out = append(out, text)
	}
	return strings.Join(out, "\n"), true
}

func openAITextOrEmpty(raw json.RawMessage) string {
	s, _ := openAITextContent(raw)
	return s
}

// ---------- OpenAI Responses ----------

type respItem struct {
	raw map[string]json.RawMessage
	mod bool
}

func parseResponses(raw []byte, modelHint string) (*parsedRequest, error) {
	p, err := newParsedRequest(raw, "openai")
	if err != nil {
		return nil, err
	}
	p.Model = extractModel(p.Root, modelHint)
	p.Main = classifyMain(p.Model)
	if !p.Main {
		// Auxiliary model requests are metered but never rewritten. Avoid
		// recursively decoding their history under the route plan lock.
		return p, nil
	}
	if rawString(p.Root, "previous_response_id") != "" {
		p.CanRewrite = false
		p.Reason = "incremental previous_response_id"
		return p, nil
	}
	var itemsRaw []json.RawMessage
	if err := json.Unmarshal(p.Root["input"], &itemsRaw); err != nil || len(itemsRaw) == 0 {
		p.CanRewrite = false
		p.Reason = "no input items"
		return p, nil
	}
	items := make([]*respItem, 0, len(itemsRaw))
	scope := appendInstruction(nil, "instructions", "", p.Root["instructions"])
	for _, ir := range itemsRaw {
		im := map[string]json.RawMessage{}
		if json.Unmarshal(ir, &im) != nil {
			p.CanRewrite = false
			p.Reason = "invalid item"
			return p, nil
		}
		typ := rawString(im, "type")
		if typ == "item_reference" {
			p.CanRewrite = false
			p.Reason = "server history reference"
			return p, nil
		}
		if typ == "message" && rawString(im, "role") == "user" && p.FirstUser == "" {
			p.FirstUser = openAITextOrEmpty(im["content"])
		}
		if typ == "message" || typ == "" {
			scope = appendRoleInstruction(scope, im)
		}
		items = append(items, &respItem{raw: im})
	}
	p.System = systemScopeIdentity("responses", scope)
	// Consecutive function_call items form one parallel batch; outputs are
	// matched by call_id later in the input.
	callBatch := map[string]*foldBatch{}
	var batches []*foldBatch
	batchSeq := 0
	byCall := map[string]*foldUnit{}
	var current *foldBatch
	for i, it := range items {
		typ := rawString(it.raw, "type")
		if typ == "function_call" {
			if current == nil {
				batchSeq++
				current = &foldBatch{ID: batchSeq, Order: i, Complete: true, AllText: true}
				batches = append(batches, current)
			}
			callID := rawString(it.raw, "call_id")
			if callID == "" {
				callID = rawString(it.raw, "id")
			}
			if callID == "" || callBatch[callID] != nil {
				current.Complete = false
				continue
			}
			p.sourceName(callID, it.raw["arguments"])
			current.Expected++
			current.CallIDs = append(current.CallIDs, callID)
			callBatch[callID] = current
			continue
		}
		current = nil
		if typ != "function_call_output" {
			continue
		}
		callID := rawString(it.raw, "call_id")
		b := callBatch[callID]
		if b == nil {
			continue
		}
		if old := byCall[callID]; old != nil {
			b.Complete = false
			continue
		}
		if b.Next < len(b.CallIDs) && b.CallIDs[b.Next] != callID {
			b.Complete = false
		}
		b.Next++
		text, ok := openAITextContent(it.raw["output"])
		u := &foldUnit{Key: callID, Batch: b.ID, Pos: i, Text: text, Tokens: EstimateTokens(text), Foldable: ok}
		if !ok {
			b.AllText = false
		}
		item := it
		u.Apply = func(summary string) {
			item.raw["output"] = marshalJSON(summary)
			item.mod = true
		}
		b.Units = append(b.Units, u)
		byCall[callID] = u
		p.Units = append(p.Units, u)
	}
	p.Batches = batches
	finishBatches(p)
	p.addDialogue(itemsRaw, "content")
	p.write = func() []byte {
		for i, it := range items {
			if it.mod {
				itemsRaw[i] = marshalJSON(it.raw)
			}
		}
		p.Root["input"] = marshalJSON(itemsRaw)
		return marshalJSON(p.Root)
	}
	return p, nil
}

// ---------- Google Gemini generateContent ----------

type googleContent struct {
	raw   map[string]json.RawMessage
	parts []json.RawMessage
	mod   bool
}

type googleCall struct {
	id        string
	name      string
	responded bool
}

type googlePending struct {
	batch  *foldBatch
	calls  []*googleCall
	byID   map[string]*googleCall
	byName map[string][]*googleCall
	next   int
}

// googleCloudCodePath identifies the native Antigravity Cloud Code request
// envelope; the public Gemini API continues to use the flat contents shape.
func googleCloudCodePath(path string) bool {
	switch strings.ToLower(strings.TrimSuffix(path, "/")) {
	case "/v1internal:streamgeneratecontent", "/v1internal:generatecontent":
		return true
	}
	return false
}

// uniqueGoogleObject checks only the new wrapper and its immediate request
// object. A duplicate envelope or contents key cannot safely be selected by
// JSON map last-write-wins; forward such bodies unchanged.
func uniqueGoogleObject(raw []byte) (map[string]json.RawMessage, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	token, err := dec.Token()
	if err != nil || token != json.Delim('{') {
		return nil, false
	}
	out := map[string]json.RawMessage{}
	for dec.More() {
		keyToken, err := dec.Token()
		if err != nil {
			return nil, false
		}
		key, ok := keyToken.(string)
		if !ok {
			return nil, false
		}
		if _, exists := out[key]; exists {
			return nil, false
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil, false
		}
		out[key] = value
	}
	token, err = dec.Token()
	if err != nil || token != json.Delim('}') {
		return nil, false
	}
	var trailing json.RawMessage
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, false
	}
	return out, true
}

func parseGoogle(raw []byte, pathHint, modelHint string) (*parsedRequest, error) {
	var p *parsedRequest
	var envelope map[string]json.RawMessage
	if googleCloudCodePath(pathHint) {
		p = &parsedRequest{Protocol: "google", Raw: raw, CanRewrite: true, Model: modelHint, Main: classifyMain(modelHint)}
		var ok bool
		envelope, ok = uniqueGoogleObject(raw)
		if !ok {
			// Without an unambiguous requestType, it could be a same-model
			// checkpoint. Never let malformed envelope replace main usage.
			p.Main = false
			p.CanRewrite = false
			p.Reason = "invalid content"
			return p, nil
		}
		p.Model = extractModel(envelope, modelHint)
		p.Main = classifyMain(p.Model)
		// Actual AGY native sends an auxiliary checkpoint using the same
		// wire model as the agent. Never rewrite or replace main metering
		// with the checkpoint (or an unknown future request type).
		if rawString(envelope, "requestType") != "agent" {
			p.Main = false
			p.CanRewrite = false
			p.Reason = "unsupported protocol"
			return p, nil
		}
		if rawString(envelope, "model") == "" {
			p.Main = false
			p.CanRewrite = false
			p.Reason = "invalid content"
			return p, nil
		}
		p.Main = true // explicit, verified native agent request type
		request, ok := uniqueGoogleObject(envelope["request"])
		_, flatContents := envelope["contents"]
		_, innerModel := request["model"]
		if !ok || flatContents || innerModel {
			p.CanRewrite = false
			p.Reason = "invalid content"
			return p, nil
		}
		// The planner needs the nested generationConfig and contents; on
		// write-back keep the complete outer envelope and unknown fields.
		p.Root = request
	} else {
		var err error
		p, err = newParsedRequest(raw, "google")
		if err != nil {
			return nil, err
		}
		p.Model = extractModel(p.Root, modelHint)
	}
	if p.Model == "" {
		if idx := strings.Index(pathHint, "models/"); idx >= 0 {
			rest := pathHint[idx+len("models/"):]
			if end := strings.IndexByte(rest, ':'); end >= 0 {
				rest = rest[:end]
			}
			p.Model = rest
		}
	}
	if envelope == nil {
		p.Main = classifyMain(p.Model)
	}
	if !p.Main {
		// Auxiliary model requests are metered but never rewritten. Avoid
		// recursively decoding their history under the route plan lock.
		return p, nil
	}
	var contentsRaw []json.RawMessage
	if err := json.Unmarshal(p.Root["contents"], &contentsRaw); err != nil || len(contentsRaw) == 0 {
		p.CanRewrite = false
		p.Reason = "no contents"
		return p, nil
	}
	// Both protobuf JSON spellings describe the same logical instruction.
	// If both are supplied, retain both in order rather than guessing precedence.
	scope := appendInstruction(nil, "systemInstruction", "", p.Root["systemInstruction"])
	scope = appendInstruction(scope, "systemInstruction", "", p.Root["system_instruction"])
	scopeDomain := "google"
	if envelope != nil {
		scopeDomain = "google-cloud-code"
		scope = appendInstruction(scope, "cloud-code-envelope", "", json.RawMessage(`"v1internal"`))
		scope = appendInstruction(scope, "cloud-code-project", "", envelope["project"])
		scope = appendInstruction(scope, "cloud-code-session", "", p.Root["sessionId"])
	}
	p.System = systemScopeIdentity(scopeDomain, scope)
	contents := make([]*googleContent, 0, len(contentsRaw))
	for _, cr := range contentsRaw {
		cm := map[string]json.RawMessage{}
		if json.Unmarshal(cr, &cm) != nil {
			p.CanRewrite = false
			p.Reason = "invalid content"
			return p, nil
		}
		gc := &googleContent{raw: cm}
		var parts []json.RawMessage
		if json.Unmarshal(cm["parts"], &parts) == nil {
			gc.parts = parts
		}
		if p.FirstUser == "" && rawString(cm, "role") == "user" {
			p.FirstUser = googleFirstUser(gc.parts)
		}
		contents = append(contents, gc)
	}
	var pending *googlePending
	batchSeq := 0
	for ci, gc := range contents {
		role := rawString(gc.raw, "role")
		if role == "model" {
			if pending != nil {
				pending.batch.Complete = false
			}
			pending = nil
			type callInfo struct {
				id, name string
				args     json.RawMessage
			}
			var calls []callInfo
			signed := false
			invalidCall := false
			for _, pr := range gc.parts {
				pm := map[string]json.RawMessage{}
				if json.Unmarshal(pr, &pm) != nil {
					continue
				}
				if len(pm["thoughtSignature"]) > 0 || len(pm["thought_signature"]) > 0 {
					signed = true
				}
				var fc struct {
					Args json.RawMessage `json:"args"`
					Name string          `json:"name"`
					ID   string          `json:"id"`
				}
				if raw, exists := pm["functionCall"]; exists {
					if json.Unmarshal(raw, &fc) != nil || fc.Name == "" {
						invalidCall = true
						continue
					}
					calls = append(calls, callInfo{fc.ID, fc.Name, fc.Args})
				}
			}
			if len(calls) > 0 {
				batchSeq++
				b := &foldBatch{ID: batchSeq, Order: ci, Expected: len(calls), Complete: !invalidCall, AllText: true, Signed: signed}
				pb := &googlePending{batch: b, byID: map[string]*googleCall{}, byName: map[string][]*googleCall{}}
				for idx, c := range calls {
					key := c.id
					if key == "" {
						key = fmt.Sprintf("g:%d:%d:%s", batchSeq, idx, c.name)
					}
					p.sourceName(key, c.args)
					call := &googleCall{id: key, name: c.name}
					pb.calls = append(pb.calls, call)
					if c.id != "" {
						if pb.byID[c.id] != nil {
							b.Complete = false
						}
						pb.byID[c.id] = call
					}
					pb.byName[c.name] = append(pb.byName[c.name], call)
				}
				pending = pb
				p.Batches = append(p.Batches, b)
				for _, call := range pb.calls {
					u := &foldUnit{Key: call.id, Batch: b.ID, Pos: ci, Foldable: false, Reason: "missing function response"}
					uRef := u
					b.Units = append(b.Units, u)
					_ = uRef
					p.Units = append(p.Units, u)
				}
			}
			continue
		}
		// user turn: attach functionResponse parts to the pending batch.
		sawResponse := false
		for pi, pr := range gc.parts {
			pm := map[string]json.RawMessage{}
			if json.Unmarshal(pr, &pm) != nil {
				if pending != nil {
					pending.batch.AllText = false
				}
				continue
			}
			rawResp, hasResp := pm["functionResponse"]
			if !hasResp || len(rawResp) == 0 {
				if pending != nil {
					// inline data or other non-response parts cannot be folded
					if _, hasText := pm["text"]; !hasText {
						pending.batch.AllText = false
					}
				}
				continue
			}
			sawResponse = true
			if pending == nil {
				continue
			}
			rm := map[string]json.RawMessage{}
			if json.Unmarshal(rawResp, &rm) != nil {
				pending.batch.AllText = false
				continue
			}
			id := rawString(rm, "id")
			name := rawString(rm, "name")
			var call *googleCall
			if id != "" {
				// A supplied id is authoritative; falling back to name for an
				// unknown id may associate one result with another tool call.
				call = pending.byID[id]
			} else {
				// Some Gemini clients omit both call/response ids. Match in
				// declaration order only among still-unanswered calls.
				queue := pending.byName[name]
				for len(queue) > 0 && queue[0].responded {
					queue = queue[1:]
				}
				if len(queue) > 0 {
					call = queue[0]
					queue = queue[1:]
				}
				pending.byName[name] = queue
			}
			if call == nil || call.responded || name == "" || call.name != name {
				pending.batch.Complete = false
				continue
			}
			if pending.next < len(pending.calls) && pending.calls[pending.next] != call {
				pending.batch.Complete = false
			}
			pending.next++
			call.responded = true
			var u *foldUnit
			for _, cand := range pending.batch.Units {
				if cand.Key == call.id {
					u = cand
					break
				}
			}
			if u == nil {
				pending.batch.Complete = false
				continue
			}
			text, respKey, okText := googleResponseText(rm["response"])
			u.Text = text
			u.Tokens = EstimateTokens(text)
			u.Pos = ci
			u.Foldable = okText
			u.Reason = ""
			if !okText {
				pending.batch.AllText = false
				u.Reason = "structured function response"
			}
			// A response-side signature may cover the response payload itself.
			// Preserve that entire batch, unlike a model-side signature which
			// remains untouched when the paired response text is folded.
			if len(pm["thoughtSignature"]) > 0 || len(pm["thought_signature"]) > 0 || len(rm["thoughtSignature"]) > 0 || len(rm["thought_signature"]) > 0 {
				pending.batch.AllText = false
				u.Foldable = false
				u.Reason = "signed function response"
			}
			gcRef := gc
			partIdx, rkey := pi, respKey
			u.Apply = func(summary string) {
				partMap := map[string]json.RawMessage{}
				if json.Unmarshal(gcRef.parts[partIdx], &partMap) != nil {
					return
				}
				respMap := map[string]json.RawMessage{}
				if json.Unmarshal(partMap["functionResponse"], &respMap) != nil {
					return
				}
				inner := map[string]json.RawMessage{}
				if json.Unmarshal(respMap["response"], &inner) != nil {
					return
				}
				inner[rkey] = marshalJSON(summary)
				respMap["response"] = marshalJSON(inner)
				partMap["functionResponse"] = marshalJSON(respMap)
				gcRef.parts[partIdx] = marshalJSON(partMap)
				gcRef.mod = true
			}
		}
		if pending != nil {
			if !sawResponse {
				pending.batch.Complete = false
				pending = nil
			} else if pending.next >= len(pending.calls) {
				// All parallel calls received responses; the next model turn
				// starts a fresh batch instead of invalidating this one.
				pending = nil
			}
		}
	}
	if pending != nil {
		for _, call := range pending.calls {
			if !call.responded {
				pending.batch.Complete = false
			}
		}
	}
	// Drop placeholder units that never received a response.
	for _, b := range p.Batches {
		kept := b.Units[:0]
		for _, u := range b.Units {
			if u.Apply != nil {
				kept = append(kept, u)
			}
		}
		b.Units = kept
	}
	filtered := p.Units[:0]
	for _, u := range p.Units {
		if u.Apply != nil {
			filtered = append(filtered, u)
		}
	}
	p.Units = filtered
	finishBatches(p)
	p.addDialogue(contentsRaw, "parts")
	p.write = func() []byte {
		for i, gc := range contents {
			if gc.mod {
				gc.raw["parts"] = marshalJSON(gc.parts)
				contentsRaw[i] = marshalJSON(gc.raw)
			}
		}
		p.Root["contents"] = marshalJSON(contentsRaw)
		if envelope != nil {
			envelope["request"] = marshalJSON(p.Root)
			return marshalJSON(envelope)
		}
		return marshalJSON(p.Root)
	}
	return p, nil
}

func googleFirstUser(parts []json.RawMessage) string {
	for _, pr := range parts {
		pm := map[string]json.RawMessage{}
		if json.Unmarshal(pr, &pm) != nil {
			continue
		}
		var text string
		if json.Unmarshal(pm["text"], &text) == nil && text != "" {
			return text
		}
	}
	return ""
}

// googleResponseText only supports the common functionResponse shape where
// the response object holds one string field. Structured payloads (arrays or
// multiple fields) are left untouched to keep the provider schema intact.
func googleResponseText(raw json.RawMessage) (text, key string, ok bool) {
	if len(raw) == 0 {
		return "", "", false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return "", "", false
	}
	if len(obj) != 1 {
		return "", "", false
	}
	for k, v := range obj {
		var s string
		if json.Unmarshal(v, &s) == nil {
			return s, k, true
		}
	}
	return "", "", false
}
