#!/usr/bin/env bash
set -euo pipefail
# One-command Developer Mount server layout: binary, config, generated token, health URL.
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
LAYOUT=""
ADDR="127.0.0.1:17890"
STATUS_ADDR="127.0.0.1:17891"
WORKSPACE="."
SKIP_BUILD=0
SKIP_START=1

usage() {
  cat <<'EOF'
Usage: install-server.sh [--layout DIR] [--addr HOST:PORT] [--status-addr HOST:PORT] [--root WORKSPACE] [--build] [--start]
  --layout DIR       Write binary, config, token, and notes into DIR (default: ./dist/server-install)
  --addr HOST:PORT   File protocol listen address (default 127.0.0.1:17890)
  --status-addr HOST:PORT  Health/status HTTP address (default 127.0.0.1:17891)
  --root WORKSPACE   Workspace directory served to clients (default: current directory)
  --build            Build the server binary into the layout (default if no existing binary)
  --start            Start the server after writing the layout
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --layout) LAYOUT="$2"; shift 2 ;;
    --addr) ADDR="$2"; shift 2 ;;
    --status-addr) STATUS_ADDR="$2"; shift 2 ;;
    --root) WORKSPACE="$2"; shift 2 ;;
    --build) SKIP_BUILD=0; shift ;;
    --skip-build) SKIP_BUILD=1; shift ;;
    --start) SKIP_START=0; shift ;;
    --skip-start) SKIP_START=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown argument: $1" >&2; usage; exit 2 ;;
  esac
done

if [[ -z "$LAYOUT" ]]; then
  LAYOUT="$ROOT/dist/server-install"
fi
mkdir -p "$LAYOUT"
WORKSPACE="$(cd "$WORKSPACE" && pwd)"

TOKEN=""
if [[ -f /dev/urandom ]]; then
  TOKEN="$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"
fi
if [[ ${#TOKEN} -lt 16 ]]; then
  TOKEN="$(python - <<'PY' 2>/dev/null || true
import secrets
print(secrets.token_hex(16))
PY
)"
fi
if [[ ${#TOKEN} -lt 16 ]]; then
  TOKEN="devmount-$(date +%s)-install-token"
fi

BIN_NAME="devmount-server"
if [[ "${OS:-}" == "Windows_NT" ]]; then
  BIN_NAME="devmount-server.exe"
fi
BIN_PATH="$LAYOUT/$BIN_NAME"
if [[ "$SKIP_BUILD" -eq 0 ]] || [[ ! -f "$BIN_PATH" ]]; then
  (cd "$ROOT" && go build -trimpath -o "$BIN_PATH" ./cmd/devmount-server)
fi

cat > "$LAYOUT/devmount.json" <<EOF
{
  "addr": "$ADDR",
  "root_path": "$WORKSPACE",
  "auth_token": "$TOKEN",
  "journal_retention": 256,
  "status_addr": "$STATUS_ADDR",
  "audit_log_path": "$LAYOUT/devmount-audit.jsonl",
  "watch_enabled": true,
  "watch_interval_ms": 1000,
  "watch_max_entries": 50000,
  "max_connections": 256
}
EOF
printf '%s\n' "$TOKEN" > "$LAYOUT/token.txt"
chmod 600 "$LAYOUT/token.txt" "$LAYOUT/devmount.json" 2>/dev/null || true

HEALTH_URL="http://$STATUS_ADDR/healthz"
cat > "$LAYOUT/INSTALL.txt" <<EOF
Developer Mount server layout
address: $ADDR
token: $TOKEN
health_url: $HEALTH_URL
status_url: http://$STATUS_ADDR/status
config: $LAYOUT/devmount.json
binary: $BIN_PATH
workspace: $WORKSPACE

Start:
  $BIN_PATH -config $LAYOUT/devmount.json -view log

Linux systemd (example):
  copy the binary to /usr/local/bin/devmount-server
  copy the config to /etc/devmount/devmount.json
  open $ADDR in the firewall if clients are remote

Windows service (example):
  nssm install DeveloperMountServer "$BIN_PATH" -config "$LAYOUT/devmount.json" -view log
EOF

echo "address=$ADDR"
echo "token=$TOKEN"
echo "health_url=$HEALTH_URL"
echo "layout=$LAYOUT"

if [[ "$SKIP_START" -eq 0 ]]; then
  "$BIN_PATH" -config "$LAYOUT/devmount.json" -view log
fi
