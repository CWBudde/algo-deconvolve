set shell := ["bash", "-uc"]

export GOPRIVATE := "github.com/cwbudde"

# Default recipe - show available commands
default:
    @just --list

# Format all code using treefmt
fmt:
    treefmt --allow-missing-formatter

# Check if code is formatted correctly
check-formatted:
    treefmt --allow-missing-formatter --fail-on-change

# Run linters
lint:
    golangci-lint run --timeout=2m ./...

# Run linters with auto-fix
lint-fix:
    golangci-lint run --fix --timeout=2m ./...

# Ensure go.mod is tidy
check-tidy:
    go mod tidy
    git diff --exit-code go.mod
    if [ -f go.sum ]; then git diff --exit-code go.sum; fi

# Run all tests
test:
    go test ./...

# Run tests with race detector
test-race:
    go test -race ./...

# Run tests with coverage
test-coverage:
    go test -coverprofile=coverage.out ./...
    go tool cover -html=coverage.out -o coverage.html

# Run benchmarks
bench:
    go test -run=^$ -bench=. -benchmem ./...

# Download the external test audio listed in testdata/sources.json
corpus-fetch *ARGS:
    go run ./cmd/corpus fetch {{ARGS}}

# Show the test audio sets, their licences and what is on disk
corpus-list:
    go run ./cmd/corpus list

# Compare the downloaded test audio with testdata/external.sha256
corpus-verify:
    go run ./cmd/corpus verify

# Run all checks (formatting, linting, tests, tidiness)
ci: check-formatted test lint check-tidy

fix:
    just lint-fix
    just fmt

# Clean build artifacts
clean:
    rm -f coverage.out coverage.html

