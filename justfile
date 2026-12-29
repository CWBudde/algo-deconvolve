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

# Run linters, in the library module and in bench/
lint:
    golangci-lint run --timeout=2m ./...
    cd bench && golangci-lint run --timeout=3m ./...

# Run linters with auto-fix
lint-fix:
    golangci-lint run --fix --timeout=2m ./...
    cd bench && golangci-lint run --fix --timeout=3m ./...

# Ensure go.mod is tidy, in both modules
check-tidy:
    go mod tidy
    git diff --exit-code go.mod
    if [ -f go.sum ]; then git diff --exit-code go.sum; fi
    cd bench && go mod tidy
    git diff --exit-code bench/go.mod bench/go.sum

# With the external corpus bench/ runs for 12 to 16 minutes on a desktop, and longer
# next to other work: more than the 10 minutes that go test allows by default.
test_timeout := "90m"

# Run all tests. bench/ is a module of its own (see bench/doc.go), so
# `go test ./...` at the root does not reach it.
test:
    go test -timeout {{ test_timeout }} ./...
    cd bench && go test -timeout {{ test_timeout }} ./...

# Run tests with race detector
test-race:
    go test -race -timeout {{ test_timeout }} ./...
    cd bench && go test -race -timeout {{ test_timeout }} ./...

# Run tests with coverage; bench/ gets a report of its own
test-coverage:
    go test -timeout {{ test_timeout }} -coverprofile=coverage.out ./...
    go tool cover -html=coverage.out -o coverage.html
    cd bench && go test -timeout {{ test_timeout }} -coverprofile=coverage.out ./...
    cd bench && go tool cover -html=coverage.out -o coverage.html

# Run benchmarks
bench:
    go test -run=^$ -bench=. -benchmem ./...
    cd bench && go test -run=^$ -bench=. -benchmem ./...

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

