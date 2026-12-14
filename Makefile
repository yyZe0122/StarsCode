# Prefer PATH go; fall back when make inherits a minimal PATH.
GO ?= $(shell if command -v go >/dev/null 2>&1; then command -v go; elif test -x /usr/local/go/bin/go; then echo /usr/local/go/bin/go; else echo go; fi)

.PHONY: format format-check vet test lint check all build build-cross build-platforms \
	build-windows-amd64 build-linux-amd64 install uninstall clean

format:
	$(GO) fmt ./...

format-check:
	@set -e; files="$$(find . -type f -name '*.go' \
		-not -path './.git/*' -not -path './.cache/*' -not -path './bin/*' \
		-not -path './dist/*' -not -path './.crush/*')"; \
	unformatted="$$(gofmt -l $$files)"; \
	if [ -n "$$unformatted" ]; then \
		echo "Go formatting check failed:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

vet:
	$(GO) vet ./...

test:
	$(GO) test ./... -count=1

lint: format-check vet

check: lint test

all: check build

# Compile the Windows Core only. The paired GUI build uses scripts/build-desktop.ps1.
build build-windows-amd64:
	mkdir -p bin
	CGO_ENABLED=0 GOWORK=off GOOS=windows GOARCH=amd64 $(GO) build -mod=readonly -trimpath \
		-o bin/starscode-desktop-core.exe ./cmd/starscode-desktop-core

build-cross build-platforms build-linux-amd64 install uninstall:
	@echo 'Use the terminal branch for standalone CLI/TUI builds and installation.' >&2
	@exit 1

clean:
	rm -rf bin dist
	$(GO) clean -cache
