package gitwriteapi

import (
	"os"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/giteditor"
)

// TestMain doubles as the editor git runs during an interactive rebase: the
// rebase points GIT_SEQUENCE_EDITOR and GIT_EDITOR at this test binary, whose
// hidden arguments write the todo and the replacement messages into place.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "--git-") {
		os.Exit(giteditor.Run(os.Args[1:], os.Environ()))
	}
	os.Exit(m.Run())
}
