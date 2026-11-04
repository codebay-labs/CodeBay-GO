//go:build windows

package pty

// Start has no backend to call: Windows needs ConPTY, and pretending a pipe is
// a terminal would lose Resize and the console semantics callers rely on.
func Start(spec Spec) (Session, error) { return nil, ErrUnsupported }
