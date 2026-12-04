#!/usr/bin/env bash
# Build and install the dev proxy and tunnel onto this machine.
#
# The repository stays the source of truth for proxy.json and the units; the
# binary is built from this checkout.
#
#   ./install.sh            build, symlink config and user units
#   ./install.sh --enable   also start them as user services, now and at login
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CONFIG_DIR="$HOME/.config/dev"
BIN_DIR="$HOME/.local/bin"
UNIT_DIR="$HOME/.config/systemd/user"

command -v go >/dev/null 2>&1 || {
  echo "Go is required to build devhost." >&2
  exit 1
}

mkdir -p "$BIN_DIR" "$UNIT_DIR"

if [[ -e "$CONFIG_DIR" && ! -L "$CONFIG_DIR" ]]; then
  echo "Refusing to replace $CONFIG_DIR: move it aside first." >&2
  exit 1
fi

if [[ ! -e "$ROOT/proxy.json" ]]; then
  cp "$ROOT/proxy.example.json" "$ROOT/proxy.json"
  echo "created $ROOT/proxy.json from proxy.example.json"
fi

(cd "$ROOT" && go build -trimpath -o "$BIN_DIR/devhost" ./cmd/devhost)

ln -sfn "$ROOT" "$CONFIG_DIR"
ln -sfn "$BIN_DIR/devhost" "$BIN_DIR/dev-proxy"
ln -sfn "$BIN_DIR/devhost" "$BIN_DIR/dev-tunnel"
ln -sfn "$ROOT/systemd/dev-proxy.service" "$UNIT_DIR/dev-proxy.service"
ln -sfn "$ROOT/systemd/dev-tunnel.service" "$UNIT_DIR/dev-tunnel.service"

cat <<EOF
installed:
  $BIN_DIR/devhost (and dev-proxy / dev-tunnel aliases)
  $CONFIG_DIR -> $ROOT
  $UNIT_DIR/dev-proxy.service
  $UNIT_DIR/dev-tunnel.service

edit $ROOT/proxy.json to add apps; the proxy reloads it automatically.
EOF

if [[ "${1:-}" == "--enable" ]]; then
  systemctl --user daemon-reload
  systemctl --user enable --now dev-proxy.service dev-tunnel.service
  echo "user services enabled"
fi
