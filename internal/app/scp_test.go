package app

import (
	"strings"
	"testing"
)

// TestScpFetchArgsOrderAndQuoting: the download reverses the operands and the
// remote one crosses a shell on the far side, so it must stay quoted.
func TestScpFetchArgsOrderAndQuoting(t *testing.T) {
	args := scpFetchArgs("host", "/srv/a b.txt", "/tmp/local.txt")
	if args[len(args)-1] != "/tmp/local.txt" {
		t.Fatalf("last operand = %q, want the local path", args[len(args)-1])
	}
	remote := args[len(args)-2]
	if !strings.HasPrefix(remote, "host:") || !strings.Contains(remote, "'") {
		t.Fatalf("remote operand = %q, want host:'…'", remote)
	}
	up := scpArgs("host", "/tmp/local.txt", "/srv/a b.txt")
	if up[len(up)-1] != remote || up[len(up)-2] != "/tmp/local.txt" {
		t.Fatalf("upload operands = %v", up[len(up)-2:])
	}
	port := scpFetchArgs("host:2222", "/srv/x", "/tmp/x")
	found := false
	for i, a := range port {
		if a == "-P" && i+1 < len(port) && port[i+1] == "2222" {
			found = true
		}
	}
	if !found {
		t.Fatalf("port flag missing: %v", port)
	}
}
