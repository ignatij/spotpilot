package commands

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ignatij/spotpilot/internal/app"
	"github.com/ignatij/spotpilot/internal/config"
	"github.com/ignatij/spotpilot/internal/domain"
	"github.com/ignatij/spotpilot/internal/output"
)

type playlistCreateOptions struct {
	name             string
	description      string
	public           bool
	filePath         string
	tracksText       string
	urisText         string
	dryRun           bool
	yes              bool
	interactive      bool
	includeAmbiguous bool
}

type playlistTrackDTO struct {
	URI    string `json:"uri"`
	Title  string `json:"title"`
	Artist string `json:"artist"`
	Album  string `json:"album,omitempty"`
}

type playlistCandidateDTO struct {
	Confidence float64          `json:"confidence"`
	Track      playlistTrackDTO `json:"track"`
}

type playlistMatchedDTO struct {
	Input        string           `json:"input"`
	Confidence   float64          `json:"confidence"`
	UsedFallback bool             `json:"used_fallback,omitempty"`
	Track        playlistTrackDTO `json:"track"`
}

type playlistAmbiguousDTO struct {
	Input      string                 `json:"input"`
	Selected   *playlistTrackDTO      `json:"selected,omitempty"`
	Skipped    bool                   `json:"skipped"`
	Candidates []playlistCandidateDTO `json:"candidates"`
}

type playlistUnmatchedDTO struct {
	Input string `json:"input"`
}

type playlistInfoDTO struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Public      bool   `json:"public"`
	URL         string `json:"url"`
	URI         string `json:"uri,omitempty"`
}

type playlistSummaryDTO struct {
	InputLines        int `json:"input_lines"`
	DuplicatesRemoved int `json:"duplicates_removed"`
	UniqueTracks      int `json:"unique_tracks"`
	MatchedCount      int `json:"matched_count"`
	AmbiguousCount    int `json:"ambiguous_count"`
	UnmatchedCount    int `json:"unmatched_count"`
	AddedCount        int `json:"added_count"`
	SkippedCount      int `json:"skipped_count"`
}

type playlistCreateResultDTO struct {
	DryRun    bool                   `json:"dry_run"`
	Created   bool                   `json:"created"`
	Cancelled bool                   `json:"cancelled,omitempty"`
	Playlist  *playlistInfoDTO       `json:"playlist,omitempty"`
	Summary   playlistSummaryDTO     `json:"summary"`
	Matched   []playlistMatchedDTO   `json:"matched"`
	Ambiguous []playlistAmbiguousDTO `json:"ambiguous"`
	Unmatched []playlistUnmatchedDTO `json:"unmatched"`
}

func newPlaylistCmd(flags *rootFlags, cfgFor func() (config.Config, error)) *cobra.Command {
	playlist := &cobra.Command{
		Use:   "playlist",
		Short: "Create and manage Spotify playlists",
	}
	playlist.AddCommand(newPlaylistCreateCmd(flags, cfgFor, func(cfg config.Config) (*app.Playlist, error) {
		d, err := buildDeps(cfg)
		if err != nil {
			return nil, err
		}
		loginUC := app.NewLogin(d.store, d.loginPerformer)
		return app.NewPlaylist(loginUC, d.playlist), nil
	}))
	return playlist
}

