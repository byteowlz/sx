# sx justfile (Go)

set positional-arguments

# === Default ===

# List available commands
default:
    @just --list

# === Build ===

# Build debug binary
build:
    go build -o sx .

# Build release binary (stripped, optimized)
build-release version="dev":
    go build -ldflags="-s -w -X main.version={{version}}" -o sx .

# Fast compile check
check:
    go vet ./...

# === Test ===

# Run tests
test:
    go test ./...

# Run image-search contract and CLI regressions (offline fixtures)
test-images:
    go test ./... -run 'Image' -count=1

# Run concurrency checks
test-race:
    go test -race ./...

# Run tests with verbose output
test-v:
    go test -v ./...

# Run tests with coverage
test-cover:
    go test -coverprofile=coverage.out ./...
    go tool cover -html=coverage.out -o coverage.html -o coverage.html

# === Lint & Format ===

# Format code
fmt:
    gofmt -w .

# Check formatting
fmt-check:
    @test -z "$(gofmt -l .)" || (echo "Files need formatting:" && gofmt -l . && exit 1)

# Complete local verification; does not publish or install anything
verify: fmt-check check test test-race build

# Run static analysis
lint:
    go vet ./...

# === Install ===

# Install to $GOPATH/bin
install:
    go install .

# === Clean ===

# Clean build artifacts
clean:
    rm -f sx coverage.out coverage.html
    go clean

# === Dependencies ===

# Update dependencies
update:
    go get -u ./...
    go mod tidy

# Copy config schema to central schemas repository
update-schema:
    mkdir -p ../schemas/sx
    cp examples/config.schema.json ../schemas/sx/sx.config.schema.json
    @echo "Copied examples/config.schema.json -> ../schemas/sx/sx.config.schema.json"

# Tidy module
tidy:
    go mod tidy

# === Development ===

# Run with arguments
run *args:
    go run . {{args}}

# === Release ===

# Preview the shared byt release pipeline (requires an explicit tag)
release-dry tag:
    byt release run --dry-run --tag "{{tag}}"

# Build local artifacts for one configured target, without publishing
release-build target:
    byt release build --target "{{target}}"

# Verify release archives against their checksums
release-verify path="dist/release":
    byt release verify "{{path}}"

# Publish through byt; use only with explicit authorization for this tag
release tag:
    byt release run --tag "{{tag}}"
