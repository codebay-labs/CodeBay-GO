# CodeBay-GO command entry points. Everything else is go tooling.

GO ?= go
MYGO_LIB ?= $(HOME)/Library/Caches/mygo/natives/6f385d3221f8c776ba40530db9baf8c71478907897959849896eeb0ddbf16b41/libghostty-vt.dylib
export GOTOOLCHAIN = auto
export MYGO_GHOSTTY_VT ?= $(MYGO_LIB)

.PHONY: run test build render fmt vet cli relay verify-roles

# HELPERS is where `make run` stages the app binary; it is not committed.
HELPERS := $(CURDIR)/.build-helpers

# run builds to a stable path first: the daemon is this same binary started with
# --daemon, and `go run`'s temporary executable disappears with the window.
run:
	@mkdir -p "$(HELPERS)"
	$(GO) build -trimpath -o "$(HELPERS)/codebay" ./cmd/codebay
	"$(HELPERS)/codebay"

# test runs every unit test; the app tests need the terminal library.
test:
	$(GO) test ./...

# build packages the current platform into build/<os>-<arch>/: one binary carries
# both the window and the daemon. The linux daemon rides along xz-compressed so
# a remote project can install its server side (including --vfs-agent) over SSH
# on first connect.
build: resources/codebay-linux.xz resources/codebay-linux-arm64.xz
	$(GO) tool mygo build

# The remote package uses the headless cmd/codebay build role: no window, no
# editor, no language servers. xz -6 beats gzip -9 by ~21% on this binary and
# decompresses with an 8 MiB dictionary. Rebuild when any source is newer.
# -buildvcs=false: the git stamp otherwise changes the binary on every commit,
# so UI-only commits re-uploaded the whole daemon to every server.
LINUX_XZ_STALE := $(shell find cmd internal -name '*.go' -newer resources/codebay-linux.xz 2>/dev/null)
resources/codebay-linux.xz: $(LINUX_XZ_STALE) Makefile mygo.json version.go
	@mkdir -p resources .build-helpers
	GOOS=linux GOARCH=amd64 $(GO) build -tags codebay_headless -trimpath -buildvcs=false -ldflags '-s -w' -o .build-helpers/codebay-linux ./cmd/codebay
	xz -6 -c .build-helpers/codebay-linux > $@
	sha256sum .build-helpers/codebay-linux | cut -d' ' -f1 > resources/codebay-linux.sha256
resources/codebay-linux-arm64.xz: $(LINUX_XZ_STALE) Makefile mygo.json version.go
	@mkdir -p resources .build-helpers
	GOOS=linux GOARCH=arm64 $(GO) build -tags codebay_headless -trimpath -buildvcs=false -ldflags '-s -w' -o .build-helpers/codebay-linux-arm64 ./cmd/codebay
	xz -6 -c .build-helpers/codebay-linux-arm64 > $@
	sha256sum .build-helpers/codebay-linux-arm64 | cut -d' ' -f1 > resources/codebay-linux-arm64.sha256

# Optional standalone client and minimal relay, sharing the product command.
# The legacy executable names remain supported aliases at dispatch time.
cli:
	@mkdir -p "$(HELPERS)/cli"
	$(GO) build -tags codebay_headless -trimpath -o "$(HELPERS)/cli/codebay" ./cmd/codebay
	ln -sf cli/codebay "$(HELPERS)/codebayctl"

relay:
	@mkdir -p "$(HELPERS)/relay"
	$(GO) build -tags codebay_relay -trimpath -o "$(HELPERS)/relay/codebay" ./cmd/codebay
	ln -sf relay/codebay "$(HELPERS)/codebay-relay"

# Assert build roles cannot accidentally link the desktop UI or core daemon
# into the minimal relay. No real services are started.
verify-roles:
	@deps=$$($(GO) list -deps -tags codebay_headless ./cmd/codebay) || exit 1; printf "%s\n" "$$deps" | awk '/github.com\/egoist\/mygo|\/internal\/(app|relaycmd)$$/ { if ($$0 != "github.com/egoist/mygo/netproxy") { bad=1; print } } END { exit bad }'
	@deps=$$($(GO) list -deps -tags codebay_relay ./cmd/codebay) || exit 1; printf "%s\n" "$$deps" | awk '/github.com\/egoist\/mygo|\/internal\/(app|daemoncmd|channels|acpservice|settings)$$/ { bad=1; print } END { exit bad }'
	$(GO) test -tags codebay_headless ./cmd/codebay -run 'TestDaemonFlag|TestWithoutTheFlag|TestCommandRouting' -count=1
	$(GO) build -tags codebay_relay -o /dev/null ./cmd/codebay

# render writes the headless screenshots to /tmp/codebay-go-*.png.
# One instance at a time: concurrent runs once saturated the machine and froze
# the desktop (2026-12-07). A second instance exits instead of piling on.
render:
	@lock=/tmp/codebay-render.lock; \
	if mkdir $$lock 2>/dev/null; then echo $$$$ > $$lock/pid; \
	elif kill -0 $$(cat $$lock/pid 2>/dev/null) 2>/dev/null; then \
		echo "render: another instance is running; not starting a second" >&2; exit 1; \
	else echo $$$$ > $$lock/pid; fi; \
	trap 'rm -rf $$lock' EXIT; \
	$(GO) run ./tools/dev/render $(if $(ONLY),-only $(ONLY),)

fmt:
	gofmt -w cmd internal tools/dev

vet:
	$(GO) vet ./...
