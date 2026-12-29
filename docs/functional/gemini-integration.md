# Integrating Spotpilot with Gemini CLI

This guide shows how to connect a local Gemini CLI agent to `spotpilot` for
Spotify playback control and creating Spotify playlists from plain-text track
lists.

## Quick setup

Run:

```sh
spotpilot gemini setup
```

This idempotently creates or updates:

```text
~/.gemini/GEMINI.md
```

with a `## Spotpilot (Spotify CLI)` instructions block that teaches Gemini to:

- use `spotpilot` for Spotify playback and playlist creation requests
- preview plain-text track lists with `spotpilot playlist create --dry-run` first
- show matched, ambiguous (with candidate alternatives), and unmatched tracks to
  the user for confirmation or swaps
- commit the confirmed `spotify:track:...` URIs directly via `--uris "..." --yes`
  and return the resulting Spotify playlist URL
- parse JSON `stdout` as the source of truth and direct the user to
  `spotpilot login` when authentication is missing or expired (exit code `3`)

## Example playlist flow with Gemini

1. User asks Gemini:
   > Create a private Spotify playlist called "Melodic Metal" from this list:
   > 1. Metallica - Master of Puppets
   > 2. In Flames - Everlost (Part II)
   > 3. Opeth - Bleak [Blackwater Park]

2. Gemini runs a dry-run preview:
   ```sh
   spotpilot playlist create --name "Melodic Metal" --tracks $'1. Metallica - Master of Puppets\n2. In Flames - Everlost (Part II)\n3. Opeth - Bleak [Blackwater Park]' --dry-run
   ```

3. Gemini inspects the JSON `result.matched`, `result.ambiguous`, and
   `result.unmatched` fields, reviews any ambiguous candidates with the user,
   and commits the confirmed URIs:
   ```sh
   spotpilot playlist create --name "Melodic Metal" --uris "spotify:track:...,spotify:track:...,spotify:track:..." --yes
   ```

4. Gemini returns the final `result.playlist.url` and notes any skipped or
   unmatched tracks.
