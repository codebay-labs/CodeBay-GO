package lock

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDaemonOwnerRejectsLegacyDefaultAndBuildLocks(t *testing.T) {
	for _, name := range []string{"daemon.lock", "daemon-oldbuild.lock", "custom-legacy.lock"} {
		t.Run(name, func(t *testing.T) {
			data, runtime := t.TempDir(), t.TempDir()
			legacy, err := AcquireNamed(runtime, name)
			if err != nil {
				t.Fatal(err)
			}
			if owner, err := AcquireDaemonOwner(data, runtime, filepath.Join(runtime, "daemon-newbuild.sock")); err == nil {
				owner.Release()
				legacy.Release()
				t.Fatal("second writer started while legacy daemon held its lock")
			}
			legacy.Release()
			owner, err := AcquireDaemonOwner(data, runtime, filepath.Join(runtime, "daemon.sock"))
			if err != nil {
				t.Fatalf("failed acquisition leaked an owner lock: %v", err)
			}
			owner.Release()
		})
	}
}

func TestDaemonOwnerDataDirectoryNotSocketIdentity(t *testing.T) {
	data, runtimeA, runtimeB := t.TempDir(), t.TempDir(), t.TempDir()
	first, err := AcquireDaemonOwner(data, runtimeA, filepath.Join(runtimeA, "daemon.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	if owner, err := AcquireDaemonOwner(data, runtimeB, filepath.Join(runtimeB, "daemon-other.sock")); err == nil {
		owner.Release()
		t.Fatal("another socket and runtime directory acquired the same business data")
	}
	// A separate data and runtime namespace remains independent.
	other, err := AcquireDaemonOwner(t.TempDir(), runtimeB, filepath.Join(runtimeB, "daemon.sock"))
	if err != nil {
		t.Fatal(err)
	}
	other.Release()
	first.Release()
	owner, err := AcquireDaemonOwner(data, runtimeB, filepath.Join(runtimeB, "daemon.sock"))
	if err != nil {
		t.Fatalf("writer lock not released: %v", err)
	}
	owner.Release()
}

func TestDaemonOwnerSameDataThroughSymlink(t *testing.T) {
	parent := t.TempDir()
	data := filepath.Join(parent, "data")
	if err := os.Mkdir(data, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(parent, "alias")
	if err := os.Symlink(data, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	runtimeA, runtimeB := t.TempDir(), t.TempDir()
	first, err := AcquireDaemonOwner(data, runtimeA, filepath.Join(runtimeA, "daemon.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	if owner, err := AcquireDaemonOwner(alias, runtimeB, filepath.Join(runtimeB, "daemon.sock")); err == nil {
		owner.Release()
		t.Fatal("symlink alias bypassed the data owner lock")
	}
}
