//go:build codebay_relay && !codebay_headless

package main

import "github.com/codebay-labs/codebay-go/internal/relaycmd"

// The public relay variant has no UI, daemon, or storage imports.
func runRole(args []string) {
	if len(args) > 0 && args[0] == "relay" {
		args = args[1:]
	}
	relaycmd.Run(args)
}
