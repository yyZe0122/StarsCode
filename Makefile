APP_NAME := starscode
# Prefer PATH go; fall back when make inherits a minimal PATH.
GO ?= $(shell if command -v go >/dev/null 2>&1; then command -v go; elif test -x /usr/local/go/bin/go; then echo /usr/local/go/bin/go; else echo go; fi)
COMMANDS := starscode
# User-local install (no root). Override: make install PREFIX=/usr/local
PREFIX ?= $(HOME)/.local
BINDIR ?= $(PREFIX)/bin

.PHONY: format format-check vet test test-unit test-integration test-ui test-rust \
	test-rust-integration check-generated check-all lint check all build build-cross build-platforms \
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
	$(GO) test -timeout=30m $(GO_TEST_FLAGS) ./...

test-unit:
	$(GO) test -timeout=30m -short ./...

test-integration:
	$(GO) test -timeout=30m -count=1 ./...

test-ui:
	npm --prefix desktop/ui run build
	npm --prefix desktop/ui test

test-rust:
	cargo test --locked --manifest-path desktop/src-tauri/Cargo.toml

test-rust-integration:
	$(GO) mod download
	cargo test --locked --manifest-path desktop/src-tauri/Cargo.toml -- --include-ignored

check-generated:
	$(GO) run ./cmd/ipcgen -check
	python scripts/build_wiki_offline.py --check
	python -B scripts/test_check_codex_protocol.py

lint: format-check vet

check: lint test

check-all: lint check-generated test-integration test-ui test-rust-integration

all: check build
	./bin/starscode version

build:
	mkdir -p bin
	@set -e; for command in $(COMMANDS); do \
		CGO_ENABLED=0 $(GO) build -trimpath -o "bin/$$command" "./cmd/$$command"; \
	done

build-cross:
	@test -n "$(GOOS_TARGET)" || (echo 'GOOS_TARGET is required' && exit 1)
	@test -n "$(GOARCH_TARGET)" || (echo 'GOARCH_TARGET is required' && exit 1)
	mkdir -p "dist/$(GOOS_TARGET)-$(GOARCH_TARGET)"
	@set -e; for command in $(COMMANDS); do \
		CGO_ENABLED=0 GOOS=$(GOOS_TARGET) GOARCH=$(GOARCH_TARGET) $(GO) build \
			-o "dist/$(GOOS_TARGET)-$(GOARCH_TARGET)/$$command$(EXE_SUFFIX)" "./cmd/$$command"; \
	done

build-windows-amd64:
	$(MAKE) build-cross GOOS_TARGET=windows GOARCH_TARGET=amd64 EXE_SUFFIX=.exe

build-linux-amd64:
	$(MAKE) build-cross GOOS_TARGET=linux GOARCH_TARGET=amd64

build-platforms: build-windows-amd64 build-linux-amd64

# Install the local agent into BINDIR (default: ~/.local/bin).
install: build
	mkdir -p "$(BINDIR)"
	install -m 0755 bin/starscode "$(BINDIR)/starscode"
	@echo "Installed to $(BINDIR): starscode"
	@case ":$$PATH:" in \
		*":$(BINDIR):"*) ;; \
		*) echo "Add to PATH: export PATH=\"$(BINDIR):$$PATH\"" ;; \
	esac

uninstall:
	rm -f "$(BINDIR)/starscode"
	@echo "Removed from $(BINDIR): starscode"


clean:
	rm -rf bin dist
