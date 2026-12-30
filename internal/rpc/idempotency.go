package rpc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// IdempotencyTTL is how long a completed write result stays replayable across
// daemon restarts.
const IdempotencyTTL = 24 * time.Hour

const (
	idemStateInFlight       = "in_flight"
	idemStateSucceeded      = "succeeded"
	idemStateFailedTerminal = "failed_terminal"
)

type idempotencyKeyContextKey struct{}

// IdempotencyKeyFromContext returns the write-operation deduplication key
// extracted from the request envelope or top-level params.
func IdempotencyKeyFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	key, _ := ctx.Value(idempotencyKeyContextKey{}).(string)
	return key
}

// ExtractIdempotencyKeyFromParams supports clients that put idempotency_key at
// the top level of the params object instead of the request envelope. The field
// is always removed from the returned params so canonical hashing ignores it;
// a non-string value is rejected as invalid params. present reports that the
// key existed even when its value was empty, so callers can detect conflicts
// with the envelope key.
func ExtractIdempotencyKeyFromParams(params json.RawMessage) (key string, stripped json.RawMessage, present bool, err error) {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", params, false, nil
	}
	var obj map[string]json.RawMessage
	if jerr := json.Unmarshal(trimmed, &obj); jerr != nil {
		return "", params, false, nil
	}
	rawKey, exists := obj["idempotency_key"]
	if !exists {
		return "", params, false, nil
	}
	trimmedKey := bytes.TrimSpace(rawKey)
	if len(trimmedKey) == 0 || trimmedKey[0] != '"' {
		// Covers null, numbers, booleans, arrays and objects: only a JSON
		// string is a valid idempotency key.
		return "", params, true, protocol.Errorf(protocol.CodeInvalidParams,
			"params.idempotency_key must be a string")
	}
	var value string
	if jerr := json.Unmarshal(rawKey, &value); jerr != nil {
		return "", params, true, protocol.Errorf(protocol.CodeInvalidParams,
			"params.idempotency_key must be a string")
	}
	delete(obj, "idempotency_key")
	clean, err := json.Marshal(obj)
	if err != nil {
		return "", params, true, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	return strings.TrimSpace(value), clean, true, nil
}

// IdempotencyStore is the SQLite-backed write-operation idempotency ledger.
type IdempotencyStore struct {
	db  *sql.DB
	ttl time.Duration
	now func() time.Time
}

type idemRecord struct {
	paramsHash   string
	state        string
	responseJSON string
	errorCode    string
	errorMessage string
	expiresAt    int64
}

// OpenIdempotencyStore opens the ledger at path with the default 24h TTL and
// removes in-flight rows orphaned by a previous daemon process.
func OpenIdempotencyStore(path string) (*IdempotencyStore, error) {
	return OpenIdempotencyStoreWithTTL(path, IdempotencyTTL)
}

// OpenIdempotencyStoreWithTTL opens the ledger with an explicit retention TTL.
func OpenIdempotencyStoreWithTTL(path string, ttl time.Duration) (*IdempotencyStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("rpc: empty idempotency database path")
	}
	if ttl <= 0 {
		ttl = IdempotencyTTL
	}
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		if dir := filepath.Dir(path); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, fmt.Errorf("rpc: create idempotency dir: %w", err)
			}
		}
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	if strings.HasPrefix(path, "file:") {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		dsn = path + sep + "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	} else if path == ":memory:" {
		dsn = "file::memory:?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := initIdempotencySchema(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	store := &IdempotencyStore{db: db, ttl: ttl, now: time.Now}
	if err := store.recoverOnOpen(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		for _, name := range []string{path, path + "-wal", path + "-shm"} {
			_ = os.Chmod(name, 0o600)
		}
	}
	return store, nil
}

