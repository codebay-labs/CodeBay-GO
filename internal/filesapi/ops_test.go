package filesapi

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func params(t *testing.T, v any) json.RawMessage {
	t.Helper()
	body, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestWriteOpsRoundTrip(t *testing.T) {
	service, root := newService(t)
	ctx := context.Background()
	if _, err := service.Mkdir(ctx, params(t, map[string]string{"directory": root, "path": "d"})); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Copy(ctx, params(t, map[string]string{"directory": root, "from": "a.txt", "to": "d/c.txt"})); err != nil {
		t.Fatal(err)
	}
	got, err := service.Stat(ctx, params(t, map[string]string{"directory": root, "path": "d/c.txt"}))
	if err != nil {
		t.Fatal(err)
	}
	if got.(files.Info).Name != "c.txt" {
		t.Fatalf("stat = %+v", got)
	}
	if _, err := service.Rename(ctx, params(t, map[string]string{"directory": root, "from": "d/c.txt", "to": "d/e.txt"})); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Remove(ctx, params(t, map[string]string{"directory": root, "path": "d"})); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "d")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("folder survived: %v", err)
	}
}

func TestStatNotFoundCode(t *testing.T) {
	service, root := newService(t)
	_, err := service.Stat(context.Background(), params(t, map[string]string{"directory": root, "path": "gone.txt"}))
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != protocol.CodeNotFound {
		t.Fatalf("stat missing = %v, want not_found", err)
	}
}

func TestRemoveRejectsEscapingPath(t *testing.T) {
	service, root := newService(t)
	_, err := service.Remove(context.Background(), params(t, map[string]string{"directory": root, "path": "../x"}))
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidParams {
		t.Fatalf("escape remove = %v, want invalid_params", err)
	}
}

func TestRenameRefusesOverwriteCode(t *testing.T) {
	service, root := newService(t)
	if err := os.WriteFile(filepath.Join(root, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := service.Rename(context.Background(), params(t, map[string]string{"directory": root, "from": "a.txt", "to": "b.txt"}))
	var pe *protocol.Error
	if !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidParams {
		t.Fatalf("overwrite rename = %v, want invalid_params", err)
	}
}
