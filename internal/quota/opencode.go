package quota

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsqlite"
)

func (s *Service) fetchOpenCode(ctx context.Context) ProviderSnapshot {
	snap := ProviderSnapshot{
		ID:        KindOpenCode,
		Kind:      KindOpenCode,
		Name:      "OpenCode",
		Plan:      "Local",
		LoginHint: "opencode auth login",
		UpdatedAt: s.now().Unix(),
	}
	dbPath := s.openCodeDBPath()
	if dbPath == "" {
		snap.Status = StatusNotConfigured
		return snap
	}
	if _, err := os.Stat(dbPath); err != nil {
		snap.Status = StatusNotConfigured
		return snap
	}

	db, err := agentsqlite.OpenReadOnly(ctx, dbPath)
	if err != nil {
		snap.Status = StatusError
		snap.Error = err.Error()
		return snap
	}
	defer db.Close()

	now := s.now()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Unix()
	cut7d := now.AddDate(0, 0, -7).Unix()
	cut30d := now.AddDate(0, 0, -30).Unix()

	type sample struct {
		ts        int64
		model     string
		inTok     int64
		outTok    int64
		cacheRead int64
		costUSD   float64
	}
	var samples []sample

	// OpenCode 1.x `message` table stores role/tokens/cost inside `data` JSON.
	if rows, qerr := db.Query(ctx,
		`SELECT time_created,
		        json_extract(data, '$.modelID') AS model_id,
		        json_extract(data, '$.tokens.input') AS in_tok,
		        json_extract(data, '$.tokens.output') AS out_tok,
		        json_extract(data, '$.tokens.cache.read') AS cache_read,
		        json_extract(data, '$.cost') AS cost
		 FROM message
		 WHERE json_extract(data, '$.role') = 'assistant'`,
	); qerr == nil && len(rows) > 0 {
		for _, r := range rows {
			ts := normalizeUnixSec(agentsqlite.Int64(r, "time_created"))
			if ts < cut30d {
				continue
			}
			samples = append(samples, sample{
				ts:        ts,
				model:     strings.TrimSpace(agentsqlite.Text(r, "model_id")),
				inTok:     agentsqlite.Int64(r, "in_tok"),
				outTok:    agentsqlite.Int64(r, "out_tok"),
				cacheRead: agentsqlite.Int64(r, "cache_read"),
				costUSD:   parseAnyFloat(r["cost"]),
			})
		}
	}

	// OpenCode 2.x `session_message` table stores assistant metrics in `data` JSON.
	if len(samples) == 0 {
		if rows, qerr := db.Query(ctx,
			`SELECT time_created, data FROM session_message WHERE type = 'assistant'`,
		); qerr == nil {
			for _, r := range rows {
				ts := normalizeUnixSec(agentsqlite.Int64(r, "time_created"))
				if ts < cut30d {
					continue
				}
				var payload struct {
					ModelID string `json:"modelID"`
					Model   struct {
						ID string `json:"id"`
					} `json:"model"`
					Cost   float64 `json:"cost"`
					Tokens struct {
						Input  int64 `json:"input"`
						Output int64 `json:"output"`
						Cache  struct {
							Read int64 `json:"read"`
						} `json:"cache"`
					} `json:"tokens"`
				}
				if json.Unmarshal([]byte(agentsqlite.Text(r, "data")), &payload) != nil {
					continue
				}
				model := strings.TrimSpace(payload.ModelID)
				if model == "" {
					model = strings.TrimSpace(payload.Model.ID)
				}
				if payload.Tokens.Input == 0 && payload.Tokens.Output == 0 && payload.Cost == 0 {
					continue
				}
				samples = append(samples, sample{
					ts:        ts,
					model:     model,
					inTok:     payload.Tokens.Input,
					outTok:    payload.Tokens.Output,
					cacheRead: payload.Tokens.Cache.Read,
					costUSD:   payload.Cost,
				})
			}
		}
	}

	aggregate := func(period string, since int64) TokenSummary {
		sum := TokenSummary{Period: period}
		byModel := map[string]*ModelUsage{}
		for _, sp := range samples {
			if sp.ts < since {
				continue
			}
			sum.InputTokens += sp.inTok
			sum.OutputTokens += sp.outTok
			sum.CacheReadTokens += sp.cacheRead
			sum.TotalCostUSD += sp.costUSD
			sum.Messages++
			name := sp.model
			if name == "" {
				name = "unknown"
			}
			entry := byModel[name]
			if entry == nil {
				entry = &ModelUsage{Model: name}
				byModel[name] = entry
			}
			entry.Tokens += sp.inTok + sp.outTok
			entry.CostUSD += sp.costUSD
		}
		models := make([]ModelUsage, 0, len(byModel))
		for _, m := range byModel {
			models = append(models, *m)
		}
		sort.Slice(models, func(i, j int) bool {
			if models[i].CostUSD != models[j].CostUSD {
				return models[i].CostUSD > models[j].CostUSD
			}
			return models[i].Tokens > models[j].Tokens
		})
		if len(models) > 3 {
			models = models[:3]
		}
		sum.TopModels = models
		return sum
	}

	snap.Tokens = map[string]TokenSummary{
		"today": aggregate("today", dayStart),
		"7d":    aggregate("7d", cut7d),
		"30d":   aggregate("30d", cut30d),
	}
	snap.Status = StatusOK
	return snap
}

func (s *Service) openCodeDBPath() string {
	if s.OpenCodeDBPath != "" {
		return s.OpenCodeDBPath
	}
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		return filepath.Join(xdg, "opencode", "opencode.db")
	}
	home := s.homeDir()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "share", "opencode", "opencode.db")
}

func normalizeUnixSec(ts int64) int64 {
	if ts > 1e12 {
		return ts / 1000
	}
	return ts
}
