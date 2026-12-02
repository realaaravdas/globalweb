#!/usr/bin/env bash
# Builds the serverless (static) version of Wikinova into dist/.
set -euo pipefail
cd "$(dirname "$0")"
GO_VERSION=1.27.4
if ! command -v go >/dev/null; then # e.g. on Vercel's build image
  curl -fsSL "https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz" | tar -xz -C /tmp
  export PATH="/tmp/go/bin:$PATH"
fi
rm -rf dist
mkdir dist
cp -r web/index.html web/favicon.svg web/css web/js web/lib serverless/shim.js serverless/worker.js dist/
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" dist/
GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o dist/wikinova.wasm ./cmd/wasm
go run ./serverless/inject dist/index.html
echo "Built dist/"