func newPlaylistCreateCmd(
	flags *rootFlags,
	cfgFor func() (config.Config, error),
	buildUC func(config.Config) (*app.Playlist, error),
) *cobra.Command {
	var opts playlistCreateOptions

	cmd := &cobra.Command{
		Use:   "create [tracks]",
		Short: "Create a Spotify playlist from a plain-text track list",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := cfgFor()
			if err != nil {
				return cmdErr("playlist create", err)
			}

			if strings.TrimSpace(opts.name) == "" {
				return cmdErr("playlist create", &output.AppError{
					Cat:     output.CategoryValidation,
					Message: "playlist name is required (--name)",
				})
			}

			rawText, fromStdin, err := readTrackListInput(opts, args, cmd.InOrStdin())
			if err != nil {
				return cmdErr("playlist create", err)
			}

			if err := validatePlaylistCreateOptions(opts, rawText, fromStdin); err != nil {
				return cmdErr("playlist create", err)
			}

			uc, err := buildUC(cfg)
			if err != nil {
				return cmdErr("playlist create", err)
			}

			ctx, cancel := withPlaylistTimeout(cmd.Context(), cfg)
			defer cancel()

			env, err := executePlaylistCreate(ctx, uc, opts, rawText, cfg, cmd.InOrStdin(), cmd.ErrOrStderr())
			if err != nil {
				return cmdErr("playlist create", err)
			}

			return renderer(cmd, flags).Render(env)
		},
	}

	cmd.Flags().StringVar(&opts.name, "name", "", "name of the Spotify playlist to create (required)")
	cmd.Flags().StringVar(&opts.description, "description", "", "optional description for the Spotify playlist")
	cmd.Flags().BoolVar(&opts.public, "public", false, "make the playlist public (default: private)")
	cmd.Flags().StringVar(&opts.filePath, "file", "", "path to a plain-text file containing the track list")
	cmd.Flags().StringVar(&opts.tracksText, "tracks", "", "inline plain-text track list (newline-separated)")
	cmd.Flags().StringVar(&opts.urisText, "uris", "", "comma- or newline-separated Spotify track URIs or URLs (skips search)")
	cmd.Flags().BoolVar(&opts.dryRun, "dry-run", false, "resolve tracks and show the review summary without creating a playlist")
	cmd.Flags().BoolVar(&opts.yes, "yes", false, "confirm playlist creation without interactive prompts")
	cmd.Flags().BoolVar(&opts.interactive, "interactive", false, "interactively review matches, pick/skip ambiguous tracks, and confirm")
	cmd.Flags().BoolVar(&opts.includeAmbiguous, "include-ambiguous", false, "in --yes mode, include the top candidate for ambiguous tracks")

	return cmd
}

func validatePlaylistCreateOptions(opts playlistCreateOptions, rawText string, fromStdin bool) error {
	if strings.TrimSpace(opts.name) == "" {
		return &output.AppError{
			Cat:     output.CategoryValidation,
			Message: "playlist name is required (--name)",
		}
	}
	if opts.interactive && fromStdin {
		return &output.AppError{
			Cat:     output.CategoryValidation,
			Message: "--interactive cannot be used when reading tracks from stdin; pass --file or --tracks",
		}
	}
	if strings.TrimSpace(rawText) == "" {
		return &output.AppError{
			Cat:     output.CategoryValidation,
			Message: "track list input is empty",
		}
	}
	return nil
}

func readTrackListInput(opts playlistCreateOptions, args []string, stdin io.Reader) (raw string, fromStdin bool, err error) {
	sources := 0
	if opts.filePath != "" {
		sources++
	}
	if opts.tracksText != "" {
		sources++
	}
	if opts.urisText != "" {
		sources++
	}
	if len(args) > 0 {
		sources++
	}
	if sources > 1 {
		return "", false, &output.AppError{
			Cat:     output.CategoryValidation,
			Message: "specify only one track input source (--file, --tracks, --uris, or positional argument)",
		}
	}

	if opts.urisText != "" {
		uris, badToken, ok := domain.ParseTrackURIs(opts.urisText)
		if !ok {
			return "", false, &output.AppError{
				Cat:     output.CategoryValidation,
				Message: fmt.Sprintf("invalid Spotify track URI %q in --uris", badToken),
			}
		}
		if len(uris) == 0 {
			return "", false, &output.AppError{
				Cat:     output.CategoryValidation,
				Message: "no Spotify track URIs provided in --uris",
			}
		}
		return strings.Join(uris, "\n"), false, nil
	}

	if opts.filePath != "" {
		cleanPath := filepath.Clean(opts.filePath)
		data, readErr := os.ReadFile(cleanPath)
		if readErr != nil {
			return "", false, &output.AppError{
				Cat:     output.CategoryValidation,
				Message: fmt.Sprintf("cannot read track list file %s", cleanPath),
				Err:     readErr,
			}
		}
		return string(data), false, nil
	}

	if opts.tracksText != "" {
		return opts.tracksText, false, nil
	}

	if len(args) == 1 {
		return args[0], false, nil
	}

	if stdin == nil || isTerminalReader(stdin) {
		return "", false, &output.AppError{
			Cat:     output.CategoryValidation,
			Message: "no track list provided; pass --file, --tracks, --uris, or pipe tracks via stdin",
		}
	}

	data, readErr := io.ReadAll(stdin)
	if readErr != nil {
		return "", true, fmt.Errorf("reading track list from stdin: %w", readErr)
	}
	return string(data), true, nil
}

