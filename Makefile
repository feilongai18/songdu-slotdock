GO ?= go
ARCH ?= $(shell $(GO) env GOARCH)
FLAGS = -trimpath -ldflags="-s -w"
.PHONY: all test lab linux docker-test
all:
	mkdir -p bin
	$(GO) build $(FLAGS) -o bin/slotdock .
	CGO_ENABLED=0 GOOS=linux GOARCH=$(ARCH) $(GO) build $(FLAGS) -o bin/slotdock-relay ./cmd/relay

test:
	$(GO) vet ./...
	$(GO) test ./...

lab: all
	./bin/slotdock serve --lab --listen 127.0.0.1:18417

linux:
	mkdir -p bin/linux-$(ARCH)
	CGO_ENABLED=0 GOOS=linux GOARCH=$(ARCH) $(GO) build $(FLAGS) -o bin/linux-$(ARCH)/slotdock .
	CGO_ENABLED=0 GOOS=linux GOARCH=$(ARCH) $(GO) build $(FLAGS) -o bin/linux-$(ARCH)/slotdock-relay ./cmd/relay

docker-test: all
	CGO_ENABLED=0 GOOS=linux GOARCH=$(ARCH) $(GO) build -o bin/fixture ./testdata/proxy
	SD_FIXTURES="$(CURDIR)/bin" SD_SOCKET_TEST=1 SD_EXTENDED=1 SD_SAME_HOST=1 SD_SUPERVISOR="$(CURDIR)/bin/slotdock" $(GO) test -count=1 -v -timeout=5m ./...
