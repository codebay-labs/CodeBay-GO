package channels

// A run follows a single delivery across queues, parallel members and relays.
// Pointer identity distinguishes overlapping deliveries of the same job.
type cronRun struct{ jobID string }

func (msg *Message) scheduledRun() *cronRun {
	if msg == nil {
		return nil
	}
	return msg.cronRun
}

// Hold a run across the gap between dequeue/completion and the next dispatch.
// The caller holds h.mu and must defer the release until after unlocking.
func (h *Hub) holdRunLocked(run *cronRun) func() {
	if run == nil {
		return func() {}
	}
	if h.transferring == nil {
		h.transferring = map[*cronRun]int{}
	}
	h.transferring[run]++
	return func() {
		h.mu.Lock()
		h.transferring[run]--
		if h.transferring[run] == 0 {
			delete(h.transferring, run)
		}
		h.mu.Unlock()
	}
}

// ActiveCronRuns reports distinct deliveries, not the number of members.
func (h *Hub) ActiveCronRuns() map[string]int {
	h.mu.Lock()
	defer h.mu.Unlock()
	seen := map[*cronRun]bool{}
	for r := range h.transferring {
		seen[r] = true
	}
	for _, m := range h.live {
		if m.state == MemberRunning || m.state == MemberNeedsInput {
			seen[m.cronRun] = true
		}
		if m.waiting != nil {
			seen[m.waiting.msg.scheduledRun()] = true
		}
		for _, q := range m.queue {
			seen[q.msg.scheduledRun()] = true
		}
	}
	delete(seen, nil)
	counts := map[string]int{}
	for r := range seen {
		counts[r.jobID]++
	}
	return counts
}
