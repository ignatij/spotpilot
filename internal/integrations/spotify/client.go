// Package spotify implements the SpotifyClient port against the Spotify Web API.
package spotify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ignatij/spotpilot/internal/domain"
)

const (
	searchResultLimit        = 5
	defaultRateLimitRetries  = 1
	defaultMaxRetryAfter     = 5 * time.Second
	playlistRateLimitRetries = 3
	playlistMaxRetryAfter    = 30 * time.Second
	defaultMissingRetryAfter = 1 * time.Second
)

// Client implements the app.SpotifyClient and app.PlaylistClient ports.
type Client struct {
	http          *http.Client
	baseURL       string
	tokenProvider func(context.Context) (Token, error)
	sleep         func(context.Context, time.Duration) error
	debug         debugLogger

	mu        sync.Mutex
	lastToken Token
}

// New creates a Spotify API client. token is a function that returns the
// current Bearer token, allowing session refresh without recreating the client.
func New(tokenProvider func(context.Context) (Token, error)) *Client {
	return &Client{
		http:          &http.Client{Timeout: 10 * time.Second},
		baseURL:       "https://api.spotify.com/v1",
		tokenProvider: tokenProvider,
		sleep:         sleepWithContext,
	}
}

func (c *Client) WithDebugWriter(w io.Writer) *Client {
	c.debug = debugLogger{w: w}
	return c
}

func (c *Client) authHeader(ctx context.Context) (string, error) {
	tok, err := c.token(ctx)
	if err != nil {
		return "", err
	}
	return "Bearer " + tok.AccessToken, nil
}

func (c *Client) token(ctx context.Context) (Token, error) {
	c.mu.Lock()
	if c.lastToken.AccessToken != "" && time.Until(c.lastToken.ExpiresAt) > time.Minute {
		tok := c.lastToken
		c.mu.Unlock()
		return tok, nil
	}
	c.mu.Unlock()

	tok, err := c.tokenProvider(ctx)
	if err != nil {
		return Token{}, err
	}

	c.mu.Lock()
	c.lastToken = tok
	c.mu.Unlock()
	return tok, nil
}

func (c *Client) invalidateToken() {
	c.mu.Lock()
	c.lastToken = Token{}
	c.mu.Unlock()
}

func (c *Client) do(ctx context.Context, method, path string, body string) (*http.Response, error) {
	return c.doWithRetry(ctx, method, path, body, defaultRateLimitRetries, defaultMaxRetryAfter)
}

