package filesapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func newService(t *testing.T) (*Service, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return New(files.New()), root
}

func TestListSearchRead(t *testing.T) {
	service, root := newService(t)
	body, _ := json.Marshal(map[string]string{"directory": root})
	got, err := service.List(context.Background(), body)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.(files.Tree).Paths) != 1 {
		t.Fatalf("tree %+v", got)
	}
	searchBody, _ := json.Marshal(map[string]string{"directory": root, "query": "hello"})
	matches, err := service.Search(context.Background(), searchBody)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches.(files.Matches).Content) != 1 {
		t.Fatalf("matches %+v", matches)
	}
	readBody, _ := json.Marshal(map[string]string{"directory": root, "path": "a.txt"})
	text, err := service.Read(context.Background(), readBody)
	if err != nil {
		t.Fatal(err)
	}
	if text.(files.Text).Text != "hello\n" {
		t.Fatalf("text %+v", text)
	}
}

func TestReadRejectsEscapingPath(t *testing.T) {
	service, root := newService(t)
	body, _ := json.Marshal(map[string]string{"directory": root, "path": "../x"})
	_, err := service.Read(context.Background(), body)
	if err == nil {
		t.Fatal("expected invalid params")
	}
	var coded *protocol.Error
	if !asError(err, &coded) || coded.Code != protocol.CodeInvalidParams {
		t.Fatalf("err %v", err)
	}
}

// TestReadBase64CarriesWholeBinaryFile proves the payload read answers bytes a
// text head would refuse, and refuses a file past the attachment ceiling.
func TestReadBase64CarriesWholeBinaryFile(t *testing.T) {
	service, root := newService(t)
	raw := []byte{0x89, 'P', 'N', 'G', 0, 1, 2, 3}
	if err := os.WriteFile(filepath.Join(root, "pic.png"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"directory": root, "path": "pic.png", "base64": true})
	got, err := service.Read(context.Background(), body)
	if err != nil {
		t.Fatal(err)
	}
	want := base64.StdEncoding.EncodeToString(raw)
	if got.(files.Text).Data != want {
		t.Fatalf("data = %q, want the whole file base64", got.(files.Text).Data)
	}
	big := make([]byte, files.MaxAttachmentBytes+1)
	if err := os.WriteFile(filepath.Join(root, "big.png"), big, 0o644); err != nil {
		t.Fatal(err)
	}
	body, _ = json.Marshal(map[string]any{"directory": root, "path": "big.png", "base64": true})
	if _, err := service.Read(context.Background(), body); err == nil {
		t.Fatal("a file past the attachment ceiling must refuse the payload read")
	}
}

func asError(err error, target **protocol.Error) bool {
	for err != nil {
		if e, ok := err.(*protocol.Error); ok {
			*target = e
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func TestPreviewBoundsAndErrorCodes(t *testing.T) {
	service, root := newService(t)
	body, _ := json.Marshal(map[string]any{"roots": []string{root}, "path": "a.txt", "line": 1})
	got, err := service.Preview(context.Background(), body)
	if err != nil {
		t.Fatal(err)
	}
	if preview := got.(files.Preview); preview.Kind != "text" || preview.Text != "hello" {
		t.Fatalf("preview %+v", preview)
	}
	escape, _ := json.Marshal(map[string]any{"roots": []string{root}, "path": "../x"})
	var coded *protocol.Error
	if _, err := service.Preview(context.Background(), escape); !asError(err, &coded) || coded.Code != protocol.CodeInvalidParams {
		t.Fatalf("escape err = %v", err)
	}
	missing, _ := json.Marshal(map[string]any{"roots": []string{root}, "path": "missing.txt"})
	coded = nil
	if _, err := service.Preview(context.Background(), missing); !asError(err, &coded) || coded.Code != protocol.CodeNotFound {
		t.Fatalf("missing err = %v", err)
	}
	if _, err := service.Preview(context.Background(), json.RawMessage(`{"path":"a.txt"}`)); !asError(err, &coded) || coded.Code != protocol.CodeInvalidParams {
		t.Fatalf("no roots err = %v", err)
	}
}
