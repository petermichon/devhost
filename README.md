# devhost

One port and one hostname per app, for every project on this machine — on the
laptop and on a USB-connected phone.

```
http://unrom.localhost:7357      -> 127.0.0.1:5200
http://hardvoxel.localhost:7357  -> 127.0.0.1:5173
        ▲                                   ▲
        └──────── adb reverse tcp:7357 ─────┘
                 one mapping, all apps
```

The phone reaches the same URLs as the desktop because only the proxy port is
mapped over the cable. Apps keep root-relative URLs, HMR works through the
proxy, and no upstream port ever appears in an address.

## Install

```sh
./install.sh            # build the binary, symlink config and user units
./install.sh --enable   # also run them as user services, now and at login
```

The repository stays the source of truth for `proxy.json` and the units:
`~/.config/dev` becomes a symlink to this checkout, so editing `proxy.json` here
is the only config step. The binary is built from this checkout into
`~/.local/bin/devhost`; re-run `./install.sh` after pulling Go changes. Go is
required to build it.

## Add an app

Edit `proxy.json` — the proxy reloads it within a second. Changing `port`
itself needs a restart (`systemctl --user restart dev-proxy`); the proxy says so
in its log. Upstreams must be ports (1–65535); an invalid entry is rejected and
the previous config stays active.

```json
{
  "port": 7357,
  "phone": 5220,
  "apps": {
    "unrom.localhost": 5200,
    "hardvoxel.localhost": 5173
  }
}
```

`"phone"` nominates the upstream served on the bare-IP address: mobile tooling
that can only address an IP (Tauri's `--host`) arrives as `127.0.0.1` over the
tunnel, so it cannot be routed by hostname. `http://127.0.0.1:7357` then serves
that app on either device; change the value to test a different project.

Give each project a fixed upstream port and bind loopback IPv4 explicitly
(`--strictPort --host 127.0.0.1`); the proxy connects to `127.0.0.1`, so a
server listening only on `::1` would fail. The port stays private; the hostname
is the address.

## Use

```sh
devhost proxy      # start the proxy (or: systemctl --user start dev-proxy)
# `dev-proxy` is an alias for the same thing.

# in a project
npm run dev        # plain dev server, no proxy
npm run dev:host   # proxied mode: fixed upstream port, loopback only

# phone, over USB, once per connection
devhost tunnel         # waits for the device, maps tcp:7357, exits
devhost tunnel --watch # keeps it mapped across reconnects
# `dev-tunnel` is an alias for the same thing.
```

Open `http://unrom.localhost:7357` on either device.

## Notes

- `*.localhost` is reserved for loopback (RFC 6761) and is a secure context, so
  service workers and the rest work over plain HTTP.
- Chromium resolves `*.localhost` itself, including on Android. The Android
  **system** resolver does not, so `curl`, native apps and WebViews on the phone
  need the upstream port mapped separately (`adb reverse tcp:5200 tcp:5200`).
- `adb reverse` mappings are per device and are lost when the cable is
  unplugged; use `dev-tunnel --watch` or the user service.
- `adb reverse` binds as the phone's shell user, so privileged ports (80, 443)
  are unavailable without root. Hence one high port.
- The proxy is a single point of failure by design: one address space, one
  process to manage.

## Test

```sh
npm test            # go test + the black-box suite, ~20s
npm run test:coverage
```

The runtime is Go, so the unit tests are `go test ./...`. The black-box suite is
JavaScript (Node is a dev-only requirement): it builds `.bin/devhost`, spawns it
against a temporary `proxy.json`, runs throwaway upstream HTTP/WebSocket
servers, drives `devhost tunnel` through a fake `adb` on `PATH`, and installs
into a throwaway `HOME`. Hardware and browser behaviour is covered by
[docs/manual-qa.md](docs/manual-qa.md).

## Layout

| path | role |
|---|---|
| `proxy.json` | the registry: proxy port, host → upstream port |
| `cmd/devhost/` | CLI entry point: `proxy` and `tunnel` subcommands |
| `internal/proxy/` | HTTP/WebSocket host-routing proxy |
| `internal/tunnel/` | `adb` device discovery, selection and mapping |
| `internal/config/` | `proxy.json` loading and validation |
| `systemd/` | optional user units |
| `install.sh` | builds the binary, symlinks config and units |
| `test/` | black-box acceptance tests |
| `docs/manual-qa.md` | hardware and browser checks the suite cannot automate |

## License

MIT
