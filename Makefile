BINARY := bin/testguard
VERSION ?= 0.1.0
LDFLAGS := -s -w -X main.Version=$(VERSION)

.PHONY: all build test vet lint clean install

all: vet test build

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/testguard

test:
	go test -race -v ./...

test-nocgo:
	CGO_ENABLED=0 go test -v ./...

vet:
	go vet ./...

install:
	CGO_ENABLED=0 go install -trimpath -ldflags="$(LDFLAGS)" ./cmd/testguard

clean:
	rm -rf bin/ dist/ coverage.out
