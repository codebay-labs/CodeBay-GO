//go:build !windows

package launch

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

// probeTimeout is what a slow rc file is allowed to cost the first launch.
const probeTimeout = 3 * time.Second

// probeShellPATH runs the login shell once and reads the PATH it prints. Every
// rc file runs first, which is the whole point: that is where PATH gets built.
func probeShellPATH(shell string) (string, error) {
	if shell == "" {
		return "", errors.New("launch: no login shell to probe")
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, shell, "-lic", "printf '"+probeMarker+"%s' \"$PATH\"")
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("launch: login shell probe %s: %w", shell, err)
	}
	if path := parseProbeOutput(string(output)); path != "" {
		return path, nil
	}
	return "", errors.New("launch: login shell probe printed no PATH")
}
