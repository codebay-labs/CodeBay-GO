package lock

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DaemonOwner holds the data-directory writer lock and the previous runtime
// locks. Socket names are transport addresses, not separate data stores.
// AcquireDaemonOwner must run before opening any persistent service.
type DaemonOwner struct{ handles []*Handle }

func AcquireDaemonOwner(dataDir, runtimeDir, socket string) (*DaemonOwner, error) {
	owner := &DaemonOwner{}
	acquire := func(dir, name string) error {
		h, err := AcquireNamed(dir, name)
		if err != nil {
			return err
		}
		owner.handles = append(owner.handles, h)
		return nil
	}
	fail := func(err error) (*DaemonOwner, error) {
		owner.Release()
		return nil, fmt.Errorf("daemon writer ownership unavailable: %w", err)
	}
	// OS file locks identify the underlying inode, including symlink aliases.
	// The data-directory lock also protects different runtime directories.
	if err := acquire(dataDir, ".daemon-owner.lock"); err != nil {
		return fail(err)
	}
	// Older daemons know only their runtime lock. Acquire the default and
	// every existing historical build lock before opening the shared data.
	// Distinct data + runtime directories remain independent. A legacy lock
	// in the same runtime namespace cannot reveal which data directory it owns,
	// so we conservatively refuse it rather than risk a second writer.
	if err := acquire(runtimeDir, "daemon.lock"); err != nil {
		return fail(err)
	}
	entries, err := os.ReadDir(runtimeDir)
	if err != nil {
		return fail(err)
	}
	names := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		// Legacy --socket accepted arbitrary basenames, not only daemon-*.
		// RuntimeDir has no other *.lock users; exclude persistent-store locks
		// in case a caller explicitly uses the same directory for both.
		if strings.HasSuffix(name, ".lock") && name != "daemon.lock" && name != ".daemon-owner.lock" && name != "phone-pairing.lock" && name != "install.lock" {
			names[name] = true
		}
	}
	if socket != "" {
		name := strings.TrimSuffix(filepath.Base(socket), ".sock") + ".lock"
		if name != "daemon.lock" {
			names[name] = true
		}
	}
	ordered := make([]string, 0, len(names))
	for name := range names {
		ordered = append(ordered, name)
	}
	sort.Strings(ordered)
	for _, name := range ordered {
		if err := acquire(runtimeDir, name); err != nil {
			return fail(err)
		}
	}
	return owner, nil
}

// Release is called only after daemon services and their data have closed.
func (o *DaemonOwner) Release() {
	for i := len(o.handles) - 1; i >= 0; i-- {
		o.handles[i].Release()
	}
	o.handles = nil
}
