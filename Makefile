VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/Luppole/Capsule/internal/cli.Version=$(VERSION)

.PHONY: build install test integration lint clean

build:
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/capsule ./cmd/capsule

install: build
	install -m 0755 bin/capsule /usr/local/bin/capsule

test:
	go test ./...

integration:
	sudo env "PATH=$$PATH" CAPSULE_INTEGRATION=1 go test -count=1 ./test

lint:
	golangci-lint run

clean:
	rm -rf bin
