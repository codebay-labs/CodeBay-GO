//go:build windows

package launch

import "errors"

// probeShellPATH has no Windows counterpart: there is no login shell whose PATH
// a GUI process would be missing, so there is nothing to probe.
func probeShellPATH(string) (string, error) {
	return "", errors.New("launch: no login shell on windows")
}
