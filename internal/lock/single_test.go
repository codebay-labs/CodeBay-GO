package lock

import "testing"

func TestSecondHolderIsRefused(t *testing.T) {
	dir := t.TempDir()
	l1, err := AcquireNamed(dir, "daemon.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer l1.Release()
	if _, err := AcquireNamed(dir, "daemon.lock"); err == nil {
		t.Fatal("second AcquireNamed succeeded, want error")
	}
}

func TestReleaseAllowsReacquire(t *testing.T) {
	dir := t.TempDir()
	l1, err := AcquireNamed(dir, "daemon.lock")
	if err != nil {
		t.Fatal(err)
	}
	l1.Release()
	l2, err := AcquireNamed(dir, "daemon.lock")
	if err != nil {
		t.Fatalf("reacquire after Release: %v", err)
	}
	l2.Release()
}

func TestDistinctNamesDoNotCollide(t *testing.T) {
	dir := t.TempDir()
	first, err := AcquireNamed(dir, "one.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	second, err := AcquireNamed(dir, "two.lock")
	if err != nil {
		t.Fatalf("second name refused: %v", err)
	}
	second.Release()
}
