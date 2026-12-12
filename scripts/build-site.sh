#!/bin/sh
# Builds the public live demo: the UI page plus alert-tuner compiled to
# WebAssembly, so the demo runs entirely in the visitor's browser.
#   scripts/build-site.sh [output-dir]   (default: site)
set -eu
out=${1:-site}
rm -rf "$out"
mkdir -p "$out"

GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o "$out/alert-tuner.wasm" ./cmd/wasm

goroot=$(go env GOROOT)
if [ -f "$goroot/lib/wasm/wasm_exec.js" ]; then
  cp "$goroot/lib/wasm/wasm_exec.js" "$out/"   # Go 1.24+
else
  cp "$goroot/misc/wasm/wasm_exec.js" "$out/"
fi

# Same page as --ui, plus the WebAssembly loader.
sed 's#<!--STATIC-->#<script src="wasm_exec.js"></script><script>window.AT_STATIC = true;</script>#' \
  internal/ui/index.html > "$out/index.html"
grep -q 'window.AT_STATIC = true' "$out/index.html" || { echo "loader marker not found in index.html" >&2; exit 1; }

touch "$out/.nojekyll"
echo "built $out/ ($(du -sh "$out" | cut -f1))"
