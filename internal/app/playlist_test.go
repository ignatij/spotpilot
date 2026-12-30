package app_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/ignatij/spotpilot/internal/app"
	"github.com/ignatij/spotpilot/internal/domain"
)

type fakePlaylistSpotify struct {
	searchByQuery map[string][]domain.Track
	searchCalls   []string
	searchErr     error

	createdName   string
	createdDesc   string
	createdPublic bool
	createdPL     *domain.Playlist
	createErr     error

	addedBatches [][]string
	addErr       error
}

func (f *fakePlaylistSpotify) SearchTracks(_ context.Context, query string, _ int) ([]domain.Track, error) {
	f.searchCalls = append(f.searchCalls, query)
	if f.searchErr != nil {
		return nil, f.searchErr
	}
	return f.searchByQuery[query], nil
}

func (f *fakePlaylistSpotify) CreatePlaylist(_ context.Context, name, description string, public bool) (*domain.Playlist, error) {
	f.createdName = name
	f.createdDesc = description
	f.createdPublic = public
	if f.createErr != nil {
		return nil, f.createErr
	}
	if f.createdPL != nil {
		return f.createdPL, nil
	}
	return &domain.Playlist{
		ID:          "pl-123",
		Name:        name,
		Description: description,
		Public:      public,
		URI:         "spotify:playlist:pl-123",
		URL:         "https://open.spotify.com/playlist/pl-123",
	}, nil
}

func (f *fakePlaylistSpotify) AddPlaylistTracks(_ context.Context, _ string, uris []string) error {
	if f.addErr != nil {
		return f.addErr
	}
	cp := make([]string, len(uris))
	copy(cp, uris)
	f.addedBatches = append(f.addedBatches, cp)
	return nil
}

func TestPlaylistResolve_StrictAndFallbackBehavior(t *testing.T) {
	t.Parallel()

	client := &fakePlaylistSpotify{
		searchByQuery: map[string][]domain.Track{
			// Strict query hits cleanly -> should NOT trigger fallback query.
			`track:"Master of Puppets" artist:Metallica`: {
				{URI: "spotify:track:mop", Title: "Master of Puppets", Artist: "Metallica", Album: "Master of Puppets"},
			},
			// Strict query misses -> triggers fallback query "In Flames Everlost".
			`track:"Everlost (Part II)" artist:"In Flames"`: {},
			`In Flames Everlost`: {
				{URI: "spotify:track:everlost1", Title: "Everlost (Part I)", Artist: "In Flames", Album: "Lunar Strain"},
				{URI: "spotify:track:everlost2", Title: "Everlost (Pt. 2)", Artist: "In Flames", Album: "Lunar Strain"},
			},
			// Both strict and fallback return nothing -> unmatched.
			`track:Nonexistent artist:Nobody`: {},
			`Nobody Nonexistent`:              {},
		},
	}

	uc := app.NewPlaylist(loggedInStore(), client)
	res, err := uc.Resolve(context.Background(), app.ResolveTracksInput{
		RawText: "1. Metallica - Master of Puppets\n2. In Flames - Everlost (Part II)\n3. Nobody - Nonexistent\nMetallica - Master of Puppets",
	})
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}

	if res.Parsed.DuplicatesRemoved != 1 {
		t.Errorf("DuplicatesRemoved = %d, want 1", res.Parsed.DuplicatesRemoved)
	}
	if len(res.Resolutions) != 3 {
		t.Fatalf("len(Resolutions) = %d, want 3", len(res.Resolutions))
	}

	// Track 1: matched via strict only.
	if res.Resolutions[0].Status != domain.ResolutionMatched || res.Resolutions[0].UsedFallback {
		t.Errorf("track 0 = %+v, want matched without fallback", res.Resolutions[0])
	}
	// Track 2: matched via fallback.
	if res.Resolutions[1].Status != domain.ResolutionMatched || !res.Resolutions[1].UsedFallback {
		t.Errorf("track 1 = %+v, want matched via fallback", res.Resolutions[1])
	}
	if res.Resolutions[1].Match == nil || res.Resolutions[1].Match.Track.URI != "spotify:track:everlost2" {
		t.Errorf("track 1 match = %+v, want everlost2", res.Resolutions[1].Match)
	}
	// Track 3: unmatched.
	if res.Resolutions[2].Status != domain.ResolutionUnmatched {
		t.Errorf("track 2 status = %q, want unmatched", res.Resolutions[2].Status)
	}

	// Verify fallback was NOT called for track 1 (1 + 2 + 2 = 5 calls total).
	if len(client.searchCalls) != 5 {
		t.Errorf("search calls = %d (%v), want 5", len(client.searchCalls), client.searchCalls)
	}
}

