#!/usr/bin/env bash
# Builds web/algo_deconvolve.wasm and copies the wasm_exec.js of the same Go
# release next to it: the two belong together.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT_DIR"

# Go keeps the file here since 1.24, below the oldest version that go.mod allows.
# In a toolchain that go downloaded it is read-only, a mode that cp would keep.
install -m 644 "$(go env GOROOT)/lib/wasm/wasm_exec.js" web/wasm_exec.js

# -s -w leave out the symbol table and the debug information, -trimpath the
# paths of the build machine.
GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o web/algo_deconvolve.wasm ./web/wasm

raw=$(wc -c <web/algo_deconvolve.wasm)
zipped=$(gzip -c web/algo_deconvolve.wasm | wc -c)
echo "web/algo_deconvolve.wasm:" $((raw)) "bytes raw," $((zipped)) "bytes gzipped"
