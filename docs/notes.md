# Notes

## Configuration

`proxy.json` lives at the repo root and is gitignored. `install.sh` seeds it
from `proxy.example.json` on first run.

| key | meaning |
|---|---|
| `port` | proxy port, default `9023` |
| `phone` | upstream served for bare loopback addresses |
| `apps` | hostname to upstream port |

Upstreams must be ports from 1 to 65535. An invalid entry is rejected and the
previous config stays active. Changing `port` needs
`systemctl --user restart oneport-proxy oneport-tunnel`; the tunnel reads the
same file. `ONEPORT_PORT` overrides the port for the tunnel if you need it.

`"phone"` is for mobile tooling that can only address an IP (Tauri's `--host`).
It reaches the proxy as `127.0.0.1`, so `http://127.0.0.1:9023` serves that app.

## Upstreams

Bind each dev server to `127.0.0.1` on a fixed port you will keep; for example
5173 with Vite (`vite --port 5173 --strictPort --host 127.0.0.1`). That can be your normal command or a separate script such as
`npm run dev:host`; oneport only needs the port. The proxy connects to IPv4
loopback; a server listening only on `::1` will fail.

## Localhost and the phone

`*.localhost` is reserved for loopback (RFC 6761) and is a secure context, so
service workers work over plain HTTP.

Chromium resolves `*.localhost`, including on Android. The Android system
resolver does not, so native apps and WebViews need the upstream port mapped
separately (`adb reverse tcp:5173 tcp:5173`).

`adb reverse` mappings are per device and are lost when the cable is unplugged;
`oneport tunnel --watch` re-applies them. They bind as the phone's shell user,
so privileged ports (80, 443) are unavailable without root.

## Design

The proxy is a single point of failure by design: one address space, one
process to manage.
