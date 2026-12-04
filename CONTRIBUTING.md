# Contributing

Thanks for taking a look. This is a small tool, so a short checklist keeps it
healthy.

## Before opening a pull request

```sh
gofmt -l .          # should print nothing
go vet ./...
go test -race ./...
```

Keep changes focused. If behaviour changes, update `README.md`; for anything
hardware- or browser-specific, update [docs/manual-qa.md](docs/manual-qa.md) too.

## Where things live

| path | role |
|---|---|
| `cmd/devhost/` | CLI entry point and subcommand dispatch |
| `internal/proxy/` | host routing, reloads, header policy |
| `internal/tunnel/` | `adb` discovery, selection and mapping |
| `internal/config/` | `proxy.json` validation |
| `test/e2e/` | built binary, installer and unit-file tests |
| `systemd/` | user units |
| `proxy.example.json` | template for the gitignored local `proxy.json` |

## Tests

- Pure logic goes next to the package: `httptest` upstreams, a fake `adb`
  implementation, `t.TempDir`.
- Anything that depends on process lifecycle, flags, `install.sh` or systemd
  goes in `test/e2e`.
- The suite must stay green under `-race`.
