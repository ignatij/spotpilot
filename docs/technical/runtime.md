# Runtime

## Process Behavior

- Default to deterministic command behavior
- Do not introduce interactive prompts unless a command explicitly opts into interactive behavior
- Keep startup cheap and avoid network calls or heavy initialization before command execution
- Use injected runtime abstractions or writers instead of writing directly to global process I/O in command logic
- Use aliases and shorthand flags conservatively because they expand the compatibility surface
- Mark experimental or hidden features explicitly in both code and docs
- For destructive operations, prefer explicit confirmation flags such as `--yes` in non-interactive usage

## Filesystem Conventions

- Use XDG-style or otherwise platform-standard directories for config, cache, and state
- Keep application files under clearly named `spotpilot` subdirectories
- Default config file name: `config.yaml`
- Credentials are stored in the OS keychain (macOS Keychain / Linux secret-service) with a protected-file fallback when no keychain is available
- Prefer explicit path flags over implicit current-directory behavior unless the working directory is clearly part of the contract
- Normalize and validate path inputs at the boundary
- Filesystem mutations should follow the same dry-run and change-summary conventions as other mutating commands

## Time and Randomness

- Do not introduce abstractions for time or randomness until they are needed
- If they become necessary, wrap them behind small helpers so tests can stay deterministic

## External Process Interactions

- Browser session import launches Chrome/Chromium with a temporary profile over a bounded localhost Chrome DevTools Protocol port; the OS default browser is used only for web-player playback fallback
- Spotify desktop application may be running but is not directly controlled; interaction goes through Spotify's web-player endpoints
- Keep browser-launch logic behind a port so tests can substitute it
- Pass secrets to external credential helpers (`security -i` on macOS, `secret-tool` on Linux) over `stdin`, never on process command-line arguments (`argv`)
- Timeouts for browser login, device discovery, and API calls have conservative bounded defaults and are configurable

## Runtime vs Output Responsibilities

- Runtime/process behavior owns command execution flow and exit-code mapping
- `internal/output` owns envelope models and rendering into JSON or plain text
- Introduce a dedicated runtime package only when concrete cross-cutting runtime concerns justify it
- Defer standardizing progress reporting until real long-running workflows require it
