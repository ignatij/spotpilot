package app

import (
	"context"
	"strings"

	"github.com/ignatij/spotpilot/internal/domain"
)

const playlistTrackSearchLimit = 5

// ResolveTracksInput is the input for resolving a plain-text track list.
type ResolveTracksInput struct {
	RawText string
}

// ResolveTracksResult holds parsed stats and per-track resolution outcomes.
type ResolveTracksResult struct {
	Parsed      domain.ParseResult
	Resolutions []domain.TrackResolution
}

// CommitPlaylistInput is the input for creating a Spotify playlist and adding
// confirmed track URIs in batches.
type CommitPlaylistInput struct {
	Name        string
	Description string
	Public      bool
	TrackURIs   []string
}

// CommitPlaylistResult holds the created playlist and batching stats.
type CommitPlaylistResult struct {
	Playlist    *domain.Playlist
	AddedCount  int
	BatchesSent int
}

// Playlist orchestrates plain-text track resolution and Spotify playlist creation.
type Playlist struct {
	store   SessionStore
	spotify PlaylistClient
}

// NewPlaylist creates a Playlist use case.
func NewPlaylist(store SessionStore, spotify PlaylistClient) *Playlist {
	return &Playlist{store: store, spotify: spotify}
}

func (u *Playlist) ensureSession(ctx context.Context) error {
	sess, err := u.store.Load(ctx)
	if err != nil {
		return err
	}
	if !hasSessionCookie(sess, "sp_dc") {
		return &appError{
			cat: catAuth,
			msg: "not logged in — run 'spotpilot login' first",
		}
	}
	return nil
}

// Resolve parses the plain-text track list, checks for a saved Spotify session,
// and resolves each unique track using a two-step strict + fallback lookup.
// Unlike playback commands, playlist operations never auto-launch Chrome login.
func (u *Playlist) Resolve(ctx context.Context, in ResolveTracksInput) (*ResolveTracksResult, error) {
	parsed := domain.ParseTrackList(in.RawText)
	if len(parsed.Queries) == 0 {
		return nil, &appError{cat: catValidation, msg: "no tracks found in input"}
	}

	if err := u.ensureSession(ctx); err != nil {
		return nil, err
	}

	resolutions := make([]domain.TrackResolution, 0, len(parsed.Queries))
	for _, q := range parsed.Queries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		resolution, err := u.resolveOne(ctx, q)
		if err != nil {
			return nil, wrapDomainError(err)
		}
		resolutions = append(resolutions, resolution)
	}

	return &ResolveTracksResult{
		Parsed:      parsed,
		Resolutions: resolutions,
	}, nil
}

func (u *Playlist) resolveOne(ctx context.Context, q domain.TrackQuery) (domain.TrackResolution, error) {
	if q.TrackURI != "" {
		return domain.TrackResolution{
			Query:  q,
			Status: domain.ResolutionMatched,
			Match: &domain.ScoredTrack{
				Track: domain.Track{URI: q.TrackURI},
				Score: 1.0,
			},
		}, nil
	}

	strictQuery := domain.StrictSearchQuery(q)
	strictCandidates, err := u.spotify.SearchTracks(ctx, strictQuery, playlistTrackSearchLimit)
	if err != nil {
		return domain.TrackResolution{}, err
	}

	resolution := domain.ClassifyCandidates(q, strictCandidates, false)
	if resolution.Status == domain.ResolutionMatched {
		return resolution, nil
	}

	fallbackQuery := domain.FallbackSearchQuery(q)
	if fallbackQuery == "" || fallbackQuery == strictQuery {
		return resolution, nil
	}

	fallbackCandidates, err := u.spotify.SearchTracks(ctx, fallbackQuery, playlistTrackSearchLimit)
	if err != nil {
		return domain.TrackResolution{}, err
	}

	combined := make([]domain.Track, 0, len(strictCandidates)+len(fallbackCandidates))
	combined = append(combined, strictCandidates...)
	combined = append(combined, fallbackCandidates...)
	return domain.ClassifyCandidates(q, combined, true), nil
}

// Create creates the Spotify playlist and adds track URIs in sequential batches
// of up to domain.MaxPlaylistBatchSize (100) URIs per request.
func (u *Playlist) Create(ctx context.Context, in CommitPlaylistInput) (*CommitPlaylistResult, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, &appError{cat: catValidation, msg: "playlist name is required"}
	}

	batches := domain.ChunkURIs(in.TrackURIs, domain.MaxPlaylistBatchSize)
	if len(batches) == 0 {
		return nil, &appError{cat: catNotFound, msg: "no confirmed tracks to add to playlist"}
	}

	if err := u.ensureSession(ctx); err != nil {
		return nil, err
	}

	pl, err := u.spotify.CreatePlaylist(ctx, name, strings.TrimSpace(in.Description), in.Public)
	if err != nil {
		return nil, wrapDomainError(err)
	}

	added := 0
	for _, batch := range batches {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := u.spotify.AddPlaylistTracks(ctx, pl.ID, batch); err != nil {
			return nil, wrapDomainError(err)
		}
		added += len(batch)
	}

	return &CommitPlaylistResult{
		Playlist:    pl,
		AddedCount:  added,
		BatchesSent: len(batches),
	}, nil
}
