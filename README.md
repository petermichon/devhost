<p align="center">
  <img src="docs/assets/hero.svg" alt="oneport: stable hostnames for local apps, on laptop and phone" width="100%">
</p>

<h1 align="center">oneport</h1>

<p align="center">
  <a href="https://github.com/pxmr/oneport/actions/workflows/ci.yml"><img src="https://github.com/pxmr/oneport/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/pxmr/oneport" alt="Go version"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/pxmr/oneport" alt="License"></a>
</p>

Vite hands each project the next free port: 5173, 5174, 5175. Restart a server,
or let an agent do it, and the origin changes, so cookies, localStorage and
service workers reset. That is why oneport gives every app a fixed hostname on
one port. The URL never changes. There is no plugin or project config: the only contract
is a dev server on a known port, from your normal script or a separate one.

```text
http://app.localhost:9023 -> 127.0.0.1:5173
```

## Run

Requires Go 1.23+. The phone tunnel also needs `adb`.

```sh
git clone https://github.com/pxmr/oneport.git
cd oneport
./install.sh --enable   # or: ./install.sh && oneport proxy
```

Point `proxy.json` at your ports. It is created from `proxy.example.json` on
first run.

```json
{
  "port": 9023,
  "phone": 8023,
  "apps": {
    "app.localhost": 5173,
    "admin.localhost": 3000,
    "api.localhost": 8080
  }
}
```

Start each dev server on its own fixed port, bound to `127.0.0.1`. Pin it so
it cannot drift; for Vite that is `--port 5173 --strictPort`. Any fixed port
works, and the number only has to stay the same. Use your usual command or a
separate one such as `npm run dev:host`, then open
`http://app.localhost:9023`.

The same hostname works on a USB-connected phone. The tunnel starts with
`--enable`; otherwise run `oneport tunnel --watch`.

[Configuration notes](docs/notes.md) · [Contributing](CONTRIBUTING.md) · [MIT](LICENSE)
