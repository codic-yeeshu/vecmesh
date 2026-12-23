BINARY := bin/vecmesh
GOFLAGS := -tags sqlite_fts5

.PHONY: build test clean install

build:
	@mkdir -p bin
	go build $(GOFLAGS) -o $(BINARY) ./cmd/vecmesh

test:
	go test $(GOFLAGS) -race ./...

install:
	go install $(GOFLAGS) ./cmd/vecmesh

clean:
	rm -rf bin
