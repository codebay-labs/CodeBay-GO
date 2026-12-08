# CodeBay-GO command entry points. Everything else is go tooling.

GO ?= go
MYGO_LIB ?= $(HOME)/Library/Caches/mygo/natives/6f385d3221f8c776ba40530db9baf8c71478907897959849896eeb0ddbf16b41/libghostty-vt.dylib
export GOTOOLCHAIN = auto
export MYGO_GHOSTTY_VT ?= $(MYGO_LIB)

.PHONY: run test build render fmt vet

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
# a remote project can install its server side over SSH on first connect.
build: resources/codebay-linux.xz resources/mutagen
	$(GO) tool mygo build

# The remote package is the daemon half alone (cmd/codebayd): no window, no
# editor, no language servers. xz -6 beats gzip -9 by ~21% on this binary and
# decompresses with an 8 MiB dictionary. Rebuild when any source is newer.
LINUX_XZ_STALE := $(shell find cmd internal -name '*.go' -newer resources/codebay-linux.xz 2>/dev/null)
resources/codebay-linux.xz: $(LINUX_XZ_STALE)
	@mkdir -p resources .build-helpers
	GOOS=linux GOARCH=amd64 $(GO) build -trimpath -ldflags '-s -w' -o .build-helpers/codebay-linux ./cmd/codebayd
	xz -6 -c .build-helpers/codebay-linux > $@
	sha256sum .build-helpers/codebay-linux | cut -d' ' -f1 > resources/codebay-linux.sha256

# Mutagen sync engine, built from source (MIT, no SSPL) so the app carries its
# own CLI + linux agent bundle and needs no brew install. The guard rebuilds only
# when the pinned version changes or an artifact is missing; cached otherwise.
MUTAGEN_VERSION := v0.18.1
# The darwin CLI must build with cgo: that enables FSEvents recursive watching
# (event-driven, ~10ms coalescing). CGO0 falls back to polling, which costs
# seconds of sync latency. Linux agents stay CGO0 (pure Go, cross-compiled).
.PHONY: force
resources/mutagen: force
	@if [ -x resources/mutagen ] && [ -f resources/mutagen-agents.tar.gz ] && [ "$$(cat resources/mutagen.version 2>/dev/null)" = "$(MUTAGEN_VERSION)" ]; then \
		echo "mutagen $(MUTAGEN_VERSION) up to date"; \
	else \
		set -e; mkdir -p resources .build-helpers/mutagen; \
		$(GO) mod download github.com/mutagen-io/mutagen@$(MUTAGEN_VERSION); \
		MC=$$($(GO) env GOMODCACHE)/github.com/mutagen-io/mutagen@$(MUTAGEN_VERSION); \
		(cd $$MC && CGO_ENABLED=1 $(GO) build -tags mutagencli -trimpath -ldflags '-s -w' -o $(CURDIR)/resources/mutagen ./cmd/mutagen); \
		(cd $$MC && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(GO) build -tags mutagenagent -trimpath -ldflags '-s -w' -o $(CURDIR)/.build-helpers/mutagen/linux_amd64 ./cmd/mutagen-agent); \
		(cd $$MC && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 $(GO) build -tags mutagenagent -trimpath -ldflags '-s -w' -o $(CURDIR)/.build-helpers/mutagen/linux_arm64 ./cmd/mutagen-agent); \
		tar czf resources/mutagen-agents.tar.gz -C .build-helpers/mutagen linux_amd64 linux_arm64; \
		echo "$(MUTAGEN_VERSION)" > resources/mutagen.version; \
		echo "built mutagen $(MUTAGEN_VERSION)"; \
	fi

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
	$(GO) run ./cmd/render $(if $(ONLY),-only $(ONLY),)

fmt:
	gofmt -w cmd internal

vet:
	$(GO) vet ./...
