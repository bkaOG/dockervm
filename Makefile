VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -ldflags "-X main.version=$(VERSION)"
DIST_LDFLAGS := -ldflags "-X main.version=$(VERSION) -s -w"
PLATFORMS := linux/amd64 linux/arm64

.PHONY: all build test vet clean install dist clean-dist checksums $(PLATFORMS)

all: build

build: build-init build-cli

build-init:
	CGO_ENABLED=0 go build $(LDFLAGS) -o bin/dockervm-init ./cmd/dockervm-init

build-cli:
	CGO_ENABLED=0 go build $(LDFLAGS) -o bin/dockervm ./cmd/dockervm

test:
	go test ./...

vet:
	go vet ./...

install: build
	install -Dm755 bin/dockervm $(DESTDIR)/usr/local/bin/dockervm
	install -Dm755 bin/dockervm-init $(DESTDIR)/usr/local/bin/dockervm-init

# Standalone release artifacts for CI: static binaries for each platform,
# packaged as <name>/dockervm + <name>/dockervm-init tarballs (the init
# binary must sit next to the CLI) plus a checksums.txt.
dist: clean-dist $(PLATFORMS) checksums

clean-dist:
	rm -rf dist

$(PLATFORMS):
	@platform=$@; name=$(subst /,-,$@); dir=dist/dockervm-$(VERSION)-$$name; \
	mkdir -p $$dir && \
	CGO_ENABLED=0 GOOS=$${platform%/*} GOARCH=$${platform#*/} go build $(DIST_LDFLAGS) -o $$dir/dockervm ./cmd/dockervm && \
	CGO_ENABLED=0 GOOS=$${platform%/*} GOARCH=$${platform#*/} go build $(DIST_LDFLAGS) -o $$dir/dockervm-init ./cmd/dockervm-init && \
	tar -C dist -czf dist/dockervm-$(VERSION)-$$name.tar.gz dockervm-$(VERSION)-$$name && \
	rm -rf $$dir && \
	echo "built dist/dockervm-$(VERSION)-$$name.tar.gz"

checksums:
	@cd dist && sha256sum *.tar.gz > checksums.txt && cat checksums.txt

clean:
	rm -rf bin dist out
