# CodeBay-GO command entry points. Everything else is go tooling.

GO ?= go
MYGO_LIB ?= $(HOME)/Library/Caches/mygo/natives/6f385d3221f8c776ba40530db9baf8c71478907897959849896eeb0ddbf16b41/libghostty-vt.dylib
export GOTOOLCHAIN = auto
export MYGO_GHOSTTY_VT ?= $(MYGO_LIB)

.PHONY: run test build render fmt vet helper

# HELPERS is where the packaged side programs are staged; it is not committed.
HELPERS := $(CURDIR)/.build-helpers

# run starts the app from source, with codebayd on PATH for the background
# service to be found.
run: helper
	PATH="$(HELPERS):$$PATH" $(GO) run ./cmd/codebay

# test runs every unit test; the app tests need the terminal library.
test:
	$(GO) test ./...

# build packages the current platform into build/<os>-<arch>/, codebayd
# included: mygo copies the resources the configuration lists.
build: helper
	$(GO) tool mygo build

# helper builds codebayd for the app to ship and to start.
helper:
	@mkdir -p "$(HELPERS)"
	CGO_ENABLED=0 $(GO) build -trimpath -o "$(HELPERS)/codebayd" ./cmd/codebayd

# render writes the headless screenshots to /tmp/codebay-go-*.png.
render:
	$(GO) run ./cmd/render

fmt:
	gofmt -w cmd internal

vet:
	$(GO) vet ./...
