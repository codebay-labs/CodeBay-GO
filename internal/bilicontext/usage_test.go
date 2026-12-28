package bilicontext

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestReadTurnsScope(t *testing.T) {
	m := NewManager(t.TempDir())
	ctx := context.Background()
	turn := Turn{Session: "main", Start: 100, End: 200}
	other := Turn{Session: "main", Start: 300, End: 400}
	if got := m.ReadTurns(ctx, []Turn{turn}); len(got) != 0 {
		t.Fatal("missing store must be optional")
	}
	dir := filepath.Join(m.xdgDataHome(), "billion-context", "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE egress_usage(session_id TEXT,op_seq INTEGER,row_type TEXT,at INTEGER,payload TEXT,PRIMARY KEY(session_id,op_seq));
 INSERT INTO egress_usage VALUES
 ('main',1,'S',99,'{"s":{"input":70}}'),
 ('main',2,'S',100,'{"s":{"input":80}}'),
 ('main',3,'S',165,'{"s":{"input":122251,"output":1859,"cached":121344}}'),
 ('main',4,'S',180,'{"model":"gemini-flash-worker-agy","s":{"input":400}}'),
 ('main',5,'F',199,'{"s":{"input":500}}'),
 ('main',6,'S',201,'{"s":{"input":600}}'),
 ('other',7,'S',200,'{"s":{"input":700}}')`); err != nil {
		t.Fatal(err)
	}
	got := m.ReadTurns(ctx, []Turn{turn, other})
	if len(got) != 1 || got[turn] != (Reading{122251, 1859}) {
		t.Fatalf("readings = %+v", got)
	}
}

func TestAntigravityLauncherWindows(t *testing.T) {
	for _, custom := range []bool{false, true} {
		m, _, _ := seedFakeBiliManager(t, t.TempDir(), t.TempDir(), false, false)
		defer m.Close()
		start := m.startProxyFn
		var env []string
		m.startProxyFn = func(ctx context.Context, rt RuntimeInfo, e []string) (string, int, func(), error) {
			env = append([]string(nil), e...)
			return start(ctx, rt, e)
		}
		base := []string{"HOME=" + t.TempDir()}
		want := 1048576
		if custom {
			base = append(base, `BILI_LAUNCHER_MODEL_WINDOWS={"gemini-pro-orchestrator-neon":524288,"other":8192}`)
			want = 524288
		}
		if _, err := m.EnsureRunning(context.Background(), base, nil); err != nil {
			t.Fatal(err)
		}
		raw, _ := envLookup(env, "BILI_LAUNCHER_MODEL_WINDOWS")
		var windows map[string]int
		if json.Unmarshal([]byte(raw), &windows) != nil || windows["gemini-pro-orchestrator-neon"] != want || windows["gemini-flash-worker-agy"] != 1048576 || custom && windows["other"] != 8192 {
			t.Fatalf("model windows = %v", windows)
		}
	}
}
