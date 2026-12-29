VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -ldflags "-X main.version=$(VERSION)"

.PHONY: all build test vet clean install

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

clean:
	rm -rf bin dist out