func executePlaylistCreate(
	ctx context.Context,
	uc *app.Playlist,
	opts playlistCreateOptions,
	rawText string,
	cfg config.Config,
	in io.Reader,
	errOut io.Writer,
) (output.Envelope, error) {
	resolved, err := uc.Resolve(ctx, app.ResolveTracksInput{RawText: rawText})
	if err != nil {
		return output.Envelope{}, err
	}

	dto, ambiguousIndices := buildInitialPlaylistResultDTO(resolved)

	// Strictly non-interactive by default (per runtime contract): interactive
	// prompts run only when the caller explicitly passes --interactive.
	interactive := opts.interactive && !opts.dryRun
	previewOnly := opts.dryRun || (!opts.yes && !interactive)

	if previewOnly {
		dto.DryRun = true
		dto.Created = false
		dto.Summary.SkippedCount = dto.Summary.AmbiguousCount
		if cfg.Plain || cfg.Verbose {
			writePlaylistReviewSummary(errOut, opts.name, opts.public, resolved)
		}
		msg := buildDryRunMessage(opts.name, dto.Summary, !opts.dryRun)
		return output.Envelope{
			OK:      true,
			Command: "playlist create",
			State:   output.StateOK,
			Message: msg,
			Result:  dto,
		}, nil
	}

	// Build the confirmed URI list either interactively or automatically (--yes),
	// preserving original input order.
	selectedByIndex := make(map[int]string, len(ambiguousIndices))

	if interactive {
		writePlaylistReviewSummary(errOut, opts.name, opts.public, resolved)
		var confirmed bool
		selectedByIndex, confirmed = runInteractivePlaylistReview(in, errOut, opts.name, opts.public, resolved, &dto, ambiguousIndices)
		if !confirmed {
			dto.Created = false
			dto.Cancelled = true
			return output.Envelope{
				OK:      true,
				Command: "playlist create",
				State:   output.StateOK,
				Message: fmt.Sprintf("Cancelled creating playlist %q", strings.TrimSpace(opts.name)),
				Result:  dto,
			}, nil
		}
	} else {
		// --yes mode
		if cfg.Plain || cfg.Verbose {
			writePlaylistReviewSummary(errOut, opts.name, opts.public, resolved)
		}
		skippedAmbiguous := 0
		for i, resIdx := range ambiguousIndices {
			r := resolved.Resolutions[resIdx]
			if opts.includeAmbiguous && len(r.Alternatives) > 0 {
				top := r.Alternatives[0].Track
				trackDTO := toPlaylistTrackDTO(top)
				dto.Ambiguous[i].Selected = &trackDTO
				dto.Ambiguous[i].Skipped = false
				selectedByIndex[resIdx] = top.URI
			} else {
				dto.Ambiguous[i].Skipped = true
				skippedAmbiguous++
			}
		}
		dto.Summary.SkippedCount = skippedAmbiguous
	}

	confirmedURIs := make([]string, 0, len(resolved.Resolutions))
	for idx, r := range resolved.Resolutions {
		if r.Status == domain.ResolutionMatched && r.Match != nil {
			confirmedURIs = append(confirmedURIs, r.Match.Track.URI)
		} else if uri, ok := selectedByIndex[idx]; ok && uri != "" {
			confirmedURIs = append(confirmedURIs, uri)
		}
	}

	commitRes, err := uc.Create(ctx, app.CommitPlaylistInput{
		Name:        opts.name,
		Description: opts.description,
		Public:      opts.public,
		TrackURIs:   confirmedURIs,
	})
	if err != nil {
		return output.Envelope{}, err
	}

	dto.Created = true
	dto.Summary.AddedCount = commitRes.AddedCount
	if commitRes.Playlist != nil {
		dto.Playlist = &playlistInfoDTO{
			ID:          commitRes.Playlist.ID,
			Name:        commitRes.Playlist.Name,
			Description: commitRes.Playlist.Description,
			Public:      commitRes.Playlist.Public,
			URL:         commitRes.Playlist.URL,
			URI:         commitRes.Playlist.URI,
		}
	}

	return output.Envelope{
		OK:      true,
		Command: "playlist create",
		State:   output.StateOK,
		Message: buildCreatedPlaylistMessage(dto),
		Result:  dto,
	}, nil
}

