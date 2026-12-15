# OffPing in Go

OffPing's server: one self-contained `offping` binary, no Python or other runtime needed.
It reads the **same `.env` variables** and the **same state files** (`conversations.json`, `answer_cache.json`,
the sleeper's signal files) as the Python bridge, so either one can run, but never both at once.


```text
offping setup [--dir DIR] [--no-service]  guided first-time setup (tests each step, writes settings, starts the service)
offping [run] [--log-file FILE]          poll the gateway phone and answer texts (default)
offping check   (or --check)             check settings and services without sending SMS
offping status                           is it running, when did it last check the inbox, any open outage
offping logs [-n N] [-f]                 recent log lines (journalctl on Linux, offping.log on macOS)
offping pair [--address HOST:PORT]       pair the OffPing companion app (prints its pairing line once)
offping sleeper                          deep-sleep the server between texts (runs as root, like sleeper.py)
offping version
```

Settings come from the environment first, then from the settings file: `OFFPING_ENV`, or `.env` next to the binary
(`KEY=value` or `export KEY=value` lines). `offping setup` writes that file
(mode 0600, the old one kept as `.env.bak`) and, on Linux, a systemd user service; on macOS, a launchd agent.

### Quick start on a new machine

1. Gateway phone: install SMS Gateway for Android, turn on Local Server, tap Start (see `docs/SETUP.md`).
2. Optional: install Ollama (local `AI`) and Claude Code signed in to your plan (`AIPRO`); Tailscale if the phone
   and the computer aren't always on the same Wi-Fi.
3. Run `offping setup`, answer the questions, then text `AI ping` to the gateway phone.

## Build

```bash
cd go && go build -o offping ./cmd/offping
```

For the server (no Go needed there): build on the Mac and copy the binary.

```bash
cd go && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o offping-linux-amd64 ./cmd/offping
```

## Test

```bash
cd go && go vet ./... && go test ./...
```

`internal/bridge/parity_test.go` checks the text handling (GSM-7 cleanup, shortening, splitting into parts, trigger
and PIN routing, tags) against `testdata/parity.json`, answers recorded from OffPing 1.1 (the Python version), so
replies stay byte-for-byte the same. `offping setup` installs the background service (systemd user service or launchd
agent); `offping.service` in this folder is the same unit for a manual install.

## Layout

| Path | Role |
|---|---|
| `cmd/offping` | the command and its subcommands |
| `internal/bridge` | config, text rules, state and tags, gateway with fallback, backends, watchdog, `check` |
| `internal/sleeper` | port of `sleeper.py` |
| `internal/logfile` | size-rotating private log file for `--log-file` |
| `internal/bridge/link.go` | the `Link` interface: `smsgateway` (polls SMS Gateway's API) or `companion` |
| `internal/bridge/companion.go`, `pairing.go` | the companion app's endpoints, queues, pinned TLS and pairing |
| `internal/setup` | `offping setup`: the guided setup and the systemd / launchd service files |

The only dependency outside the standard library is `golang.org/x/text` (the Go project's own module), for the
accent stripping Python does with `unicodedata`.
