//go:build !windows

package paths

// socketPathLimit is macOS's sun_path minus the NUL terminator; the runtime
// dir is the only variable part, so it has to stay short for bind to work.
const socketPathLimit = 103
