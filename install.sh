#!/usr/bin/env bash
# Build and install the dev proxy and tunnel onto this machine.
#
# The repository stays the source of truth for proxy.json and the units; the
# binary is built from this checkout.
#
#   ./install.sh            build, symlink config and user units
#   ./install.sh --enable   also start them as user services, now and at login
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
CONFIG_DIR="$HOME/.config/oneport"
BIN_DIR="$HOME/.local/bin"
UNIT_DIR="$HOME/.config/systemd/user"

command -v go >/dev/null 2>&1 || {
  echo "Go is required to build oneport." >&2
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

(cd "$ROOT" && go build -trimpath -o "$BIN_DIR/oneport" ./cmd/oneport)

ln -sfn "$ROOT" "$CONFIG_DIR"
ln -sfn "$BIN_DIR/oneport" "$BIN_DIR/oneport-proxy"
ln -sfn "$BIN_DIR/oneport" "$BIN_DIR/oneport-tunnel"
ln -sfn "$ROOT/systemd/oneport-proxy.service" "$UNIT_DIR/oneport-proxy.service"
ln -sfn "$ROOT/systemd/oneport-tunnel.service" "$UNIT_DIR/oneport-tunnel.service"

cat <<EOF
installed:
  $BIN_DIR/oneport (and oneport-proxy / oneport-tunnel aliases)
  $CONFIG_DIR -> $ROOT
  $UNIT_DIR/oneport-proxy.service
  $UNIT_DIR/oneport-tunnel.service

edit $ROOT/proxy.json to add apps; the proxy reloads it automatically.
EOF

if [[ "${1:-}" == "--enable" ]]; then
  # One-time migration from the previous devhost / dev-proxy names.
  systemctl --user disable --now dev-proxy.service dev-tunnel.service >/dev/null 2>&1 || true
  for unit in dev-proxy.service dev-tunnel.service; do
    if [[ -L "$UNIT_DIR/$unit" ]]; then rm -f "$UNIT_DIR/$unit"; fi
  done
  for alias in dev-proxy dev-tunnel; do
    if [[ -L "$BIN_DIR/$alias" ]]; then rm -f "$BIN_DIR/$alias"; fi
  done
  if [[ -f "$BIN_DIR/devhost" ]]; then rm -f "$BIN_DIR/devhost"; fi

  old_config="$HOME/.config/dev"
  if [[ -L "$old_config" ]]; then
    resolved="$(readlink -f "$old_config" || true)"
    if [[ "$resolved" == "$ROOT" ]]; then rm -f "$old_config"; fi
  fi

  systemctl --user daemon-reload
  systemctl --user enable --now oneport-proxy.service oneport-tunnel.service
  echo "user services enabled"
fi
