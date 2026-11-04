// Package settings owns settings.json: the preference tree every CodeBay client
// shares. The tree stays a map so keys this side does not know survive a write;
// known keys are type-checked and defaulted the way the Swift decoder does.
package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/codebay-labs/codebay-go/internal/paths"
)

var (
	// ErrCorrupt marks a file this side cannot read. It is never overwritten.
	ErrCorrupt = errors.New("settings: corrupt file")
	// ErrInvalid marks a value the caller supplied, such as a patch of the wrong type.
	ErrInvalid = errors.New("settings: invalid value")
	// ErrUnknownMigration marks a name outside the three migrations the client owns.
	ErrUnknownMigration = errors.New("settings: unknown migration")
)

// migrationMarkers are the one-time migrations the Swift client runs and records.
var migrationMarkers = []string{
	"agentOptInMigrated",
	"sidePanelWidthMigrated",
	"terminalLineHeightMigrated",
}

// Document is one settings tree as the control plane sees it.
type Document struct {
	// Values is the whole tree: known keys defaulted, unknown keys untouched.
	Values map[string]any
	// MissingMigrations names the markers the file does not carry, in a fixed order.
	MissingMigrations []string
}

// NeedsClientMigration reports whether a client still owes the file a migration.
func (d Document) NeedsClientMigration() bool { return len(d.MissingMigrations) > 0 }

// DefaultPath is the settings.json every CodeBay client opens.
func DefaultPath() string { return paths.SettingsFile() }

// DecodeObject decodes one JSON object, keeping numbers as written so a value
// this side does not know round-trips without drifting.
func DecodeObject(data []byte) (map[string]any, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("empty document")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data after the document")
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("want a JSON object")
	}
	return object, nil
}

// mergePatch applies RFC 7386 to dst: null removes, an object merges, anything
// else replaces. A removed key that has a default comes back at its default.
func mergePatch(dst, patch map[string]any) map[string]any {
	for key, value := range patch {
		if value == nil {
			delete(dst, key)
			continue
		}
		nested, ok := value.(map[string]any)
		if !ok {
			dst[key] = value
			continue
		}
		current, ok := dst[key].(map[string]any)
		if !ok {
			current = map[string]any{}
		}
		dst[key] = mergePatch(current, nested)
	}
	return dst
}

// missingMigrations reports which markers the tree does not carry: only the
// client knows whether a missing one already ran.
func missingMigrations(values map[string]any) []string {
	missing := make([]string, 0, len(migrationMarkers))
	for _, name := range migrationMarkers {
		if value, ok := values[name]; !ok || value == nil {
			missing = append(missing, name)
		}
	}
	return missing
}

func isMarker(name string) bool {
	for _, marker := range migrationMarkers {
		if marker == name {
			return true
		}
	}
	return false
}

// checkMarkerPatch refuses the markers outright: MarkMigrated is their only writer.
func checkMarkerPatch(patch map[string]any) error {
	for _, name := range migrationMarkers {
		if _, ok := patch[name]; ok {
			return fmt.Errorf("%w: %s is recorded through MarkMigrated, not patched", ErrInvalid, name)
		}
	}
	return nil
}
