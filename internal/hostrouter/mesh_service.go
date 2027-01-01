package hostrouter

import (
	"context"
	_ "embed"
	"strings"
	"time"
)

//go:embed codebay-mesh.service
var meshUserService string

// PrepareMeshService uses only an established master. Never change login
// policy, start a second owner or overwrite a user-provided unit.
func (r *Router) PrepareMeshService(ctx context.Context, host string, attempt uint64) bool {
	if r.opts.DialHost != nil {
		return false
	}
	st, err := r.StatusOf(host)
	if err != nil || !st.Connected || st.Disabled || st.Attempt != attempt {
		return false
	}
	job, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	out, err := r.sshOutput(job, host, readSSHConfig(r.opts.Settings), meshServiceScript())
	return err == nil && strings.Contains(out, "MESH_SERVICE_ENABLED")
}
func meshServiceScript() string {
	return `set -e
export XDG_RUNTIME_DIR=/run/user/$(id -u)
test -f "$HOME/.codebay/data/codebay-go/mesh.json"
test -x "$HOME/.codebay/codebay-go"
test -S "$XDG_RUNTIME_DIR/bus"
command -v systemctl >/dev/null
test "$(loginctl show-user "$(id -u)" -p Linger --value)" = yes
umask 077
dir="$HOME/.config/systemd/user"
unit="$dir/codebay-mesh.service"
mkdir -p "$dir"
if [ ! -e "$unit" ] && [ ! -L "$unit" ]; then
  tmp=$(mktemp "$dir/.mesh-unit-XXXXXX")
  trap 'rm -f "$tmp"' EXIT
  printf '%s' ` + shellQuote(meshUserService) + ` > "$tmp"
  ln "$tmp" "$unit"
  systemctl --user daemon-reload
fi
test ! -L "$unit"
test "$(cat "$unit")" = ` + shellQuote(strings.TrimSpace(meshUserService)) + `
systemctl --user is-enabled --quiet codebay-mesh.service || systemctl --user enable codebay-mesh.service
echo MESH_SERVICE_ENABLED`
}