func (c *Client) doWithRetry(ctx context.Context, method, path string, body string, maxRateLimitRetries int, maxRetryAfter time.Duration) (*http.Response, error) {
	refreshedAuth := false
	rateLimitAttempts := 0

	sleepFn := c.sleep
	if sleepFn == nil {
		sleepFn = sleepWithContext
	}

	for {
		auth, err := c.authHeader(ctx)
		if err != nil {
			return nil, err
		}

		var bodyReader io.Reader
		if body != "" {
			bodyReader = strings.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", auth)
		req.Header.Set("Content-Type", "application/json")

		resp, err := c.http.Do(req)
		if err != nil {
			return nil, err
		}

		// On 401 Unauthorized, invalidate the cached token and retry once via
		// the token provider so expired tokens refresh cleanly.
		if resp.StatusCode == http.StatusUnauthorized && !refreshedAuth {
			refreshedAuth = true
			_ = resp.Body.Close()
			c.invalidateToken()
			continue
		}

		// On 429 Too Many Requests, honor Retry-After with bounded retries.
		if resp.StatusCode == http.StatusTooManyRequests && rateLimitAttempts < maxRateLimitRetries {
			retryAfter, ok := retryAfterDuration(resp)
			if !ok || retryAfter <= 0 {
				// Only apply a short default wait for multi-retry workflows (e.g. playlists).
				if maxRateLimitRetries <= defaultRateLimitRetries {
					return resp, nil
				}
				retryAfter = defaultMissingRetryAfter
			}
			if retryAfter > maxRetryAfter {
				return resp, nil
			}
			rateLimitAttempts++
			_ = resp.Body.Close()
			if err := sleepFn(ctx, retryAfter); err != nil {
				return nil, err
			}
			continue
		}

		return resp, nil
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Search searches Spotify for tracks, albums, and artists, returning the
// highest-priority match (track > album > artist).
func (c *Client) Search(ctx context.Context, query string) (*domain.MatchResult, error) {
	resp, err := c.do(ctx, http.MethodGet,
		fmt.Sprintf("/search?q=%s&type=track,album,artist&limit=%d", encodeQuery(query), searchResultLimit),
		"")
	if err != nil {
		return nil, fmt.Errorf("spotify search: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, apiError(resp)
	}

	var sr searchResponse
	if err := json.NewDecoder(resp.Body).Decode(&sr); err != nil {
		return nil, fmt.Errorf("decoding search response: %w", err)
	}
	c.debug.dumpJSON(fmt.Sprintf("web search response for query %q", query), sr)

	match := matchResultFromSearchResponse(query, sr)
	if match == nil {
		c.debug.printf("web search produced no match for query=%q", query)
		return nil, nil
	}
	c.debug.printf("web search matched type=%s uri=%s for query=%q", match.Type, match.PlaybackURI(), query)
	return c.hydrateMatch(ctx, match), nil
}

func matchResultFromSearchResponse(_ string, sr searchResponse) *domain.MatchResult {
	// Trust Spotify's ranking: take the first result across tracks, albums, artists.
	// The public API returns items in relevance order; position 0 is the top hit.
	if len(sr.Tracks.Items) > 0 {
		item := sr.Tracks.Items[0]
		artist := firstArtistItemName(item.Artists)
		return &domain.MatchResult{
			Type:  domain.MatchTypeTrack,
			Track: &domain.Track{URI: item.URI, Title: item.Name, Artist: artist, Album: item.Album.Name},
		}
	}
	if len(sr.Albums.Items) > 0 {
		item := sr.Albums.Items[0]
		artist := firstArtistItemName(item.Artists)
		return &domain.MatchResult{
			Type:  domain.MatchTypeAlbum,
			Album: &domain.Album{URI: item.URI, Name: item.Name, Artist: artist},
		}
	}
	if len(sr.Artists.Items) > 0 {
		item := sr.Artists.Items[0]
		return &domain.MatchResult{
			Type:   domain.MatchTypeArtist,
			Artist: &domain.Artist{URI: item.URI, Name: item.Name},
		}
	}
	return nil
}

func firstArtistItemName(artists []artistItem) string {
	if len(artists) == 0 {
		return ""
	}
	return artists[0].Name
}

func (c *Client) hydrateMatch(ctx context.Context, match *domain.MatchResult) *domain.MatchResult {
	if match == nil {
		return nil
	}
	if !matchNeedsHydration(match) {
		return match
	}
	kind, id, ok := spotifyURITypeAndID(match.PlaybackURI())
	if !ok {
		return match
	}

	switch kind {
	case "track":
		if hydrated, err := c.getTrack(ctx, id); err == nil && hydrated != nil {
			return &domain.MatchResult{Type: domain.MatchTypeTrack, Track: hydrated}
		}
	case "album":
		if hydrated, err := c.getAlbum(ctx, id); err == nil && hydrated != nil {
			return &domain.MatchResult{Type: domain.MatchTypeAlbum, Album: hydrated}
		}
	case "artist":
		if hydrated, err := c.getArtist(ctx, id); err == nil && hydrated != nil {
			return &domain.MatchResult{Type: domain.MatchTypeArtist, Artist: hydrated}
		}
	}
	return match
}

func matchNeedsHydration(match *domain.MatchResult) bool {
	if match == nil {
		return false
	}
	switch match.Type {
	case domain.MatchTypeTrack:
		if match.Track == nil {
			return true
		}
		return strings.TrimSpace(match.Track.URI) == "" || strings.TrimSpace(match.Track.Title) == "" || strings.TrimSpace(match.Track.Artist) == ""
	case domain.MatchTypeAlbum:
		if match.Album == nil {
			return true
		}
		return strings.TrimSpace(match.Album.URI) == "" || strings.TrimSpace(match.Album.Name) == "" || strings.TrimSpace(match.Album.Artist) == ""
	case domain.MatchTypeArtist:
		if match.Artist == nil {
			return true
		}
		return strings.TrimSpace(match.Artist.URI) == "" || strings.TrimSpace(match.Artist.Name) == ""
	default:
		return false
	}
}

func spotifyURITypeAndID(uri string) (kind string, id string, ok bool) {
	parts := strings.Split(strings.TrimSpace(uri), ":")
	if len(parts) < 3 || !strings.EqualFold(parts[0], "spotify") {
		return "", "", false
	}
	kind = strings.TrimSpace(parts[1])
	id = strings.TrimSpace(parts[2])
	if kind == "" || id == "" {
		return "", "", false
	}
	return kind, id, true
}

func (c *Client) getTrack(ctx context.Context, id string) (*domain.Track, error) {
	resp, err := c.do(ctx, http.MethodGet, fmt.Sprintf("/tracks/%s", id), "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, apiError(resp)
	}
	var item trackItem
	if err := json.NewDecoder(resp.Body).Decode(&item); err != nil {
		return nil, err
	}
	artist := ""
	if len(item.Artists) > 0 {
		artist = item.Artists[0].Name
	}
	return &domain.Track{URI: item.URI, Title: item.Name, Artist: artist, Album: item.Album.Name}, nil
}

func (c *Client) getAlbum(ctx context.Context, id string) (*domain.Album, error) {
	resp, err := c.do(ctx, http.MethodGet, fmt.Sprintf("/albums/%s", id), "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, apiError(resp)
	}
	var item albumItem
	if err := json.NewDecoder(resp.Body).Decode(&item); err != nil {
		return nil, err
	}
	artist := ""
	if len(item.Artists) > 0 {
		artist = item.Artists[0].Name
	}
	return &domain.Album{URI: item.URI, Name: item.Name, Artist: artist}, nil
}

func (c *Client) getArtist(ctx context.Context, id string) (*domain.Artist, error) {
	resp, err := c.do(ctx, http.MethodGet, fmt.Sprintf("/artists/%s", id), "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, apiError(resp)
	}
	var item artistItem
	if err := json.NewDecoder(resp.Body).Decode(&item); err != nil {
		return nil, err
	}
	return &domain.Artist{URI: item.URI, Name: item.Name}, nil
}

// Play starts playback of uri on deviceID.
func (c *Client) Play(ctx context.Context, deviceID string, uri string) error {
	body := fmt.Sprintf(`{"context_uri":"%s"}`, uri)
	if strings.HasPrefix(strings.TrimSpace(uri), "spotify:track:") {
		body = fmt.Sprintf(`{"uris":[%q]}`, strings.TrimSpace(uri))
	}
	resp, err := c.do(ctx, http.MethodPut,
		fmt.Sprintf("/me/player/play?device_id=%s", deviceID), body)
	if err != nil {
		return fmt.Errorf("spotify play: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return apiError(resp)
	}
	return nil
}

// Pause pauses playback on deviceID.
func (c *Client) Pause(ctx context.Context, deviceID string) error {
	resp, err := c.do(ctx, http.MethodPut,
		fmt.Sprintf("/me/player/pause?device_id=%s", deviceID), "")
	if err != nil {
		return fmt.Errorf("spotify pause: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return apiError(resp)
	}
	return nil
}

// Resume resumes playback on deviceID.
func (c *Client) Resume(ctx context.Context, deviceID string) error {
	resp, err := c.do(ctx, http.MethodPut,
		fmt.Sprintf("/me/player/play?device_id=%s", deviceID), "")
	if err != nil {
		return fmt.Errorf("spotify resume: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return apiError(resp)
	}
	return nil
}

// Next skips to the next track.
func (c *Client) Next(ctx context.Context, deviceID string) error {
	resp, err := c.do(ctx, http.MethodPost,
		fmt.Sprintf("/me/player/next?device_id=%s", deviceID), "")
	if err != nil {
		return fmt.Errorf("spotify next: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return apiError(resp)
	}
	return nil
}

// Previous skips to the previous track.
func (c *Client) Previous(ctx context.Context, deviceID string) error {
	resp, err := c.do(ctx, http.MethodPost,
		fmt.Sprintf("/me/player/previous?device_id=%s", deviceID), "")
	if err != nil {
		return fmt.Errorf("spotify previous: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return apiError(resp)
	}
	return nil
}

// CurrentPlayback returns the current playback state.
func (c *Client) CurrentPlayback(ctx context.Context) (*domain.CurrentPlayback, error) {
	resp, err := c.do(ctx, http.MethodGet, "/me/player", "")
	if err != nil {
		return nil, fmt.Errorf("spotify current playback: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNoContent {
		// No active player.
		return &domain.CurrentPlayback{State: domain.PlaybackStateIdle}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, apiError(resp)
	}

	var pr playerResponse
	if err := json.NewDecoder(resp.Body).Decode(&pr); err != nil {
		return nil, fmt.Errorf("decoding player response: %w", err)
	}

	pb := &domain.CurrentPlayback{}
	if pr.IsPlaying {
		pb.State = domain.PlaybackStatePlaying
	} else {
		pb.State = domain.PlaybackStatePaused
	}
	if pr.Device.ID != "" {
		pb.Device = &domain.Device{
			ID:   pr.Device.ID,
			Name: pr.Device.Name,
			Type: pr.Device.Type,
		}
	}
	if pr.Item.URI != "" {
		artist := ""
		if len(pr.Item.Artists) > 0 {
			artist = pr.Item.Artists[0].Name
		}
		pb.Track = &domain.Track{
			URI:    pr.Item.URI,
			Title:  pr.Item.Name,
			Artist: artist,
			Album:  pr.Item.Album.Name,
		}
	}
	return pb, nil
}

// ListDevices returns available Spotify devices.
func (c *Client) ListDevices(ctx context.Context) ([]domain.Device, error) {
	resp, err := c.do(ctx, http.MethodGet, "/me/player/devices", "")
	if err != nil {
		return nil, fmt.Errorf("spotify list devices: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, apiError(resp)
	}

	var dr devicesResponse
	if err := json.NewDecoder(resp.Body).Decode(&dr); err != nil {
		return nil, fmt.Errorf("decoding devices response: %w", err)
	}

	devices := make([]domain.Device, 0, len(dr.Devices))
	for _, d := range dr.Devices {
		devices = append(devices, domain.Device{
			ID:       d.ID,
			Name:     d.Name,
			Type:     d.Type,
			IsActive: d.IsActive,
		})
	}
	return devices, nil
}

// SearchTracks searches Spotify specifically for tracks and returns up to limit candidates.
func (c *Client) SearchTracks(ctx context.Context, query string, limit int) ([]domain.Track, error) {
	if limit <= 0 {
		limit = searchResultLimit
	}
	// Use fast retry policy on public search so HybridClient can fail over to
	// SearchView quickly when Spotify rate-limits api.spotify.com/v1/search.
	resp, err := c.do(
		ctx,
		http.MethodGet,
		fmt.Sprintf("/search?q=%s&type=track&limit=%d", encodeQuery(query), limit),
		"",
	)
	if err != nil {
		return nil, fmt.Errorf("spotify track search: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, apiError(resp)
	}

	var sr searchResponse
	if err := json.NewDecoder(resp.Body).Decode(&sr); err != nil {
		return nil, fmt.Errorf("decoding track search response: %w", err)
	}
	c.debug.dumpJSON(fmt.Sprintf("web track search response for query %q", query), sr.Tracks)

	tracks := make([]domain.Track, 0, len(sr.Tracks.Items))
	for _, item := range sr.Tracks.Items {
		tracks = append(tracks, mapTrackItem(item))
	}
	return tracks, nil
}

// CreatePlaylist creates a new Spotify playlist for the authenticated user.
func (c *Client) CreatePlaylist(ctx context.Context, name, description string, public bool) (*domain.Playlist, error) {
	payload, err := json.Marshal(createPlaylistRequest{
		Name:        name,
		Description: description,
		Public:      public,
	})
	if err != nil {
		return nil, fmt.Errorf("encoding create playlist request: %w", err)
	}

	resp, err := c.doWithRetry(
		ctx,
		http.MethodPost,
		"/me/playlists",
		string(payload),
		playlistRateLimitRetries,
		playlistMaxRetryAfter,
	)
	if err != nil {
		return nil, fmt.Errorf("spotify create playlist: %w", err)
	}

	// Fall back to /users/{user_id}/playlists if /me/playlists is unavailable.
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		_ = resp.Body.Close()
		userID, userErr := c.currentUserID(ctx)
		if userErr != nil {
			return nil, fmt.Errorf("spotify create playlist: %w", userErr)
		}
		resp, err = c.doWithRetry(
			ctx,
			http.MethodPost,
			fmt.Sprintf("/users/%s/playlists", url.PathEscape(userID)),
			string(payload),
			playlistRateLimitRetries,
			playlistMaxRetryAfter,
		)
		if err != nil {
			return nil, fmt.Errorf("spotify create playlist: %w", err)
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("spotify create playlist: status 403 (insufficient permissions — run 'spotpilot login' again)")
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("spotify create playlist: %w", apiError(resp))
	}

	var pr playlistResponse
	if err := json.NewDecoder(resp.Body).Decode(&pr); err != nil {
		return nil, fmt.Errorf("decoding playlist response: %w", err)
	}

	webURL := strings.TrimSpace(pr.ExternalURLs.Spotify)
	if webURL == "" && pr.ID != "" {
		webURL = fmt.Sprintf("https://open.spotify.com/playlist/%s", pr.ID)
	}
	return &domain.Playlist{
		ID:          pr.ID,
		Name:        pr.Name,
		Description: pr.Description,
		Public:      pr.Public,
		URI:         pr.URI,
		URL:         webURL,
	}, nil
}

// AddPlaylistTracks appends a batch of track URIs to the given Spotify playlist.
func (c *Client) AddPlaylistTracks(ctx context.Context, playlistID string, uris []string) error {
	if len(uris) == 0 {
		return nil
	}
	payload, err := json.Marshal(addPlaylistItemsRequest{URIs: uris})
	if err != nil {
		return fmt.Errorf("encoding add playlist tracks request: %w", err)
	}

	escapedID := url.PathEscape(strings.TrimSpace(playlistID))
	resp, err := c.doWithRetry(
		ctx,
		http.MethodPost,
		fmt.Sprintf("/playlists/%s/items", escapedID),
		string(payload),
		playlistRateLimitRetries,
		playlistMaxRetryAfter,
	)
	if err != nil {
		return fmt.Errorf("spotify add playlist tracks: %w", err)
	}

	// Fall back to legacy /tracks path if /items is not supported by an endpoint.
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		_ = resp.Body.Close()
		resp, err = c.doWithRetry(
			ctx,
			http.MethodPost,
			fmt.Sprintf("/playlists/%s/tracks", escapedID),
			string(payload),
			playlistRateLimitRetries,
			playlistMaxRetryAfter,
		)
		if err != nil {
			return fmt.Errorf("spotify add playlist tracks: %w", err)
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("spotify add playlist tracks: status 403 (insufficient permissions — run 'spotpilot login' again)")
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("spotify add playlist tracks: %w", apiError(resp))
	}
	return nil
}

func (c *Client) currentUserID(ctx context.Context) (string, error) {
	resp, err := c.doWithRetry(ctx, http.MethodGet, "/me", "", playlistRateLimitRetries, playlistMaxRetryAfter)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", apiError(resp)
	}
	var profile userProfileResponse
	if err := json.NewDecoder(resp.Body).Decode(&profile); err != nil {
		return "", fmt.Errorf("decoding user profile: %w", err)
	}
	if strings.TrimSpace(profile.ID) == "" {
		return "", errors.New("missing Spotify user ID in /me response")
	}
	return profile.ID, nil
}

func mapTrackItem(item trackItem) domain.Track {
	artists := make([]string, 0, len(item.Artists))
	for _, a := range item.Artists {
		if name := strings.TrimSpace(a.Name); name != "" {
			artists = append(artists, name)
		}
	}
	primary := ""
	if len(artists) > 0 {
		primary = artists[0]
	}
	return domain.Track{
		URI:     item.URI,
		Title:   item.Name,
		Artist:  primary,
		Artists: artists,
		Album:   item.Album.Name,
	}
}

func apiError(resp *http.Response) error {
	if resp.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("%w: spotify API error: status %d", domain.ErrNotLoggedIn, resp.StatusCode)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		if retryAfter, ok := retryAfterDuration(resp); ok {
			return fmt.Errorf("spotify API error: status %d retry_after=%s", resp.StatusCode, retryAfter)
		}
	}
	return fmt.Errorf("spotify API error: status %d", resp.StatusCode)
}

func retryAfterDuration(resp *http.Response) (time.Duration, bool) {
	value := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if value == "" {
		return 0, false
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		return time.Duration(seconds) * time.Second, true
	}
	if seconds, err := strconv.ParseFloat(value, 64); err == nil {
		return time.Duration(seconds * float64(time.Second)), true
	}
	if t, err := http.ParseTime(value); err == nil {
		d := time.Until(t)
		if d < 0 {
			return 0, true
		}
		return d, true
	}
	return 0, false
}

func encodeQuery(q string) string {
	return url.QueryEscape(q)
}

func (c *Client) transferPlayback(ctx context.Context, deviceID string) error {
	if strings.TrimSpace(deviceID) == "" {
		return nil
	}
	body := fmt.Sprintf(`{"device_ids":[%q],"play":false}`, deviceID)
	resp, err := c.do(ctx, http.MethodPut, "/me/player", body)
	if err != nil {
		return fmt.Errorf("spotify transfer playback: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return apiError(resp)
	}
	return nil
}

func init() {
	_ = errors.New // ensure errors is used if needed
}
