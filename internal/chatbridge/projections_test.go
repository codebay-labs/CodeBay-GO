package chatbridge

import (
	"context"
	"net/http"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestProjectionRateLimit(t *testing.T) {
	m := MobileProjection{Path: "sample", render: func(_ *Server, w http.ResponseWriter, _ *http.Request) { writeError(w, 429, "try later") }}
	ctx := context.Background()
	_, err := m.Run(context.WithValue(ctx, projectionKey{}, projectionContext{&Server{}, ctx}), nil, "")
	if e, ok := err.(*protocol.Error); !ok || e.Code != protocol.CodeBusy || e.Message != "try later" {
		t.Fatal(err)
	}
}
