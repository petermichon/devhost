# Manual QA

The automated suite (`go test ./...`) runs the real proxy and a fake `adb`, so it
covers routing, reloads, header hygiene, WebSockets and the tunnel's device
selection. A few things genuinely need hardware, a browser or a user session.
Run this list before a release that touches `internal/proxy` or `internal/tunnel`.

## Phone over USB

- [ ] `adb devices` lists the phone as `device` (accept the debugging prompt).
- [ ] `oneport-tunnel --watch` maps once, then `adb reverse --list` shows
      `tcp:7357 tcp:7357`.
- [ ] On the phone's Chrome, open one of your hostnames (for example
      `http://app.localhost:7357`) and confirm the app loads.
- [ ] A native app/WebView can reach the `"phone"` upstream at
      `http://127.0.0.1:7357` (the system resolver does not know
      `*.localhost`; map an upstream port only if the tool cannot use a
      hostname).
- [ ] Unplug and replug the cable: `--watch` re-applies the mapping without a
      restart, and the log does not loop (each notice appears once).

## HMR through the tunnel

- [ ] With `npm run dev:host` running, edit a component: the phone updates
      without a manual reload.
- [ ] Leave the page open for a minute; the WebSocket stays connected.
- [ ] Restart the dev server: the page reconnects.

## Browser assumptions

- [ ] `devtools → console → isSecureContext` is `true` on `*.localhost`.
- [ ] A service worker registers on a `*.localhost` origin.
- [ ] Absolute redirects from the dev server land on a working URL (the proxy
      does not rewrite `Location`).

## Multiple devices

- [ ] Two phones, no `ANDROID_SERIAL`: the watcher logs one hint and keeps
      running; neither device is mapped.
- [ ] With `ANDROID_SERIAL=<serial>`: only that device is mapped.
- [ ] Unplug the selected device: the watcher keeps waiting and maps it again
      when it returns.

## systemd

- [ ] After a fresh login (or reboot), `systemctl --user is-active oneport-proxy
      oneport-tunnel` is `active` for both.
- [ ] `kill -9` the proxy: systemd restarts it within ~2 seconds.
- [ ] Editing `proxy.json` applies within a second; changing `port` logs a
      restart hint instead of silently misrouting.
- [ ] `systemctl --user restart oneport-proxy` moves the listener to the new port.