func buildInitialPlaylistResultDTO(resolved *app.ResolveTracksResult) (playlistCreateResultDTO, []int) {
	dto := playlistCreateResultDTO{
		Summary: playlistSummaryDTO{
			InputLines:        resolved.Parsed.InputLines,
			DuplicatesRemoved: resolved.Parsed.DuplicatesRemoved,
			UniqueTracks:      len(resolved.Parsed.Queries),
		},
		Matched:   make([]playlistMatchedDTO, 0),
		Ambiguous: make([]playlistAmbiguousDTO, 0),
		Unmatched: make([]playlistUnmatchedDTO, 0),
	}

	ambiguousIndices := make([]int, 0)
	for idx, r := range resolved.Resolutions {
		switch r.Status {
		case domain.ResolutionMatched:
			dto.Summary.MatchedCount++
			if r.Match != nil {
				dto.Matched = append(dto.Matched, playlistMatchedDTO{
					Input:        r.Query.RawLine,
					Confidence:   r.Match.Score,
					UsedFallback: r.UsedFallback,
					Track:        toPlaylistTrackDTO(r.Match.Track),
				})
			}
		case domain.ResolutionAmbiguous:
			dto.Summary.AmbiguousCount++
			ambiguousIndices = append(ambiguousIndices, idx)
			cands := make([]playlistCandidateDTO, 0, len(r.Alternatives))
			for _, alt := range r.Alternatives {
				cands = append(cands, playlistCandidateDTO{
					Confidence: alt.Score,
					Track:      toPlaylistTrackDTO(alt.Track),
				})
			}
			dto.Ambiguous = append(dto.Ambiguous, playlistAmbiguousDTO{
				Input:      r.Query.RawLine,
				Skipped:    true,
				Candidates: cands,
			})
		default:
			dto.Summary.UnmatchedCount++
			dto.Unmatched = append(dto.Unmatched, playlistUnmatchedDTO{
				Input: r.Query.RawLine,
			})
		}
	}

	return dto, ambiguousIndices
}

func toPlaylistTrackDTO(t domain.Track) playlistTrackDTO {
	return playlistTrackDTO{
		URI:    t.URI,
		Title:  t.Title,
		Artist: t.Artist,
		Album:  t.Album,
	}
}

func writePlaylistReviewSummary(w io.Writer, name string, public bool, resolved *app.ResolveTracksResult) {
	if w == nil {
		return
	}
	visibility := "private"
	if public {
		visibility = "public"
	}
	_, _ = fmt.Fprintf(w, "\nPlaylist Review: %q (%s)\n", strings.TrimSpace(name), visibility)
	if resolved.Parsed.DuplicatesRemoved > 0 {
		_, _ = fmt.Fprintf(w, "Parsed %d unique tracks (%d duplicates removed)\n", len(resolved.Parsed.Queries), resolved.Parsed.DuplicatesRemoved)
	} else {
		_, _ = fmt.Fprintf(w, "Parsed %d unique tracks\n", len(resolved.Parsed.Queries))
	}

	var matched, ambiguous, unmatched []domain.TrackResolution
	for _, r := range resolved.Resolutions {
		switch r.Status {
		case domain.ResolutionMatched:
			matched = append(matched, r)
		case domain.ResolutionAmbiguous:
			ambiguous = append(ambiguous, r)
		default:
			unmatched = append(unmatched, r)
		}
	}

	_, _ = fmt.Fprintf(w, "\nMatched (%d):\n", len(matched))
	if len(matched) == 0 {
		_, _ = fmt.Fprintln(w, "  (none)")
	}
	for _, r := range matched {
		if r.Match == nil {
			continue
		}
		_, _ = fmt.Fprintf(w, "  ✓ %s -> %s\n", r.Query.RawLine, formatTrackSummary(r.Match.Track))
	}

	if len(ambiguous) > 0 {
		_, _ = fmt.Fprintf(w, "\nAmbiguous (%d):\n", len(ambiguous))
		for _, r := range ambiguous {
			_, _ = fmt.Fprintf(w, "  ? %s\n", r.Query.RawLine)
			for i, alt := range r.Alternatives {
				_, _ = fmt.Fprintf(w, "      %d) %s (score: %.2f)\n", i+1, formatTrackSummary(alt.Track), alt.Score)
			}
		}
	}

	if len(unmatched) > 0 {
		_, _ = fmt.Fprintf(w, "\nUnmatched (%d):\n", len(unmatched))
		for _, r := range unmatched {
			_, _ = fmt.Fprintf(w, "  ✗ %s\n", r.Query.RawLine)
		}
	}
	_, _ = fmt.Fprintln(w)
}

