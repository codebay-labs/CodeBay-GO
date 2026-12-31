package hostrouter

import (
	"encoding/json"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"time"
)

type ownedRemoteSession struct{ id, attempt, topic string }
type retiringHost struct {
	link     *hostLink
	sessions []ownedRemoteSession
}

// retireHostLocked immediately rejects normal requests. Only existing links
// and locally tracked sessions may be used for bounded, owner-checked cleanup.
func (r *Router) retireHostLocked(host string, link *hostLink) retiringHost {
	link.retiring.Store(true)
	stop := retiringHost{link: link}
	for id, s := range r.sessions {
		if s.host == host && s.attempt != "" {
			stop.sessions = append(stop.sessions, ownedRemoteSession{id, s.attempt, s.topicID})
		}
	}
	return stop
}
func (r *Router) finishRetirement(stop retiringHost) {
	link := stop.link
	defer link.Close()
	if len(stop.sessions) == 0 {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Older daemons may ignore an ownership precondition. Never issue close to them.
		raw, err := link.callRawRetiring("describe", nil, "", true)
		var desc protocol.DescribeResult
		if err != nil || json.Unmarshal(raw, &desc) != nil {
			return
		}
		supported := false
		for _, c := range desc.Capabilities {
			if c == "host.lifecycle.ownedClose" {
				supported = true
				break
			}
		}
		if !supported {
			return
		}
		for _, s := range stop.sessions {
			if _, err := link.callRawRetiring(protocol.MethodAgentClose, mustRawJSON(map[string]any{"id": s.id, "expected_channel_attempt": s.attempt}), "", true); err != nil {
				continue
			}
		}
	}()
	// A stale/slow connection must not block disabling the host indefinitely.
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
	// Mark local pending turns failed as unavailable, not as confirmed remote exits.
	// The driver gates the exact channel attempt, so later turns aren't affected.
	for _, s := range stop.sessions {
		if r.opts.OnEvent != nil {
			r.opts.OnEvent(protocol.EventAgentStatus, mustRawJSON(acpservice.StatusEvent{ID: s.id, ChannelAttempt: s.attempt, Status: acpservice.StatusFailed, Error: "remote host disabled or removed"}))
		}
		if r.opts.OnInputChanged != nil && s.topic != "" {
			r.opts.OnInputChanged(s.topic)
		}
	}
}
