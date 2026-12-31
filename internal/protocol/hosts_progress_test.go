package protocol

import (
	"encoding/json"
	"testing"
)

func TestHostProgressStructuredAndLegacy(t *testing.T) {
	p := HostUploadProgress(.48, 1048576, 7178320)
	b, e := json.Marshal(p)
	if e != nil {
		t.Fatal(e)
	}
	var decoded HostProgress
	if e = json.Unmarshal(b, &decoded); e != nil || decoded != p {
		t.Fatalf("roundtrip %+v %v", decoded, e)
	}
	old := NormalizeHostProgress(HostProgress{Step: p.Step, Frac: .48})
	if old.Phase != HostPhaseUpload || old.StagedBytes != 1048576 || old.TotalBytes != 7178320 || old.Step != p.Step {
		t.Fatalf("old wire %+v", old)
	}
	for _, s := range []string{"uploading component · staged -1 / 10 bytes (unverified)", "uploading component · staged 3 / 0 bytes (unverified)", "future phase", "uploading component · staged 1 / 2 bytes (unverified) unexpected"} {
		x := NormalizeHostProgress(HostProgress{Step: s})
		if x.Phase != "" || x.Step != s {
			t.Fatalf("unknown diagnostic changed: %+v", x)
		}
	}
}
