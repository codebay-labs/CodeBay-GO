package daemon

// Flow decides when to stop feeding a client that is behind. The watermarks are
// the ones two implementations settled on: VS Code pauses at ~100k characters,
// tmux at roughly eight screens.
const (
	FlowHighWater = 256 << 10
	FlowLowWater  = 32 << 10
)

type Flow struct {
	high int64
	low  int64
}

func NewFlow(high, low int64) *Flow { return &Flow{high: high, low: low} }

// ShouldPause is true once the client owes ACKs for more than the high
// watermark, so its queue may keep dropping frames.
func (f *Flow) ShouldPause(unacked int64) bool { return unacked > f.high }

func (f *Flow) ShouldResume(unacked int64) bool { return unacked < f.low }
