package bilicontext

import (
	"context"
	"path/filepath"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsqlite"
)

// Turn identifies one prompt interval in the provider's own session clock.
type Turn struct {
	Session    string
	Start, End int64
}

type Reading struct {
	Input, Output uint64
}

// ReadTurns only reads completed upstream samples. Never substitute a
// session-wide aggregate, an earlier turn, or an Antigravity worker request.
func (m *Manager) ReadTurns(ctx context.Context, turns []Turn) map[Turn]Reading {
	if len(turns) == 0 {
		return nil
	}
	path := filepath.Join(m.xdgDataHome(), "billion-context", "sessions", "index.db")
	if !isRegularFile(path) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	db, err := agentsqlite.OpenReadOnly(ctx, path)
	if err != nil {
		return nil
	}
	defer db.Close()
	out := make(map[Turn]Reading)
	for _, turn := range turns {
		if turn.Session == "" || turn.Start <= 0 || turn.End < turn.Start {
			continue
		}
		rows, err := db.Query(ctx, `SELECT json_extract(payload,'$.s.input') AS input,
 json_extract(payload,'$.s.output') AS output FROM egress_usage
 WHERE session_id=? AND row_type='S' AND at BETWEEN ? AND ?
 AND coalesce(json_extract(payload,'$.model'),'')!='gemini-flash-worker-agy'
 ORDER BY op_seq DESC LIMIT 1`, turn.Session, turn.Start, turn.End)
		if err != nil {
			break
		}
		if len(rows) == 0 {
			continue
		}
		input := agentsqlite.Int64(rows[0], "input")
		output := agentsqlite.Int64(rows[0], "output")
		if input > 0 && output >= 0 {
			out[turn] = Reading{Input: uint64(input), Output: uint64(output)}
		}
	}
	return out
}
