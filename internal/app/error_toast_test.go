package app

import (
	"os"
	"testing"

	"github.com/egoist/mygo/ui"
)

// An error must not block the page: the toast viewport lets clicks through,
// and its close button dismisses it without touching anything else.
func TestErrorToastDoesNotBlockPage(t *testing.T) {
	a := &App{palette: Light()}
	a.err = "扫描会话失败：boom"
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Button(c, "背景按钮")
		a.errorToasts(c)
	}, 800, 600)
	tt.Frame()
	if a.err != "" {
		t.Fatalf("error line not consumed: %q", a.err)
	}
	if _, ok := tt.Find("扫描会话失败"); !ok {
		t.Fatal("toast title missing")
	}
	if _, ok := tt.Find("boom"); !ok {
		t.Fatal("toast description missing")
	}
	if err := tt.Click("背景按钮"); err != nil {
		t.Fatalf("page click blocked by toast: %v", err)
	}
	tt.Frame()
	if err := os.WriteFile("/tmp/codebay-toast.png", pngBytes(tt.Image()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("关闭"); err != nil {
		t.Fatalf("close button: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("扫描会话失败"); ok {
		t.Fatal("toast survived its close button")
	}
}
