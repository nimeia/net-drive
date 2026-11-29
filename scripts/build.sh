#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIST="$ROOT/dist"
mkdir -p "$DIST"
cd "$ROOT"
go build -trimpath -o "$DIST/devmount-server" ./cmd/devmount-server
go build -trimpath -o "$DIST/devmount-client" ./cmd/devmount-client
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o "$DIST/devmount-server.exe" ./cmd/devmount-server
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o "$DIST/devmount-client.exe" ./cmd/devmount-client
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o "$DIST/devmount-winfsp.exe" ./cmd/devmount-winfsp
echo "Built native server/client and Windows amd64 binaries into $DIST"
