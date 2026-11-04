package filesapi

import (
	"context"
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
