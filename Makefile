# venik — build helpers. Version comes from git tags (v0.1.0) or "dev".
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
GO      ?= go

.PHONY: build install test cover lint clean dist

build: ## build ./venik
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o venik ./cmd/venik

install: ## install into $(go env GOBIN) or ~/go/bin
	CGO_ENABLED=0 $(GO) install -trimpath -ldflags '$(LDFLAGS)' ./cmd/venik

test:
	$(GO) test ./...

cover:
	$(GO) test -coverprofile=coverage.out ./...
	$(GO) tool cover -func=coverage.out | tail -1

lint: ## gofmt (must be clean) + go vet
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	$(GO) vet ./...

clean: ## remove build outputs (binary, coverage, GoReleaser dist/)
	rm -f venik coverage.out
	rm -rf dist Venik.app

# GoReleaser produces macOS/Linux archives, Debian packages and checksums.
dist:
	goreleaser release --snapshot --clean

.PHONY: macos
macos: LDFLAGS += -X github.com/idsulik/venik/internal/watch.companion=Venik.app
macos: build ## build the local CLI and optional macOS companion
	mkdir -p Venik.app/Contents/MacOS Venik.app/Contents/Helpers
	cp venik Venik.app/Contents/Helpers/venik
	codesign --force --sign - Venik.app/Contents/Helpers/venik
	cp macos/Info.plist Venik.app/Contents/
	mkdir -p Venik.app/Contents/Resources
	sh macos/icon/build.sh Venik.app/Contents/Resources/Venik.icns
	xcrun swiftc -O -module-cache-path "$${TMPDIR:-/tmp}/venik-swift-cache" macos/*.swift -o Venik.app/Contents/MacOS/Venik
	codesign --force --sign - Venik.app
