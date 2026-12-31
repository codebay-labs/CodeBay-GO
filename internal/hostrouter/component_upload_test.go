package hostrouter

import (
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestComponentUploadRequiresVerifiedChecksumAndNeverBlindRetries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	for _, tc := range []struct {
		mode                    string
		wantUpload, wantInstall bool
		wantErr                 string
	}{
		{"temp-probe-failed", false, false, "check staged remote component"},
		{"postverify-mismatch", true, false, "checksum mismatch"},
		{"lost-ack", true, true, ""},
		{"already-staged", false, true, ""},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			root := t.TempDir()
			res := filepath.Join(root, "resources")
			if e := os.Mkdir(res, 0700); e != nil {
				t.Fatal(e)
			}
			payload := []byte("fixture compressed component")
			if e := os.WriteFile(filepath.Join(res, "codebay-linux.xz"), payload, 0600); e != nil {
				t.Fatal(e)
			}
			if e := os.WriteFile(filepath.Join(res, "codebay-linux.sha256"), []byte(strings.Repeat("a", 64)+"\n"), 0600); e != nil {
				t.Fatal(e)
			}
			compressed := fmt.Sprintf("%x", sha256.Sum256(payload))
			old := strings.Repeat("b", 64)
			marker := filepath.Join(root, "uploaded")
			install := filepath.Join(root, "installed")
			script := fmt.Sprintf(`#!/bin/sh
for a in "$@"; do cmd="$a"; done
case "$cmd" in
  *'uname -m'*) printf 'x86_64\nCODEBAY_SSH_DONE\n' ;;
  *'CODEBAY_STAGE_CREATED'*) echo CODEBAY_STAGE_CREATED ;;
  *'CODEBAY_STAGE_CLEAN'*) echo CODEBAY_STAGE_CLEAN ;;
  *'CODEBAY_STAGE_DONE'*) echo 'CODEBAY_STAGE MISSING'; echo CODEBAY_STAGE_DONE ;;
  *'xz -dc'*) echo installed >> %s; echo INSTALLED ;;
  *'sha256sum'*'/tmp/codebay-install.xz'*|*'sha256sum'*'/tmp/.codebay-install-'*'/component.xz'*)
    if [ "$MODE" = temp-probe-failed ]; then echo 'fixture checksum timeout' >&2; exit 255; fi
    if [ "$MODE" = already-staged ]; then echo %s
    elif [ -f %s ]; then
       if [ "$MODE" = postverify-mismatch ]; then echo %s; else echo %s; fi
    else echo MISSING; fi
    echo CODEBAY_SHA_DONE ;;
  *'sha256sum'*) echo %s; echo CODEBAY_SHA_DONE ;;
  *) exit 254 ;;
esac
`, shellQuote(install), shellQuote(compressed), shellQuote(marker), shellQuote(old), shellQuote(compressed), shellQuote(old))
			if e := os.WriteFile(filepath.Join(root, "ssh"), []byte(script), 0700); e != nil {
				t.Fatal(e)
			}
			scp := "#!/bin/sh\necho uploaded >> " + shellQuote(marker) + "\nif [ \"$MODE\" = lost-ack ]; then exit 255; fi\nexit 0\n"
			if e := os.WriteFile(filepath.Join(root, "scp"), []byte(scp), 0700); e != nil {
				t.Fatal(e)
			}
			t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("MODE", tc.mode)
			t.Chdir(root)
			r := New(Options{PulseInterval: -1})
			defer r.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var steps []string
			_, installed, e := r.ensureRemoteDaemonBinary(ctx, "fixture", sshConfig{}, 0, func(p protocol.HostProgress) { steps = append(steps, p.Step) })
			if tc.wantErr != "" {
				if e == nil || !strings.Contains(e.Error(), tc.wantErr) {
					t.Fatalf("err=%v", e)
				}
			} else if e != nil || !installed {
				t.Fatalf("install=%t err=%v", installed, e)
			}
			uploadData, _ := os.ReadFile(marker)
			installData, _ := os.ReadFile(install)
			if (len(uploadData) > 0) != tc.wantUpload || strings.Count(string(uploadData), "uploaded") > 1 {
				t.Fatalf("upload calls=%q", uploadData)
			}
			if (len(installData) > 0) != tc.wantInstall {
				t.Fatalf("install calls=%q", installData)
			}
			if tc.wantUpload && !strings.Contains(strings.Join(steps, "|"), "uploading component|verifying component") {
				t.Fatalf("progress=%v", steps)
			}
		})
	}
}
