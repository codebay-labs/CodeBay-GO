package settings

import (
	"strings"
	"testing"
)

func TestPairingPortDefaultsAndPatch(t *testing.T) {
	store := openStore(t)
	doc, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	pairing, ok := doc.Values["pairing"].(map[string]any)
	if !ok {
		t.Fatalf("pairing not an object: %v", doc.Values["pairing"])
	}
	if got := jsonText(t, pairing["port"]); got != "8787" {
		t.Fatalf("default pairing.port = %s, want 8787", got)
	}

	patched, err := store.Patch(map[string]any{"pairing": map[string]any{"port": 9123}})
	if err != nil {
		t.Fatal(err)
	}
	pairing = patched.Values["pairing"].(map[string]any)
	if got := jsonText(t, pairing["port"]); got != "9123" {
		t.Fatalf("patched pairing.port = %s, want 9123", got)
	}
	reloaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	pairing = reloaded.Values["pairing"].(map[string]any)
	if got := jsonText(t, pairing["port"]); got != "9123" {
		t.Fatalf("reloaded pairing.port = %s, want 9123", got)
	}
	raw := string(readFile(t, store.Path()))
	if strings.Contains(raw, "payload") || strings.Contains(raw, "token") || strings.Contains(raw, "endpoint") || strings.Contains(raw, "codebay.chat.pair") {
		t.Fatalf("settings file must only hold the non-sensitive port: %s", raw)
	}

	if _, err := store.Patch(map[string]any{"pairing": map[string]any{"port": "not-a-number"}}); err == nil {
		t.Fatal("expected string pairing.port to be rejected by schema validation")
	}
}
