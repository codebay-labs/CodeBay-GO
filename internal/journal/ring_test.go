package journal

import "testing"

func TestRingKeepsAbsoluteOffsets(t *testing.T) {
	r := NewRing(8)
	r.Append([]byte("abcdef"))
	if got := r.Start(); got != 0 {
		t.Fatalf("Start() = %d, want 0", got)
	}
	if got := r.End(); got != 6 {
		t.Fatalf("End() = %d, want 6", got)
	}
	r.Append([]byte("ghij"))
	if got := r.Start(); got != 2 {
		t.Fatalf("after overflow Start() = %d, want 2", got)
	}
	if got := string(r.Range(2, 10)); got != "cdefghij" {
		t.Fatalf("Range(2,10) = %q, want %q", got, "cdefghij")
	}
}

func TestRingRejectsOutOfRange(t *testing.T) {
	r := NewRing(8)
	r.Append([]byte("abc"))
	if got := r.Range(0, 4); got != nil {
		t.Fatalf("Range past end = %q, want nil", got)
	}
	if got := r.Range(-1, 2); got != nil {
		t.Fatalf("negative start = %q, want nil", got)
	}
}
