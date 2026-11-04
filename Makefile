# CodeBay-GO command entry points. Everything else is go tooling.

GO ?= go
MYGO_LIB ?= $(HOME)/Library/Caches/mygo/natives/6f385d3221f8c776ba40530db9baf8c71478907897959849896eeb0ddbf16b41/libghostty-vt.dylib
export GOTOOLCHAIN = auto
export MYGO_GHOSTTY_VT ?= $(MYGO_LIB)

.PHONY: run test build render fmt vet

# run starts the app from source.
run:
	$(GO) run ./cmd/codebay

# test runs every unit test; the app tests need the terminal library.
test:
	$(GO) test ./...

# build packages the current platform into build/<os>-<arch>/.
build:
	$(GO) tool mygo build

# render writes the headless screenshots to /tmp/codebay-go-*.png.
render:
	$(GO) run ./cmd/render

fmt:
	gofmt -w cmd internal

vet:
	$(GO) vet ./...
