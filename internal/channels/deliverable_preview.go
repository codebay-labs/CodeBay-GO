package channels

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path"
	"strings"
)

// CapturedFile is an exact, immutable version of a file linked to an Agent
// message. It must not be confused with the source workspace's current file.
type CapturedFile struct {
	Path, Digest, Host, Node string
	CreatedAt                int64
	Data                     []byte
}

var ErrCapturedFileDeleted = errors.New("file was deleted in the captured result")
var ErrCapturedFileMetadataOnly = errors.New("file has only captured metadata")

// capturedPathMatch never falls back to a basename or another message's
// revision. Absolute references can be matched only under the recorded workdir.
// Normalize Windows separators on Linux/Android without consulting their disk.
func capturedPathMatch(raw, dir, relative string) bool {
	normalize := func(v string) string { return strings.ReplaceAll(strings.TrimSpace(v), "\\", "/") }
	raw, dir = normalize(raw), strings.TrimSuffix(normalize(dir), "/")
	if raw == "" || strings.ContainsRune(raw, 0) {
		return false
	}
	for _, part := range strings.Split(raw, "/") {
		if part == ".." {
			return false
		}
	}
	absolute := strings.HasPrefix(raw, "/") || (len(raw) > 2 && raw[1] == ':' && raw[2] == '/')
	if absolute {
		if dir == "" || !strings.HasPrefix(raw, dir+"/") {
			return false
		}
		raw = strings.TrimPrefix(raw, dir+"/")
	}
	return path.Clean(raw) == relative && safeDeliverablePath(relative)
}

// ReadCapturedFile resolves ONLY the exact immutable post-turn revision for
// the requested message and verified scope. A found record with missing bytes
// never silently falls back to a different host or a later live file.
func (s *Store) ReadCapturedFile(channel, topic string, message int64, rawPath string) (CapturedFile, bool, error) {
	var out CapturedFile
	if channel == "" || topic == "" || message <= 0 {
		return out, false, nil
	}
	rows, err := s.db.Query("SELECT payload FROM channel_deliverables WHERE channel_id=? AND topic_id=? AND message_id=? ORDER BY created_at DESC,id DESC LIMIT 8", channel, topic, message)
	if err != nil {
		return out, false, err
	}
	var result Deliverable
	var change DeliverableChange
	found := false
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			rows.Close()
			return out, false, err
		}
		var d Deliverable
		if err = json.Unmarshal([]byte(raw), &d); err != nil {
			rows.Close()
			return out, false, err
		}
		if d.Kind != "turn" {
			continue
		}
		for _, c := range d.Changes {
			if capturedPathMatch(rawPath, d.Workdir, c.Path) {
				result, change, found = d, c, true
				break
			}
		}
		if found {
			break
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, false, err
	}
	if !found {
		return out, false, nil
	}
	out = CapturedFile{Path: change.Path, Digest: change.AfterBlob, Host: result.Host, Node: result.Node, CreatedAt: result.CreatedAt}
	if change.Operation == "deleted" || change.Operation == "delete" || change.Operation == "removed" {
		return out, true, ErrCapturedFileDeleted
	}
	if change.AfterBlob == "" {
		return out, true, ErrCapturedFileMetadataOnly
	}
	for offset := 0; ; {
		p, e := s.ReadDeliverableBlob(channel, topic, result.ID, change.AfterBlob, offset, DeliverableChunkSize)
		if e != nil {
			if errors.Is(e, sql.ErrNoRows) {
				e = ErrDeliverablePartial
			}
			return out, true, e
		}
		if p.Offset != offset || len(out.Data)+len(p.Data) > MaxDeliverableBlob {
			return out, true, ErrDeliverablePartial
		}
		out.Data = append(out.Data, p.Data...)
		if p.Done {
			break
		}
		if p.NextOffset <= offset {
			return out, true, ErrDeliverablePartial
		}
		offset = p.NextOffset
	}
	if deliverableDigest(out.Data) != change.AfterBlob {
		return out, true, ErrDeliverablePartial
	}
	return out, true, nil
}
