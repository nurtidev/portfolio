#!/usr/bin/env bash
# Builds the lab engine (Go → WebAssembly) for the static site.
#
#   lab/build.sh          test, then build lab/engine.wasm + lab/wasm_exec.js
#   lab/build.sh --no-test
#
# Works in Git Bash on Windows, macOS and Linux. Needs Go 1.25+.
# The outputs are committed: GitHub Pages serves them as-is, no CI build.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
cd "$here/engine"

if [[ "${1:-}" != "--no-test" ]]; then
  echo "→ go test ./..."
  go test -count=1 ./...
fi

echo "→ GOOS=js GOARCH=wasm go build"
GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o "$here/engine.wasm" ./cmd/wasm

# wasm_exec.js must match the Go version that built engine.wasm.
goroot="$(go env GOROOT)"
src="$goroot/lib/wasm/wasm_exec.js"
[[ -f "$src" ]] || src="$goroot/misc/wasm/wasm_exec.js" # Go < 1.24 layout
cp "$src" "$here/wasm_exec.js"

ver="$(go env GOVERSION)"
bytes=$(wc -c < "$here/engine.wasm" | tr -d ' ')
gz=$(gzip -9 -c "$here/engine.wasm" | wc -c | tr -d ' ')
echo "✓ lab/engine.wasm  $((bytes / 1024)) KiB  (gzip ≈ $((gz / 1024)) KiB)  · $ver"
echo "  bump ?v= in lab/index.html if the frame format or page scripts changed"
