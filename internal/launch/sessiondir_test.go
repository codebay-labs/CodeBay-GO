package launch

import "testing"

func TestOMPSessionSlug(t *testing.T) {
	m := Machine{GOOS: "darwin", Home: "/home/test", Env: Env{"TMPDIR": "/var/folders/t/"}}
	tests := []struct{ cwd, want string }{
		{"/home/test/Work/My App", "-Work-My App"},
		{"/home/test", "-"},
		{"/var/folders/t/build", "-tmp-build"},
		{"/opt/src/app", "--opt-src-app--"},
	}
	for _, tc := range tests {
		if got := ompSessionSlug(tc.cwd, m); got != tc.want {
			t.Errorf("ompSessionSlug(%q) = %q, want %q", tc.cwd, got, tc.want)
		}
	}
}

func TestPiSessionSlug(t *testing.T) {
	m := Machine{GOOS: "darwin", Home: "/home/test", Env: Env{}}
	if got := piSessionSlug("/home/test/Work/My App", m); got != "--home-test-Work-My App--" {
		t.Errorf("got %q", got)
	}
	if got := piSessionSlug("/opt/src/app", m); got != "--opt-src-app--" {
		t.Errorf("got %q", got)
	}
}

func TestSessionDirectoryIsOneRuleForLaunchAndIndex(t *testing.T) {
	m := Machine{GOOS: "darwin", Home: "/home/test", Env: Env{}}
	if got := SessionDirectory(OMP, "/store", "/home/test/Work/My App", m); got != "/store/-Work-My App" {
		t.Errorf("omp: %q", got)
	}
	if got := SessionDirectory(Pi, "/store", "/opt/app", m); got != "/store/--opt-app--" {
		t.Errorf("pi: %q", got)
	}
	if got := SessionDirectory(Claude, "/store", "/opt/app", m); got != "" {
		t.Errorf("claude: %q", got)
	}
}
