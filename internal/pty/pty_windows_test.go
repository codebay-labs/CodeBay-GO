//go:build windows

package pty

import (
	"errors"
	"testing"
)

func TestStartIsUnsupported(t *testing.T) {
	if _, err := Start(Spec{Argv: []string{"cmd", "/c", "echo hi"}}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Start error = %v, want ErrUnsupported", err)
	}
}
