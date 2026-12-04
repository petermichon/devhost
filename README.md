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
./install.sh            # symlink config, commands and systemd units
./install.sh --enable   # also run them as user services, now and at login
```

The repository stays the source of truth: `~/.config/dev` becomes a symlink to
this checkout, so editing `proxy.json` here is the only config step and
`git pull` is the only update.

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
dev-proxy          # start the proxy (or: systemctl --user start dev-proxy)

# in a project
npm run dev        # plain dev server, no proxy
npm run dev:host   # proxied mode: fixed upstream port, loopback only

# phone, over USB, once per connection
dev-tunnel         # waits for the device, maps tcp:7357, exits
dev-tunnel --watch # keeps it mapped across reconnects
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
npm test            # proxy, tunnel and install.sh, ~20s, no dependencies
npm run test:coverage
```

The suite is black-box: it spawns the real proxy against a temporary
`proxy.json`, runs throwaway upstream HTTP/WebSocket servers, drives
`bin/dev-tunnel` through a fake `adb` on `PATH`, and installs into a throwaway
`HOME`. Hardware and browser behaviour is covered by
[docs/manual-qa.md](docs/manual-qa.md).

## Layout

| path | role |
|---|---|
| `proxy.json` | the registry: proxy port, host → upstream port |
| `proxy.mjs` | dependency-free HTTP/WebSocket host-routing proxy |
| `bin/dev-proxy` | runs the proxy |
| `bin/dev-tunnel` | maps the proxy port onto a USB-connected phone |
| `systemd/` | optional user units |
| `install.sh` | symlinks everything into place |
| `test/` | black-box tests for the proxy and the tunnel helper |
| `docs/manual-qa.md` | hardware and browser checks the suite cannot automate |

## License

MIT