func formatTrackSummary(t domain.Track) string {
	if strings.TrimSpace(t.Title) == "" && strings.TrimSpace(t.Artist) == "" {
		return t.URI
	}
	label := fmt.Sprintf("%s - %s", t.Artist, t.Title)
	if strings.TrimSpace(t.Album) != "" {
		return fmt.Sprintf("%s [%s]", label, t.Album)
	}
	return label
}

func runInteractivePlaylistReview(
	in io.Reader,
	errOut io.Writer,
	name string,
	public bool,
	resolved *app.ResolveTracksResult,
	dto *playlistCreateResultDTO,
	ambiguousIndices []int,
) (selectedByIndex map[int]string, confirmed bool) {
	scanner := bufio.NewScanner(in)
	selectedByIndex = make(map[int]string, len(ambiguousIndices))
	skipped := 0

	for i, resIdx := range ambiguousIndices {
		r := resolved.Resolutions[resIdx]
		if len(r.Alternatives) == 0 {
			dto.Ambiguous[i].Skipped = true
			skipped++
			continue
		}

		_, _ = fmt.Fprintf(errOut, "Select match for %q [1-%d, s=skip] (default: s): ", r.Query.RawLine, len(r.Alternatives))
		if !scanner.Scan() {
			dto.Ambiguous[i].Skipped = true
			return nil, false
		}
		choice := strings.TrimSpace(strings.ToLower(scanner.Text()))
		if choice == "" || choice == "s" || choice == "skip" {
			dto.Ambiguous[i].Skipped = true
			skipped++
			continue
		}

		idx, err := strconv.Atoi(choice)
		if err != nil || idx < 1 || idx > len(r.Alternatives) {
			_, _ = fmt.Fprintf(errOut, "Invalid selection %q — skipping track.\n", choice)
			dto.Ambiguous[i].Skipped = true
			skipped++
			continue
		}

		picked := r.Alternatives[idx-1].Track
		trackDTO := toPlaylistTrackDTO(picked)
		dto.Ambiguous[i].Selected = &trackDTO
		dto.Ambiguous[i].Skipped = false
		selectedByIndex[resIdx] = picked.URI
	}
	dto.Summary.SkippedCount = skipped

	totalConfirmed := dto.Summary.MatchedCount + len(selectedByIndex)
	if totalConfirmed == 0 {
		_, _ = fmt.Fprintln(errOut, "No tracks confirmed to add.")
		return nil, false
	}

	visibility := "private"
	if public {
		visibility = "public"
	}
	_, _ = fmt.Fprintf(errOut, "Create %s playlist %q with %d tracks? [y/N]: ", visibility, strings.TrimSpace(name), totalConfirmed)
	if !scanner.Scan() {
		return nil, false
	}
	answer := strings.TrimSpace(strings.ToLower(scanner.Text()))
	if answer != "y" && answer != "yes" {
		return nil, false
	}
	return selectedByIndex, true
}

func buildDryRunMessage(name string, s playlistSummaryDTO, autoPreview bool) string {
	prefix := "Dry run"
	if autoPreview {
		prefix = "Preview only"
	}
	return fmt.Sprintf("%s for %q: %d matched, %d ambiguous, %d unmatched — re-run with --yes to create or --interactive to review",
		prefix, strings.TrimSpace(name), s.MatchedCount, s.AmbiguousCount, s.UnmatchedCount)
}

func buildCreatedPlaylistMessage(dto playlistCreateResultDTO) string {
	name := ""
	url := ""
	if dto.Playlist != nil {
		name = dto.Playlist.Name
		url = dto.Playlist.URL
	}

	details := []string{fmt.Sprintf("%d added", dto.Summary.AddedCount)}
	if dto.Summary.SkippedCount > 0 {
		details = append(details, fmt.Sprintf("%d skipped", dto.Summary.SkippedCount))
	}
	if dto.Summary.UnmatchedCount > 0 {
		details = append(details, fmt.Sprintf("%d unmatched", dto.Summary.UnmatchedCount))
	}

	msg := fmt.Sprintf("Created playlist %q (%s)", name, strings.Join(details, ", "))
	if url != "" {
		msg += ": " + url
	}
	return msg
}

func isTerminalReader(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}
