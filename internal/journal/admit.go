package journal

import (
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/parser"
)

// Admitter finds how much of a buffer ends on a complete escape sequence.
// A checkpoint taken anywhere else drops the half-finished sequence: it is in
// neither the checkpoint nor the stream that follows it.
type Admitter struct {
	p    ansi.Parser
	last int
}

// Feed returns the length of the longest prefix of b that ends in Ground state.
func (a *Admitter) Feed(b []byte) int {
	a.last = 0
	for i := 0; i < len(b); i++ {
		a.p.Advance(b[i])
		if a.p.State() == parser.GroundState {
			a.last = i + 1
		}
	}
	return a.last
}
