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
build: resources/codebay-linux.xz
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

# render writes the headless screenshots to /tmp/codebay-go-*.png.
render:
	$(GO) run ./cmd/render

fmt:
	gofmt -w cmd internal

vet:
	$(GO) vet ./...
