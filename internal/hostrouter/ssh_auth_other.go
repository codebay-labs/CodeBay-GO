//go:build !darwin

package hostrouter

import "errors"

func loadKeychainPassword(string) string { return "" }

func storeKeychainPassword(string, string) error {
	return errors.New("ssh keychain storage is not supported on this platform")
}
