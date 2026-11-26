.PHONY: build test lint vet clean package

BINARY=plugin
PLATFORMS=linux/amd64 linux/arm64 darwin/arm64
VERSION ?= $(shell git describe --tags --always 2>/dev/null | sed 's/^v//')
LDFLAGS=-s -w -X main.version=$(VERSION)

build:
	go build -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) .

test:
	go test ./...

vet:
	go vet ./...

lint: vet
	gofmt -l . | grep -v '^$$' && exit 1 || true

clean:
	rm -f $(BINARY)
	rm -rf dist

# Builds each platform and packages it with a manifest whose checksum matches
# the binary in that archive.
package:
	VERSION=$(VERSION) ./scripts/package.sh
