package attention

import "time"

// Reason is why a session wants the user; only the message tells them apart.
type Reason string

const (
	// ReasonWaiting means the agent's title says it is blocked.
	ReasonWaiting Reason = "waiting"
	// ReasonFinished means a turn ended and nothing has been printed since.
	ReasonFinished Reason = "finished"
)

type SignalKind int

const (
	SignalNone SignalKind = iota
	SignalNeedsAttention
	SignalRetired
)

// Signal is what one observation says to do. Three-valued rather than a boolean
// because a raised notice has to be taken back: the badge counts what is outstanding.
type Signal struct {
	Kind   SignalKind
	Reason Reason
}

// Detector decides when a session has stopped working and started needing the
// user. The gate is ActivityWorking: an idle agent is idle because nobody asked
// it anything, so arming on less notifies after every launch.
type Detector struct {
	// HasWorked reports whether the session has ever been seen mid-turn.
	HasWorked bool
	// IsPending reports whether a notice is outstanding for this session.
	IsPending bool
}

// Reset returns the session to its just-launched state.
func (d *Detector) Reset() {
	d.HasWorked = false
	d.IsPending = false
}

// Observe takes one look at a session and says what, if anything, to do.
func (d *Detector) Observe(
	isLive, isAgentSession bool,
	activity Activity,
	quiet, threshold time.Duration,
) Signal {
	// A plain shell has no turns and is silent at a prompt by definition.
	if !isLive || !isAgentSession {
		return d.retire()
	}
	// A declared block needs no clock: a blocked TUI repainting its prompt
	// never goes quiet.
	if activity == ActivityWaiting {
		if d.IsPending {
			return Signal{}
		}
		d.IsPending = true
		return Signal{Kind: SignalNeedsAttention, Reason: ReasonWaiting}
	}
	// Mid-turn: whatever was outstanding is stale, and the next silence
	// belongs to a new turn.
	if activity == ActivityWorking {
		d.HasWorked = true
		wasPending := d.IsPending
		d.IsPending = false
		if wasPending {
			return Signal{Kind: SignalRetired}
		}
		return Signal{}
	}
	if !d.HasWorked || d.IsPending || quiet < threshold {
		return Signal{}
	}
	d.IsPending = true
	return Signal{Kind: SignalNeedsAttention, Reason: ReasonFinished}
}

func (d *Detector) retire() Signal {
	wasPending := d.IsPending
	d.Reset()
	if wasPending {
		return Signal{Kind: SignalRetired}
	}
	return Signal{}
}