func TestPlaylistResolve_DirectURISkipsSearch(t *testing.T) {
	t.Parallel()

	client := &fakePlaylistSpotify{}
	uc := app.NewPlaylist(loggedInStore(), client)

	res, err := uc.Resolve(context.Background(), app.ResolveTracksInput{
		RawText: "spotify:track:abc123\nhttps://open.spotify.com/track/def456?si=1",
	})
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if len(client.searchCalls) != 0 {
		t.Fatalf("expected zero search calls for direct URIs, got %v", client.searchCalls)
	}
	if len(res.Resolutions) != 2 || res.Resolutions[0].Match.Track.URI != "spotify:track:abc123" || res.Resolutions[1].Match.Track.URI != "spotify:track:def456" {
		t.Fatalf("unexpected resolutions: %+v", res.Resolutions)
	}
}

func TestPlaylistCreate_BatchesOver100Tracks(t *testing.T) {
	t.Parallel()

	uris := make([]string, 235)
	for i := range uris {
		uris[i] = fmt.Sprintf("spotify:track:%03d", i+1)
	}

	client := &fakePlaylistSpotify{}
	uc := app.NewPlaylist(loggedInStore(), client)

	res, err := uc.Create(context.Background(), app.CommitPlaylistInput{
		Name:        "Big Playlist",
		Description: "Lots of songs",
		Public:      true,
		TrackURIs:   uris,
	})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	if res.AddedCount != 235 {
		t.Errorf("AddedCount = %d, want 235", res.AddedCount)
	}
	if res.BatchesSent != 3 {
		t.Errorf("BatchesSent = %d, want 3", res.BatchesSent)
	}
	if len(client.addedBatches) != 3 {
		t.Fatalf("len(addedBatches) = %d, want 3", len(client.addedBatches))
	}
	if len(client.addedBatches[0]) != 100 || len(client.addedBatches[1]) != 100 || len(client.addedBatches[2]) != 35 {
		t.Errorf("batch sizes = [%d, %d, %d], want [100, 100, 35]",
			len(client.addedBatches[0]), len(client.addedBatches[1]), len(client.addedBatches[2]))
	}
	if client.createdName != "Big Playlist" || client.createdDesc != "Lots of songs" || !client.createdPublic {
		t.Errorf("unexpected create args: name=%q desc=%q public=%v", client.createdName, client.createdDesc, client.createdPublic)
	}
	if res.Playlist == nil || res.Playlist.URL == "" {
		t.Errorf("expected playlist URL, got %+v", res.Playlist)
	}
}

func TestPlaylist_ErrorCategories(t *testing.T) {
	t.Parallel()

	type categorized interface {
		Category() string
	}
	assertCat := func(t *testing.T, err error, want string) {
		t.Helper()
		var c categorized
		if !errors.As(err, &c) {
			t.Fatalf("expected categorized error %q, got %v", want, err)
		}
		if c.Category() != want {
			t.Fatalf("category = %q, want %q", c.Category(), want)
		}
	}

	t.Run("empty input is validation error", func(t *testing.T) {
		uc := app.NewPlaylist(loggedInStore(), &fakePlaylistSpotify{})
		_, err := uc.Resolve(context.Background(), app.ResolveTracksInput{RawText: "  \n  "})
		assertCat(t, err, "validation")
	})

	t.Run("empty playlist name is validation error", func(t *testing.T) {
		uc := app.NewPlaylist(loggedInStore(), &fakePlaylistSpotify{})
		_, err := uc.Create(context.Background(), app.CommitPlaylistInput{Name: "   ", TrackURIs: []string{"spotify:track:1"}})
		assertCat(t, err, "validation")
	})

	t.Run("zero confirmed tracks is not_found", func(t *testing.T) {
		uc := app.NewPlaylist(loggedInStore(), &fakePlaylistSpotify{})
		_, err := uc.Create(context.Background(), app.CommitPlaylistInput{Name: "Empty", TrackURIs: nil})
		assertCat(t, err, "not_found")
	})

	t.Run("missing session returns auth error without launching login", func(t *testing.T) {
		uc := app.NewPlaylist(&fakeStore{session: nil}, &fakePlaylistSpotify{})
		_, err := uc.Resolve(context.Background(), app.ResolveTracksInput{RawText: "Metallica - One"})
		assertCat(t, err, "auth")
	})

	t.Run("expired session propagates auth error", func(t *testing.T) {
		uc := app.NewPlaylist(loggedInStore(), &fakePlaylistSpotify{
			searchErr: domain.ErrNotLoggedIn,
		})
		_, err := uc.Resolve(context.Background(), app.ResolveTracksInput{RawText: "Metallica - One"})
		assertCat(t, err, "auth")
	})
}
