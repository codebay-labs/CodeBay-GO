package main

import "testing"

func TestDaemonFlagRunsTheDaemon(t *testing.T) {
	if !daemonRequested([]string{"--daemon"}) {
		t.Fatal("--daemon must run the daemon instead of the window")
	}
}

func TestWithoutTheFlagTheWindowOpens(t *testing.T) {
	for _, args := range [][]string{nil, {}, {"--daemon=true"}, {"project.txt"}, {"-psn_0_123"}} {
		if daemonRequested(args) {
			t.Fatalf("args %v must open the window", args)
		}
	}
}
