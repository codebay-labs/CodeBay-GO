//go:build !darwin

package remotessh

func loadKeychainPassword(string) string { return "" }
