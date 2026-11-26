.PHONY: build test lint vet clean package

BINARY=plugin
PLATFORMS=linux/amd64 linux/arm64 darwin/arm64
# Empty means "take the version from manifest.json", so the tag, the manifest
# and the packaged binary cannot disagree. Override with VERSION=x.y.z.
VERSION ?=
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
	VERSION="$(VERSION)" ./scripts/package.sh
