package app

import (
	"encoding/json"
	"testing"
)

// The service hands back its own struct; the app reads it through JSON, so the
// field names are the contract between them.
func TestAIResultReadsTheServiceAnswer(t *testing.T) {
	var result aiResult
	if err := json.Unmarshal([]byte(`{"text":"改成一条提示","files":3,"truncated":true}`), &result); err != nil {
		t.Fatal(err)
	}
	if result.Text != "改成一条提示" || !result.Truncated {
		t.Fatalf("decoded %+v", result)
	}
}
