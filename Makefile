BINARY := bin/vecmesh
GOFLAGS := -tags sqlite_fts5
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
BUILD_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
PKG_MCP := github.com/codic-yeeshu/vecmesh/internal/mcp
LDFLAGS := -s -w -X $(PKG_MCP).Version=$(VERSION) -X $(PKG_MCP).Commit=$(COMMIT) -X $(PKG_MCP).BuildDate=$(BUILD_DATE)

.PHONY: build build-go ui-build test clean install release-snapshot

ui-build:
	rm -rf internal/ui/dist/assets internal/ui/dist/index.html
	npm --prefix web run build

build: ui-build build-go

build-go:
	@mkdir -p bin
	CGO_ENABLED=1 go build $(GOFLAGS) -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/vecmesh

test:
	go test $(GOFLAGS) -race ./...

install:
	CGO_ENABLED=1 go install $(GOFLAGS) -trimpath -ldflags "$(LDFLAGS)" ./cmd/vecmesh

# Local release dry-run: builds versioned single binary + tar.gz + checksums.txt into ./dist/ and smoke-tests it without tagging or publishing.
release-snapshot: ui-build
	@rm -rf dist && mkdir -p dist
	@GOOS=$$(go env GOOS); GOARCH=$$(go env GOARCH); \
	SNAP_VER="$(VERSION)"; \
	ARCHIVE="vecmesh_$${SNAP_VER}_$${GOOS}_$${GOARCH}.tar.gz"; \
	echo "Building snapshot $${SNAP_VER} for $${GOOS}/$${GOARCH}..."; \
	CGO_ENABLED=1 go build $(GOFLAGS) -trimpath -ldflags "$(LDFLAGS)" -o dist/vecmesh ./cmd/vecmesh; \
	echo "Smoke-testing dist/vecmesh..."; \
	./dist/vecmesh version; \
	TMP_HOME=$$(mktemp -d); \
	VECMESH_HOME="$$TMP_HOME" ./dist/vecmesh init smoke >/dev/null; \
	VECMESH_HOME="$$TMP_HOME" ./dist/vecmesh status --workspace smoke >/dev/null; \
	rm -rf "$$TMP_HOME"; \
	tar -czf "dist/$$ARCHIVE" -C dist vecmesh -C .. README.md; \
	(cd dist && (command -v sha256sum >/dev/null 2>&1 && sha256sum "$$ARCHIVE" || shasum -a 256 "$$ARCHIVE") > checksums.txt); \
	echo "Snapshot ready:"; \
	ls -lh "dist/$$ARCHIVE" dist/checksums.txt; \
	cat dist/checksums.txt

clean:
	rm -rf bin dist
