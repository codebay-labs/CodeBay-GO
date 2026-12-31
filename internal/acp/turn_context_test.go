package acp

import (
	"encoding/json"
	"testing"
)

func TestTurnContextMeteringCompatibility(t *testing.T) {
	for _, tt := range []struct {
		raw           string
		used          uint64
		reason, proxy string
	}{
		{`{"used":50,"size":100,"proxy_input":100,"proxy_output":20}`, 120, "", ""},
		{`{"used":50,"size":100,"proxy_input":100,"proxy_output":20,"proxy_usage":"missing_sample","builtin_reason":"unsupported_request"}`, 50, "unsupported_request", "missing_sample"},
		{`{"used":50,"size":100,"proxy_input":100,"proxy_output":20,"proxy_usage":"measured"}`, 120, "", "measured"},
	} {
		var got TurnContext
		if err := json.Unmarshal([]byte(tt.raw), &got); err != nil {
			t.Fatal(err)
		}
		if got.WindowUsed() != tt.used || got.BuiltinReason != tt.reason || got.ProxyUsage != tt.proxy {
			t.Fatalf("bad context: %+v", got)
		}
		encoded, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		var back TurnContext
		if err := json.Unmarshal(encoded, &back); err != nil || got != back {
			t.Fatalf("round trip: %+v %v", back, err)
		}
	}
}
