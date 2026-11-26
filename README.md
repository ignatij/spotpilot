# spotpilot

[![CI](https://github.com/ignatij/spotpilot/actions/workflows/ci.yml/badge.svg)](https://github.com/ignatij/spotpilot/actions/workflows/ci.yml)

Control Spotify from the command line — designed for AI agents.

## Why

CLI agents break on interactive prompts, free-form output, and unbounded waits.
`spotpilot` turns Spotify playback into a narrow set of single-purpose commands
that always emit a strict JSON envelope on `stdout`, keep human diagnostics on
`stderr`, and map outcomes to stable exit codes.

## Output contract

Every invocation — including CLI argument, flag, and config validation failures —
writes a single JSON envelope to `stdout` (pass `--plain` for one human-readable
summary line).

**Success:**

```json
{
  "ok": true,
  "command": "play",
  "state": "playing",
  "message": "Playing: Master of Puppets — Metallica",
  "result": {
    "match_type": "track",
    "title": "Master of Puppets",
    "artist": "Metallica"
  }
}
```

**Failure:**

```json
{
  "ok": false,
  "command": "status",
  "state": "not_logged_in",
  "message": "Not logged in"
}
```

### Exit codes

| Code | Category | Envelope `state` | Meaning |
|---|---|---|---|
| `0` | — | `ok`, `playing`, `paused`, `idle` | Success or idempotent no-op |
| `1` | `error` | `error` | Generic / runtime failure |
| `2` | `validation` | `error` | Unknown command, invalid flags/args, or invalid config |
| `3` | `auth` | `not_logged_in` | Missing, expired, or failed authentication |
| `4` | `not_found` | `not_found` | No matching track, album, or artist |

## Design boundaries

- **Adapter-isolated side effects:** Strict inward dependency direction
  (`cmd -> internal/app -> internal/domain`). Application use cases own their
  ports (`SpotifyClient`, `SessionStore`, `LoginPerformer`, `DeviceDetector`,
  `Launcher`, `BrowserLauncher`) so business workflows are unit-tested with
  fakes while browser, keychain, and HTTP side effects stay in
  `internal/integrations/*`.
- **Stdout / stderr separation:** Machine-parseable envelopes go exclusively to
  `stdout`; human-oriented progress and `--debug` logs go to `stderr`.
- **Bounded waits:** Login (`5m`), local desktop device detection (`10s`), web
  player fallback (`15s`), playback verification, and HTTP `Retry-After` waits
  are all explicitly bounded and configurable via YAML or `SPOTPILOT_*` env vars.
- **No-op as success:** `login` when already authenticated, `status` when idle,
  and `codex`/`copilot` setup when already configured all exit `0` with explicit
  state instead of failing.
- **Side-effect-free inspection:** `spotpilot status` never launches Spotify,
  opens a browser, or mutates playback state.

## How authentication works & caveats

`spotpilot` talks to Spotify's unofficial web-player endpoints rather than
requiring a Spotify Developer OAuth app:

- `spotpilot login` launches Chrome or Chromium with an ephemeral temp profile
  (seeded from your local Chrome profile) attached to a localhost Chrome
  DevTools Protocol port, imports Spotify web cookies (`sp_dc`, `sp_key`,
  `sp_t`), tears down the browser process group, and deletes the temp directory.
- Sessions are persisted in the OS keychain (macOS Keychain via `security -i`
  over `stdin`, Linux `secret-service` via `secret-tool` over `stdin` — never
  passing secrets on process `argv`), with a `0600` XDG file fallback.
- Short-lived access tokens are minted on demand from the stored cookies using
  Spotify's web-player TOTP endpoint. By default, TOTP secret tables are fetched
  at runtime from community-maintained GitHub repositories (with a compiled
  fallback); set `SPOTPILOT_TOTP_SECRET_URL` to pin or self-host your own file.
- **Caveats:** Because this relies on unofficial web-player endpoints, upstream
  Spotify changes may break token minting or playback control. Expired sessions
  are not re-imported automatically — re-run `spotpilot login` when you get exit
  code `3` (`not_logged_in`).

## Install

### Homebrew (recommended)

```sh
brew install ignatij/spotpilot/spotpilot
```

### Build from source

```sh
go install github.com/ignatij/spotpilot/cmd/spotpilot@latest
```

Or from a local clone:

```sh
make build
```

## Quick start

```sh
spotpilot login
spotpilot play "Master of Puppets"
spotpilot status
```

## Core commands

- `spotpilot login` — import Spotify web session via bounded CDP browser login
- `spotpilot play "<query>"` — search and play top match on local device (no query resumes)
- `spotpilot pause` — pause playback
- `spotpilot resume` — resume playback
- `spotpilot next` — skip to next track
- `spotpilot previous` — go to previous track
- `spotpilot status` — side-effect-free playback and auth check
- `spotpilot version` — print build version, commit, and build date
- `spotpilot codex setup` — idempotently register tool preferences in `~/.codex/AGENTS.md`
- `spotpilot copilot setup` — idempotently register tool preferences in `~/.copilot/copilot-instructions.md`

## Codex / AI agent setup

Run once after install to register spotpilot inside
[OpenAI Codex](https://github.com/openai/codex) (or any agent reading
`~/.codex/AGENTS.md`):

```sh
spotpilot codex setup
```

For GitHub Copilot CLI (`~/.copilot/copilot-instructions.md`):

```sh
spotpilot copilot setup
```

Both commands are **idempotent** — if the spotpilot instructions are already
present, they exit `0` without modifying the file.

## Documentation

### Functional docs

- [Functional spec](docs/functional/v1-spec.md)
- [Business overview](docs/functional/business-overview.md)
- [Homebrew release guide](docs/functional/releasing-homebrew.md)
- [Codex integration guide](docs/functional/codex-integration.md)
- [Copilot integration guide](docs/functional/copilot-integration.md)

### Technical docs

- [Technical README](docs/technical/README.md)
- [Architecture baseline](docs/technical/architecture.md)
- [Architecture walkthrough](docs/technical/architecture-walkthrough.md)
- [Error model](docs/technical/error-model.md)
- [Output contract](docs/technical/output.md)

## Development

```sh
# full local CI parity
make ci

# run tests
go test ./...

# run the CLI
go run ./cmd/spotpilot status
```
