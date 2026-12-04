<p align="center">
  <img src="docs/assets/hero.svg" alt="devhost: one port and one hostname per app, on the laptop and a USB-connected phone" width="100%">
</p>

<h1 align="center">devhost</h1>

<p align="center">
  One port and one hostname per app, on your laptop and a USB-connected phone.
</p>

<p align="center">
  <a href="https://github.com/pxmr/devhost/actions/workflows/ci.yml"><img src="https://github.com/pxmr/devhost/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/pxmr/devhost" alt="Go version"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/pxmr/devhost" alt="License"></a>
</p>

<p align="center">
  <a href="#install">Install</a> ·
  <a href="#add-an-app">Add an app</a> ·
  <a href="#use">Use</a> ·
  <a href="#how-it-works">How it works</a> ·
  <a href="#development">Development</a>
</p>

Vite gives each project the next free port: 5173, then 5174, then 5175. Restart
a server, or let an agent start and stop one, and the address changes. The port
is part of the origin, so cookies, localStorage, IndexedDB, service workers and
cache end up on the wrong app or reset.

devhost gives every app a stable hostname on one proxy port. The upstream port
is an implementation detail:

```text
http://app.localhost:7357    -> 127.0.0.1:5200
http://admin.localhost:7357  -> 127.0.0.1:5210
```

`http://app.localhost:7357` is the same origin on the laptop and on the phone.
Point devhost at the port the app already listens on, and the hostname stays
put.

## Why

- **Stable origin.** Cookies, storage, service workers and cache key off the
  hostname, not the upstream port.
- **One port, one mapping.** A single proxy on `127.0.0.1:7357`; one
  `adb reverse` exposes every app to the phone.
- **Project untouched.** No plugin and no per-project config, just a port in
  `proxy.json`.
- **Host header preserved.** Vite, Next and friends can still tell apps apart.
- **One binary.** Dependency-free Go, hot reloads `proxy.json`, no runtime to
  install.

## Install

Requires Go 1.23+ and, for the phone, the Android platform tools (`adb`).

```sh
git clone https://github.com/pxmr/devhost.git
cd devhost
./install.sh            # build ~/.local/bin/devhost, link config and units
./install.sh --enable   # start dev-proxy and dev-tunnel as user services
```

`~/.config/dev` points at this checkout. `proxy.json` is local and gitignored:
`install.sh` creates it from `proxy.example.json` on first run, then it is yours
to edit. Re-run `./install.sh` after pulling Go changes.

## Add an app

Edit `proxy.json`; the proxy reloads it within a second. Changing `port`
itself needs a restart (`systemctl --user restart dev-proxy`); the proxy says
so in its log. `proxy.example.json` is the tracked template; on a fresh
checkout, `install.sh` copies it to `proxy.json`.

```json
{
  "port": 7357,
  "phone": 5220,
  "apps": {
    "app.localhost": 5200,
    "admin.localhost": 5210
  }
}
```

Upstreams must be ports from 1 to 65535. An invalid entry is rejected and the
previous config stays active. Give each project a fixed upstream port and bind
loopback IPv4 explicitly (`--strictPort --host 127.0.0.1`); the proxy connects
to `127.0.0.1`, so a server listening only on `::1` would fail.

`"phone"` nominates the upstream served on the bare-IP address: mobile tooling
that can only address an IP (Tauri's `--host`) arrives as `127.0.0.1` over the
tunnel, so it cannot be routed by hostname. `http://127.0.0.1:7357` then serves
that app on either device; change the value to test a different project.

## Use

```sh
devhost proxy            # start the proxy (or: systemctl --user start dev-proxy)
devhost tunnel --watch   # map tcp:7357, re-applying across USB reconnects

# in a project
npm run dev        # plain dev server, no proxy
npm run dev:host   # proxied mode: fixed upstream port, loopback only
```

`dev-proxy` and `dev-tunnel` are aliases for the same binary. Open
`http://app.localhost:7357` on either device.

## How it works

```mermaid
flowchart LR
  B["Browser / phone<br/>*.localhost:7357"] --> P["devhost proxy<br/>127.0.0.1:7357"]
  P --> A["app<br/>127.0.0.1:5200"]
  P --> C["admin<br/>127.0.0.1:5210"]
  P --> D["phone app<br/>127.0.0.1:5220"]
```

Only the proxy port is bridged to the phone:

```sh
adb reverse tcp:7357 tcp:7357
```

`*.localhost` is reserved for loopback (RFC 6761) and is a secure context, so
service workers and the rest work over plain HTTP. Chromium resolves
`*.localhost` itself, including on Android. The Android **system** resolver does
not, so `curl`, native apps and WebViews on the phone need the upstream port
mapped separately (`adb reverse tcp:5200 tcp:5200`).

`adb reverse` mappings are per device and are lost when the cable is unplugged;
use `devhost tunnel --watch` or the user service. They bind as the phone's shell
user, so privileged ports (80, 443) are unavailable without root, hence one high
port. The proxy is a single point of failure by design: one address space,
one process to manage.

## Configuration

| key | meaning |
|---|---|
| `port` | proxy port (default `7357`) |
| `phone` | upstream served for bare loopback addresses |
| `apps` | map of `hostname → upstream port` |

## Layout

| path | role |
|---|---|
| `proxy.example.json` | generic template, copied to `proxy.json` on install |
| `proxy.json` | your local registry (gitignored) |
| `cmd/devhost/` | CLI entry point: `proxy` and `tunnel` subcommands |
| `internal/proxy/` | HTTP/WebSocket host-routing proxy |
| `internal/tunnel/` | `adb` discovery, selection and mapping |
| `internal/config/` | `proxy.json` validation |
| `test/e2e/` | process-level tests for the binary and installer |
| `systemd/` | optional user units |
| `install.sh` | builds the binary, seeds config, links units |

## Development

```sh
go test ./...        # unit + end-to-end
go test -race ./...
go test -cover ./...
```

The proxy and tunnel are tested in-process. `test/e2e` builds the binary once
and drives it as a user would, including `install.sh` and the systemd units.
Hardware and browser behaviour is covered by the
[manual QA checklist](docs/manual-qa.md).

## Contributing

Issues and PRs are welcome. Run `gofmt -l .`, `go vet ./...` and
`go test -race ./...` before opening a pull request. See
[CONTRIBUTING.md](CONTRIBUTING.md).

## License

MIT
