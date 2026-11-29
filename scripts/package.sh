#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="${1:-$ROOT/dist/devmount-windows-amd64.zip}"
STAGE="$(mktemp -d "${TMPDIR:-/tmp}/devmount-package.XXXXXX")"
trap 'rm -rf "$STAGE"' EXIT

case "$OUT" in
  "$ROOT"/dist/*.zip) ;;
  *) echo "output must be a .zip below $ROOT/dist" >&2; exit 2 ;;
esac

mkdir -p "$ROOT/dist" "$STAGE/devmount/configs" "$STAGE/devmount/docs"
cd "$ROOT"
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o "$STAGE/devmount/devmount-server.exe" ./cmd/devmount-server
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o "$STAGE/devmount/devmount-client.exe" ./cmd/devmount-client
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o "$STAGE/devmount/devmount-winfsp.exe" ./cmd/devmount-winfsp
cp README.md Task.md "$STAGE/devmount/"
cp configs/devmount.example.json "$STAGE/devmount/configs/"
cp docs/architecture/windows-winfsp-callback-host.md "$STAGE/devmount/docs/"
cp third_party/cgofuse/LICENSE.txt "$STAGE/devmount/CGOFUSE-LICENSE.txt"
cp third_party/cgofuse/NOTICE.md "$STAGE/devmount/CGOFUSE-NOTICE.md"

(cd "$STAGE" && zip -q -r "$OUT" devmount)
if command -v sha256sum >/dev/null 2>&1; then
  sha256sum "$OUT" > "$OUT.sha256"
fi
echo "Packaged release to $OUT"
