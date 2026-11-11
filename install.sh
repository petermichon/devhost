#!/usr/bin/env bash
# Install the dev proxy and tunnel onto this machine.
#
# The repository stays the source of truth: this creates symlinks, it does not
# copy anything.
#
#   ./install.sh            symlink config, commands and systemd units
#   ./install.sh --enable   also start them as user services, now and at login
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
CONFIG_DIR="$HOME/.config/dev"
BIN_DIR="$HOME/.local/bin"
UNIT_DIR="$HOME/.config/systemd/user"

chmod +x "$ROOT/bin/dev-proxy" "$ROOT/bin/dev-tunnel"
mkdir -p "$BIN_DIR" "$UNIT_DIR"

if [[ -e "$CONFIG_DIR" && ! -L "$CONFIG_DIR" ]]; then
  echo "Refusing to replace $CONFIG_DIR: move it aside first." >&2
  exit 1
fi

ln -sfn "$ROOT" "$CONFIG_DIR"
ln -sfn "$ROOT/bin/dev-proxy" "$BIN_DIR/dev-proxy"
ln -sfn "$ROOT/bin/dev-tunnel" "$BIN_DIR/dev-tunnel"
ln -sfn "$ROOT/systemd/dev-proxy.service" "$UNIT_DIR/dev-proxy.service"
ln -sfn "$ROOT/systemd/dev-tunnel.service" "$UNIT_DIR/dev-tunnel.service"

cat <<EOF
installed:
  $CONFIG_DIR -> $ROOT
  $BIN_DIR/dev-proxy -> $ROOT/bin/dev-proxy
  $BIN_DIR/dev-tunnel -> $ROOT/bin/dev-tunnel
  $UNIT_DIR/dev-proxy.service
  $UNIT_DIR/dev-tunnel.service

edit $ROOT/proxy.json to add apps; the proxy reloads it automatically.
EOF

if [[ "${1:-}" == "--enable" ]]; then
  systemctl --user daemon-reload
  systemctl --user enable --now dev-proxy.service dev-tunnel.service
  echo "user services enabled"
fi
