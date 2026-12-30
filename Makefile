PLATFORMS := macos-arm64,macos-x64,linux-x64,linux-arm64
COMMIT := $(shell git rev-parse HEAD)
FUZZTIME := 5s

.PHONY: build tools tools-lock fmt lint test test-race coverage fuzz automation ci snapshot verify-snapshot demo restart-subset candidate

build:
	go build -trimpath -ldflags "-X main.commit=$(COMMIT)" -o bin/alnico ./cmd/alnico

tools:
	mise install --locked

tools-lock:
	mise lock --platform $(PLATFORMS)

fmt:
	golangci-lint fmt ./...

lint:
	go mod tidy -diff
	go mod verify
	golangci-lint fmt --diff ./...
	golangci-lint run ./...

test:
	go test ./...

test-race:
	go test -race -count=1 -cover ./...

coverage:
	mkdir -p dist/coverage
	go test -count=1 -covermode=atomic -coverprofile=dist/coverage/coverage.out ./...
	python3 -B scripts/coverage.py dist/coverage/coverage.out dist/coverage/summary.md

fuzz:
	./scripts/fuzz.sh $(FUZZTIME)

automation:
	mise lock --check --platform $(PLATFORMS)
	actionlint
	shellcheck scripts/*.sh
	python3 -B -m unittest discover -s scripts

ci: lint test-race build automation
	test "$$(bin/alnico version)" = "alnico dev ($(COMMIT))"
	govulncheck ./...
	gitleaks git --redact

snapshot:
	./scripts/package.sh snapshot

verify-snapshot: snapshot
	./scripts/verify-archive.sh dist/snapshot snapshot "$(COMMIT)"

demo: build
	./scripts/demo.sh

restart-subset:
	python3 -B scripts/restart.py subset

candidate:
	python3 -B scripts/restart.py full
	python3 -B scripts/compatibility.py
	python3 -B scripts/release.py verify
