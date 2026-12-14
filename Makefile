# Yubeos — developer entry points. See docs/DEVELOPMENT.md.
SHELL := /bin/bash
GO      ?= go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo 0.0.0-dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS := -s -w -X github.com/serpis172/Yubeos/internal/version.Version=$(VERSION) -X github.com/serpis172/Yubeos/internal/version.Commit=$(COMMIT)
DEMO_ADDR ?= 127.0.0.1:8443

.PHONY: help deps gen status status-check web build test lint cross-build fmt demo dev dev-web check-schemas docs deb e2e vm-test lab coverage clean

help: ## list targets
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-14s %s\n", $$1, $$2}'

deps: ## download Go modules, npm packages and the Python tools used by lint
	$(GO) mod tidy
	cd web && npm ci
	python3 -m pip install --user --break-system-packages -q jsonschema pyyaml || python3 -m pip install --user -q jsonschema pyyaml

gen: ## regenerate the TypeScript API client from api/openapi.yaml
	cd web && npm run gen

web: ## build the web UI into web/dist (embedded by the Go build)
	cd web && npm run build

size: web ## fail when a web chunk is over its gzip budget (docs/ROADMAP.md A-14)
	cd web && npm run size

build: web ## static binaries into dist/
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o dist/ ./cmd/yubeosd ./cmd/yubeos-priv ./cmd/yubeos-userd ./cmd/yubeosctl ./cmd/yubeos-fsworker

test: ## Go (race) + web unit tests
	$(GO) test -race ./cmd/... ./internal/... ./web ./packaging/...
	cd web && npm test

lint: check-schemas cross-build ## vet, gofmt, tsc, eslint, no-raw-colors
	@test -z "$$(gofmt -l cmd internal web scripts packaging)" || (gofmt -l cmd internal web scripts packaging; echo "gofmt needed"; exit 1)
	$(GO) vet ./cmd/... ./internal/... ./web ./scripts/... ./packaging/...
	cd web && npm run typecheck && npm run lint

# Linux-only packages keep non-Linux stubs (internal/pty/pty_other.go, internal/terminal/spawn_other.go, internal/privd's
# pty_other.go / peercred_other.go / snapshot_restore_other.go). Building the whole package for a non-Linux OS
# type-checks those stubs against their call sites, so one cannot rot into code that no target ever compiles. Building
# non-main packages writes no output. (The `!unix` stubs fd_other.go need GOOS=windows and are still uncovered.)
cross-build: ## build the pty, terminal and helper packages for darwin, so every non-Linux stub is type-checked
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 $(GO) build -trimpath ./internal/pty ./internal/terminal ./internal/fsworker ./internal/privd

check-schemas: ## validate JSON Schemas and the OpenAPI document
	python3 scripts/validate-schemas.py

fmt: ## format Go sources
	gofmt -w cmd internal web scripts packaging

demo: web ## everything mocked, NO auth, loopback only: https://$(DEMO_ADDR)
	$(GO) run ./cmd/yubeosd --demo --listen $(DEMO_ADDR)

dev: ## backend (demo, plain HTTP on 127.0.0.1:8443) + Vite HMR on :5173 — Ctrl-C stops both
	@trap 'kill 0' INT TERM EXIT; \
	$(GO) run ./cmd/yubeosd --demo --no-tls --listen 127.0.0.1:8443 & \
	cd web && npm run dev & \
	wait

dev-web: ## Vite dev server only (start `go run ./cmd/yubeosd --demo --no-tls --listen 127.0.0.1:8443` yourself)
	cd web && npm run dev

status: ## regenerate the status tables in README and ROADMAP from docs/status.yaml
	$(GO) run ./scripts/gen-status

status-check: ## fail when a generated status table is out of date (docs/status.yaml changed, `make status` not run)
	$(GO) run ./scripts/gen-status -check

docs: status-check ## link/anchor check of the Markdown docs (needs lychee: https://lychee.cli.rs)
	lychee --offline --no-progress --include-fragments "**/*.md"

e2e: build ## real binaries: helper as root, daemon unprivileged, real Linux users (needs root — use the VM lab)
	sudo -E bash test/e2e/auth-smoke.sh dist

deb: ## build dist/yubeos_<version>_<arch>.deb (needs dpkg-deb; see docs/RELEASE.md)
	bash scripts/build-deb.sh

soak: ## run scripts/soak.sh against SOAK_URL (default http://127.0.0.1:8443)
	bash scripts/soak.sh $(SOAK_SECONDS)

vm-test: ## VM-lab smoke of the real libvirt/QEMU path (root + libvirt + /dev/kvm; docs/DEVELOPMENT.md §4)
	sudo -E env "PATH=$$PATH" $(GO) test -tags vmlab -count=1 -run TestVMLabSmoke -v ./internal/privd

lab: ## every check that needs a real host (root, systemd, libvirt, ZFS, Samba); writes lab-report/ (docs/TESTING.md §6)
	bash test/lab/run-linux.sh

coverage: ## fail when Go coverage drops below coverage-baseline.txt (docs/TESTING.md §5)
	bash scripts/check-coverage.sh

clean:
	rm -rf dist web/dist/* && touch web/dist/.gitkeep
