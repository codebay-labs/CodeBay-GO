//go:build windows

package chatbridge

import "os"

// Windows ACL checks are out of scope for the first desktop release.
func tokenOwnedByCurrentUser(os.FileInfo) bool {
	return true
}