func initIdempotencySchema(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS rpc_idempotency (
			caller_id TEXT NOT NULL,
			method TEXT NOT NULL,
			idempotency_key TEXT NOT NULL,
			params_hash TEXT NOT NULL,
			state TEXT NOT NULL,
			response_json TEXT NOT NULL DEFAULT '',
			error_code TEXT NOT NULL DEFAULT '',
			error_message TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			PRIMARY KEY (caller_id, method, idempotency_key)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_rpc_idempotency_expires_at ON rpc_idempotency(expires_at)`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("rpc: init idempotency schema: %w", err)
		}
	}
	return nil
}

// recoverOnOpen clears in-flight rows left by a dead process and purges expired
// entries, so a restart neither blocks retries nor keeps stale results forever.
func (s *IdempotencyStore) recoverOnOpen() error {
	if _, err := s.db.Exec(`DELETE FROM rpc_idempotency WHERE state = ?`, idemStateInFlight); err != nil {
		return fmt.Errorf("rpc: clear orphaned in-flight rows: %w", err)
	}
	_, err := s.db.Exec(`DELETE FROM rpc_idempotency WHERE expires_at <= ?`, s.nowMillis())
	return err
}

// Close releases the underlying database handle.
func (s *IdempotencyStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// PurgeExpired removes ledger rows past their TTL and returns how many went.
func (s *IdempotencyStore) PurgeExpired() (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	res, err := s.db.Exec(`DELETE FROM rpc_idempotency WHERE expires_at <= ?`, s.nowMillis())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *IdempotencyStore) nowMillis() int64 { return s.now().UnixMilli() }

func (s *IdempotencyStore) ttlMillis() int64 {
	ttl := s.ttl
	if ttl <= 0 {
		ttl = IdempotencyTTL
	}
	return ttl.Milliseconds()
}

// claim atomically reserves (callerID, method, key). It returns an existing
// live record when the key is already known, or claimed=true when the caller
// now owns a fresh in-flight row.
func (s *IdempotencyStore) claim(callerID, method, key, paramsHash string, now time.Time) (existing *idemRecord, claimed bool, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	nowMs := now.UnixMilli()
	var rec idemRecord
	scanErr := tx.QueryRow(`SELECT params_hash, state, response_json, error_code, error_message, expires_at
		FROM rpc_idempotency WHERE caller_id=? AND method=? AND idempotency_key=?`,
		callerID, method, key).Scan(&rec.paramsHash, &rec.state, &rec.responseJSON, &rec.errorCode, &rec.errorMessage, &rec.expiresAt)
	if scanErr != nil && !errors.Is(scanErr, sql.ErrNoRows) {
		err = scanErr
		return nil, false, err
	}
	if scanErr == nil && rec.expiresAt > nowMs {
		if err = tx.Commit(); err != nil {
			return nil, false, err
		}
		return &rec, false, nil
	}
	if scanErr == nil {
		if _, err = tx.Exec(`DELETE FROM rpc_idempotency WHERE caller_id=? AND method=? AND idempotency_key=?`,
			callerID, method, key); err != nil {
			return nil, false, err
		}
	}
	expires := nowMs + s.ttlMillis()
	if _, err = tx.Exec(`INSERT INTO rpc_idempotency
		(caller_id, method, idempotency_key, params_hash, state, response_json, error_code, error_message, created_at, updated_at, expires_at)
		VALUES (?, ?, ?, ?, ?, '', '', '', ?, ?, ?)`,
		callerID, method, key, paramsHash, idemStateInFlight, nowMs, nowMs, expires); err != nil {
		return nil, false, err
	}
	if err = tx.Commit(); err != nil {
		return nil, false, err
	}
	return nil, true, nil
}

func (s *IdempotencyStore) finishSucceeded(callerID, method, key, responseJSON string, now time.Time) error {
	nowMs := now.UnixMilli()
	_, err := s.db.Exec(`UPDATE rpc_idempotency SET state=?, response_json=?, error_code='', error_message='', updated_at=?, expires_at=?
		WHERE caller_id=? AND method=? AND idempotency_key=? AND state=?`,
		idemStateSucceeded, responseJSON, nowMs, nowMs+s.ttlMillis(), callerID, method, key, idemStateInFlight)
	return err
}

func (s *IdempotencyStore) finishFailedTerminal(callerID, method, key, code, message, responseJSON string, now time.Time) error {
	nowMs := now.UnixMilli()
	_, err := s.db.Exec(`UPDATE rpc_idempotency SET state=?, response_json=?, error_code=?, error_message=?, updated_at=?, expires_at=?
		WHERE caller_id=? AND method=? AND idempotency_key=? AND state=?`,
		idemStateFailedTerminal, responseJSON, code, message, nowMs, nowMs+s.ttlMillis(), callerID, method, key, idemStateInFlight)
	return err
}

func (s *IdempotencyStore) release(callerID, method, key string) error {
	_, err := s.db.Exec(`DELETE FROM rpc_idempotency WHERE caller_id=? AND method=? AND idempotency_key=? AND state=?`,
		callerID, method, key, idemStateInFlight)
	return err
}

// callerIDFor derives the idempotency partition key from the authoritative
// caller context written by AuthMiddleware.
func callerIDFor(caller *protocol.CallerContext) string {
	if caller == nil {
		return ""
	}
	switch caller.Kind {
	case protocol.CallerLocalIPC:
		return "local-ipc"
	case protocol.CallerOptionalToken:
		return "optional-token"
	case protocol.CallerPairedDevice:
		if caller.DeviceID == "" {
			return ""
		}
		return "device:" + caller.DeviceID
	}
	return ""
}

// IdempotencyMiddleware deduplicates mutating RPCs by (caller, method,
// idempotency_key). It must run after AuthMiddleware so unauthenticated calls
// can never write to the ledger and paired-device callers use authoritative
// identity. Paired devices are required to supply a key for non-idempotent
// mutating methods.
func IdempotencyMiddleware(reg *Registry, store *IdempotencyStore, now func() time.Time) Middleware {
	return func(next Handler) Handler {
		return func(ctx context.Context, params json.RawMessage) (any, error) {
			method := MethodFromContext(ctx)
			meta, _ := reg.MethodMeta(method)
			// Read-only methods must never touch the idempotency ledger: a
			// single HTTP request can issue several read RPCs with the same
			// transport-level key, and caching their responses would both
			// cause false conflicts and pollute the write ledger.
			if !meta.Mutating {
				return next(ctx, params)
			}
			if store == nil {
				return nil, protocol.Errorf(protocol.CodeInternal, "idempotency store is unavailable")
			}
			clock := now
			if clock == nil {
				clock = time.Now
			}
			caller, _ := protocol.CallerFromContext(ctx)
			key := strings.TrimSpace(IdempotencyKeyFromContext(ctx))
			if key == "" {
				if caller != nil && caller.Kind == protocol.CallerPairedDevice && meta.Mutating && !meta.Idempotent {
					return nil, protocol.Errorf(protocol.CodeInvalidParams,
						"idempotency_key is required for mutating method %q from a paired device", method)
				}
				return next(ctx, params)
			}
			callerID := callerIDFor(caller)
			if callerID == "" {
				return nil, protocol.Errorf(protocol.CodeUnauthorized, "caller context is missing")
			}
			hash := canonicalParamsHash(params)
			existing, claimed, err := store.claim(callerID, method, key, hash, clock())
			if err != nil {
				return nil, protocol.Errorf(protocol.CodeInternal, "idempotency store failure: %v", err)
			}
			if !claimed {
				if existing.paramsHash != hash {
					return nil, protocol.Errorf(protocol.CodeIdempotencyConflict,
						"idempotency_key %q was already used with different parameters", key)
				}
				switch existing.state {
				case idemStateSucceeded:
					response := strings.TrimSpace(existing.responseJSON)
					if response == "" || response == "null" {
						// Preserve the wire shape of a handler that returned no
						// result: an absent "result" field instead of null.
						return nil, nil
					}
					return json.RawMessage(response), nil
				case idemStateFailedTerminal:
					if replay := failedTerminalError(existing); replay != nil {
						return nil, replay
					}
					code := existing.errorCode
					if code == "" {
						code = protocol.CodeInternal
					}
					return nil, &protocol.Error{Code: code, Message: existing.errorMessage}
				default:
					return nil, protocol.Errorf(protocol.CodeInProgress,
						"a request with idempotency_key %q is already in progress", key)
				}
			}
			result, callErr, panicked := runIdempotentHandler(next, ctx, params)
			if panicked {
				_ = store.release(callerID, method, key)
				return nil, protocol.Errorf(protocol.CodeInternal, "handler panic: %v", callErr)
			}
			if callErr == nil {
				encoded, mErr := json.Marshal(result)
				if mErr != nil {
					_ = store.release(callerID, method, key)
					return nil, protocol.Errorf(protocol.CodeInternal, "encode idempotent result: %v", mErr)
				}
				if finishErr := store.finishSucceeded(callerID, method, key, string(encoded), clock()); finishErr != nil {
					_ = store.release(callerID, method, key)
					return nil, protocol.Errorf(protocol.CodeInternal, "idempotency store failure: %v", finishErr)
				}
				return result, nil
			}
			if retryableIdempotencyError(callErr) {
				_ = store.release(callerID, method, key)
				return nil, callErr
			}
			code, message := protocol.CodeInternal, callErr.Error()
			var coded *protocol.Error
			if errors.As(callErr, &coded) {
				code, message = coded.Code, coded.Message
			}
			responseJSON := failedTerminalResponseJSON(callErr, code, message)
			if finishErr := store.finishFailedTerminal(callerID, method, key, code, message, responseJSON, clock()); finishErr != nil {
				// A failed terminal write must not leave the key parked in
				// in_flight until recovery; release it so the client can retry.
				_ = store.release(callerID, method, key)
				return nil, protocol.Errorf(protocol.CodeInternal, "idempotency store failure: %v", finishErr)
			}
			return nil, callErr
		}
	}
}

func failedTerminalResponseJSON(err error, code, message string) string {
	payload := &protocol.Error{Code: code, Message: message}
	var coded *protocol.Error
	if errors.As(err, &coded) {
		payload = coded
	}
	encoded, mErr := json.Marshal(payload)
	if mErr != nil {
		return ""
	}
	return string(encoded)
}

func failedTerminalError(rec *idemRecord) *protocol.Error {
	if rec == nil {
		return nil
	}
	response := strings.TrimSpace(rec.responseJSON)
	if response == "" {
		return nil
	}
	var replay protocol.Error
	if err := json.Unmarshal([]byte(response), &replay); err != nil || replay.Code == "" {
		return nil
	}
	return &replay
}

func runIdempotentHandler(next Handler, ctx context.Context, params json.RawMessage) (result any, err error, panicked bool) {
	defer func() {
		if p := recover(); p != nil {
			panicked = true
			err = fmt.Errorf("handler panic: %v", p)
		}
	}()
	result, err = next(ctx, params)
	return result, err, false
}

// retryableIdempotencyError reports whether an outcome must release the
// in-flight marker so the client can safely retry the same key.
func retryableIdempotencyError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var coded *protocol.Error
	if errors.As(err, &coded) {
		switch coded.Code {
		case protocol.CodeInternal, protocol.CodeTimeout, protocol.CodeBusy, protocol.CodeHostUnavailable:
			return true
		}
		return false
	}
	// Uncoded errors become "internal" on the wire, which is retryable.
	return true
}

func canonicalParamsHash(params json.RawMessage) string {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return sha256Hex([]byte("null"))
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return sha256Hex(trimmed)
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return sha256Hex(trimmed)
	}
	return sha256Hex(canonical)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
