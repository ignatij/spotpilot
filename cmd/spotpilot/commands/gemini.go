package commands

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/ignatij/spotpilot/internal/output"
)

const geminiInstructionsPath = ".gemini/GEMINI.md"

const geminiToolBlock = `
## Spotpilot (Spotify CLI)
- For prompts about Spotify playback, track search, or creating Spotify playlists, use the ` + "`spotpilot`" + ` CLI.
- Command mappings:
  - play music X -> ` + "`spotpilot play \"X\"`" + `
  - pause -> ` + "`spotpilot pause`" + `
  - resume -> ` + "`spotpilot resume`" + `
  - next -> ` + "`spotpilot next`" + `
  - previous -> ` + "`spotpilot previous`" + `
  - status -> ` + "`spotpilot status`" + `
  - preview playlist from track list -> ` + "`spotpilot playlist create --name \"Name\" --tracks \"Artist - Track\\n...\" --dry-run`" + ` (or ` + "`--file <path>`" + `)
  - create playlist from confirmed URIs -> ` + "`spotpilot playlist create --name \"Name\" --description \"Desc\" --uris \"spotify:track:...\" --yes`" + ` (add ` + "`--public`" + ` if user asks for a public playlist; default is private)
- Playlist workflow:
  1. Run ` + "`spotpilot playlist create --name \"<name>\" --tracks \"...\" --dry-run`" + ` first and inspect the JSON ` + "`result.matched`" + `, ` + "`result.ambiguous`" + `, and ` + "`result.unmatched`" + ` fields.
  2. Present matched, ambiguous (with candidate alternatives), and unmatched tracks to the user and ask for confirmation or swaps if anything is ambiguous.
  3. Commit the confirmed ` + "`spotify:track:...`" + ` URIs in a single call using ` + "`--uris \"...\" --yes`" + ` and report the returned ` + "`result.playlist.url`" + ` plus any skipped or unmatched tracks.
- Always parse JSON stdout as the source of truth and never invent playback or playlist state.
- If authentication is missing or expired (exit code ` + "`3`" + ` / ` + "`not_logged_in`" + `), tell the user to run ` + "`spotpilot login`" + `.
`

func newGeminiCmd(flags *rootFlags) *cobra.Command {
	gemini := &cobra.Command{
		Use:   "gemini",
		Short: "Helpers for integrating spotpilot with Gemini CLI",
	}
	gemini.AddCommand(newGeminiSetupCmd(flags))
	return gemini
}

func newGeminiSetupCmd(flags *rootFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "setup",
		Short: "Inject spotpilot tool preferences into ~/.gemini/GEMINI.md",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			r := renderer(cmd, flags)

			home, err := os.UserHomeDir()
			if err != nil {
				return cmdErr("gemini setup", fmt.Errorf("cannot determine home directory: %w", err))
			}

			instructionsFile := filepath.Join(home, geminiInstructionsPath)
			dir := filepath.Dir(instructionsFile)

			res, msg, err := applyInstructionSetup(instructionSetupSpec{
				targetFile:    instructionsFile,
				targetDir:     dir,
				commandName:   "gemini setup",
				targetLabel:   instructionsFile,
				presentNeedle: "## Spotpilot (Spotify CLI)",
				block:         geminiToolBlock,
			})
			if err != nil {
				return cmdErr("gemini setup", err)
			}

			env := output.Envelope{
				OK:      true,
				Command: "gemini setup",
				State:   output.StateOK,
				Message: msg,
				Result:  res,
			}
			return r.Render(env)
		},
	}
}
