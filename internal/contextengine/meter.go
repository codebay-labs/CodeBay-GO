package contextengine

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// mainMeter is an in-memory hand-off from the HTTP stream to the ACP turn.
// The done channel publishes the response sample only after metering is stored.
type mainMeter struct {
	at            time.Time
	providerID    string
	done          chan struct{}
	input, output uint64
}

func (rt *Route) beginMainMeter(meta *prepareResult) *mainMeter {
	if meta == nil || meta.SkipMeter || !meta.Main {
		return nil
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	providerID := meta.ProviderID
	if meta.Generation == 0 { // legacy synthetic metadata
		providerID = rt.providerID
	}
	m := &mainMeter{at: meta.At, providerID: providerID, done: make(chan struct{})}
	if !rt.closed && (meta.Generation == 0 || meta.Generation == rt.generation) && (rt.meter == nil || !m.at.Before(rt.meter.at)) {
		rt.meter = m
	}
	return m
}

func (rt *Route) finishMainMeter(m *mainMeter, sample usageSample) {
	if m == nil {
		return
	}
	if sample.found && sample.input > 0 {
		m.input, m.output = uint64(sample.input), uint64(max(sample.output, 0))
	}
	close(m.done)
}

func (rt *Route) readMainMeter(ctx context.Context, q UsageQuery) (input, output uint64, state string, tracked bool) {
	rt.mu.Lock()
	m := rt.meter
	rt.mu.Unlock()
	if m == nil || m.at.UnixMilli() < q.Start || m.at.UnixMilli() > q.End ||
		(q.ProviderID != "" && m.providerID != "" && q.ProviderID != m.providerID) {
		return 0, 0, "no_main_request", false
	}
	timer := time.NewTimer(150 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-m.done:
		if m.input > 0 {
			return m.input, m.output, "measured", true
		}
	case <-ctx.Done():
	case <-timer.C:
	}
	return 0, 0, "missing_sample", true
}

// Never expose backend exception text as a wire enum.
func builtinReason(reason string) string {
	switch reason {
	case "unknown model window; observe only":
		return "unknown_window"
	case "unparsable request":
		return "unparsable_request"
	case "request body integrity protected", "unsupported request encoding", "unsupported protocol", "no messages", "invalid message", "incremental previous_response_id", "no input items", "invalid item", "server history reference", "no contents", "invalid content":
		return "unsupported_request"
	case "recovery tools unavailable; observe only":
		return "recovery_tools_unavailable"
	case "output reserve exceeds window; observe only":
		return "reserve_exceeds_window"
	case "storage unavailable", "storage unavailable; new folds paused":
		return "storage_unavailable"
	case "still over input budget; native compaction may be needed":
		return "over_budget"
	case "plan conflict; forwarded original":
		return "plan_conflict"
	default:
		return "unknown"
	}
}

// Identity is acceptable by default unless explicitly excluded, including
// wildcard exclusion in the absence of a specific identity declaration.
func acceptsIdentity(header string) bool {
	wildcard, identity, explicitIdentity := true, true, false
	for _, coding := range strings.Split(header, ",") {
		parts := strings.Split(coding, ";")
		name := strings.TrimSpace(parts[0])
		allowed := true
		for _, param := range parts[1:] {
			k, value, ok := strings.Cut(strings.TrimSpace(param), "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
				q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				if err != nil {
					return false
				}
				allowed = q > 0
			}
		}
		if strings.EqualFold(name, "identity") {
			identity, explicitIdentity = identity && allowed, true
		}
		if name == "*" {
			wildcard = wildcard && allowed
		}
	}
	if explicitIdentity {
		return identity
	}
	return wildcard
}
