# Open Questions

## Active Decisions

- Any future cross-cutting runtime or infrastructure package should be introduced only when concrete adapters justify it
- Progress-reporting conventions should be defined only when real long-running workflows appear
- YAML output support is deferred beyond v1; reconsider if user or agent demand emerges

## Resolved Decisions

- **Durable local state storage**: credentials stored in OS keychain (macOS Keychain / Linux secret-service) with a protected-file fallback; resolved as part of v1 spec alignment
- **Exit-code numbering**: `0` success/no-op, `1` generic error, `2` validation, `3` auth (`not_logged_in`), `4` not found (`not_found`)
