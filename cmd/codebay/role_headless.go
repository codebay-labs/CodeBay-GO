//go:build codebay_headless && !codebay_relay

package main

func runRole(args []string) { dispatch(args, false) }

func runRelay(_ []string) { invalid("relay requires the codebay_relay build") }
