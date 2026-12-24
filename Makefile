BINARY := bin/vecmesh
GOFLAGS := -tags sqlite_fts5

.PHONY: build build-go ui-build test clean install

ui-build:
	rm -rf internal/ui/dist/assets internal/ui/dist/index.html
	npm --prefix web run build

build: ui-build build-go

build-go:
	@mkdir -p bin
	go build $(GOFLAGS) -o $(BINARY) ./cmd/vecmesh

test:
	go test $(GOFLAGS) -race ./...

install:
	go install $(GOFLAGS) ./cmd/vecmesh

clean:
	rm -rf bin
