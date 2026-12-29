package spotify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ignatij/spotpilot/internal/domain"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func jsonResponse(status int, body any, headers map[string]string) *http.Response {
	var raw string
	switch v := body.(type) {
	case string:
		raw = v
	default:
		b, _ := json.Marshal(v)
		raw = string(b)
	}
	h := make(http.Header)
	h.Set("Content-Type", "application/json")
	for k, val := range headers {
		h.Set(k, val)
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(raw)),
	}
}

func TestClientSearchTracks_EncodesQueryAndReturnsTracks(t *testing.T) {
	t.Parallel()

	var capturedQuery string
	var capturedType string
	var capturedLimit string

	client := New(func(context.Context) (Token, error) {
		return Token{AccessToken: "tok-1", ExpiresAt: time.Now().Add(time.Hour)}, nil
	})
	client.http = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			capturedQuery = r.URL.Query().Get("q")
			capturedType = r.URL.Query().Get("type")
			capturedLimit = r.URL.Query().Get("limit")
			return jsonResponse(http.StatusOK, searchResponse{
				Tracks: trackPage{Items: []trackItem{
					{
						URI:     "spotify:track:everlost2",
						Name:    "Everlost (Part II)",
						Artists: []artistItem{{Name: "In Flames"}, {Name: "Guest"}},
						Album: struct {
							Name string `json:"name"`
						}{Name: "Lunar Strain"},
					},
				}},
			}, nil), nil
		}),
	}

	tracks, err := client.SearchTracks(context.Background(), `track:"Everlost (Part II)" artist:"In Flames"`, 5)
	if err != nil {
		t.Fatalf("SearchTracks failed: %v", err)
	}
	if capturedQuery != `track:"Everlost (Part II)" artist:"In Flames"` {
		t.Errorf("decoded query = %q, want exact query", capturedQuery)
	}
	if capturedType != "track" || capturedLimit != "5" {
		t.Errorf("type=%q limit=%q, want track and 5", capturedType, capturedLimit)
	}
	if len(tracks) != 1 {
		t.Fatalf("len(tracks) = %d, want 1", len(tracks))
	}
	if tracks[0].URI != "spotify:track:everlost2" || tracks[0].Artist != "In Flames" || len(tracks[0].Artists) != 2 || tracks[0].Album != "Lunar Strain" {
		t.Errorf("unexpected track: %+v", tracks[0])
	}
}

func TestClientDo_401TriggersTokenRefreshAndRetry(t *testing.T) {
	t.Parallel()

	tokenCalls := 0
	var seenAuthHeaders []string

	client := New(func(context.Context) (Token, error) {
		tokenCalls++
		return Token{
			AccessToken: "tok-" + string(rune('0'+tokenCalls)),
			ExpiresAt:   time.Now().Add(time.Hour),
		}, nil
	})
	client.http = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seenAuthHeaders = append(seenAuthHeaders, r.Header.Get("Authorization"))
			if len(seenAuthHeaders) == 1 {
				return jsonResponse(http.StatusUnauthorized, `{"error":"expired"}`, nil), nil
			}
			return jsonResponse(http.StatusOK, searchResponse{
				Tracks: trackPage{Items: []trackItem{{URI: "spotify:track:ok", Name: "OK", Artists: []artistItem{{Name: "Artist"}}}}},
			}, nil), nil
		}),
	}

	tracks, err := client.SearchTracks(context.Background(), "track:OK", 5)
	if err != nil {
		t.Fatalf("expected retry after 401 to succeed, got: %v", err)
	}
	if len(tracks) != 1 || tracks[0].URI != "spotify:track:ok" {
		t.Fatalf("unexpected tracks: %+v", tracks)
	}
	if tokenCalls != 2 {
		t.Errorf("tokenProvider calls = %d, want 2", tokenCalls)
	}
	if len(seenAuthHeaders) != 2 || seenAuthHeaders[0] != "Bearer tok-1" || seenAuthHeaders[1] != "Bearer tok-2" {
		t.Errorf("auth headers = %v, want [Bearer tok-1, Bearer tok-2]", seenAuthHeaders)
	}
}

func TestClientDo_401TwiceReturnsErrNotLoggedIn(t *testing.T) {
	t.Parallel()

	client := New(func(context.Context) (Token, error) {
		return Token{AccessToken: "stale", ExpiresAt: time.Now().Add(time.Hour)}, nil
	})
	client.http = &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return jsonResponse(http.StatusUnauthorized, `{"error":"invalid"}`, nil), nil
		}),
	}

	_, err := client.SearchTracks(context.Background(), "track:Test", 5)
	if !errors.Is(err, domain.ErrNotLoggedIn) {
		t.Fatalf("expected domain.ErrNotLoggedIn, got: %v", err)
	}
}

func TestClientPlaylist_429RespectsRetryAfterWithBoundedRetries(t *testing.T) {
	t.Parallel()

	t.Run("retries on 429 and succeeds", func(t *testing.T) {
		t.Parallel()

		attempts := 0
		var slept []time.Duration

		client := New(func(context.Context) (Token, error) {
			return Token{AccessToken: "tok", ExpiresAt: time.Now().Add(time.Hour)}, nil
		})
		client.sleep = func(_ context.Context, d time.Duration) error {
			slept = append(slept, d)
			return nil
		}
		client.http = &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				attempts++
				if attempts == 1 {
					return jsonResponse(http.StatusTooManyRequests, `{}`, map[string]string{"Retry-After": "2"}), nil
				}
				if attempts == 2 {
					return jsonResponse(http.StatusTooManyRequests, `{}`, map[string]string{"Retry-After": "4"}), nil
				}
				return jsonResponse(http.StatusCreated, `{"snapshot_id":"snap-1"}`, nil), nil
			}),
		}

		err := client.AddPlaylistTracks(context.Background(), "pl-1", []string{"spotify:track:1"})
		if err != nil {
			t.Fatalf("expected 429 retry to succeed, got: %v", err)
		}
		if attempts != 3 {
			t.Errorf("attempts = %d, want 3", attempts)
		}
		if len(slept) != 2 || slept[0] != 2*time.Second || slept[1] != 4*time.Second {
			t.Errorf("slept = %v, want [2s, 4s]", slept)
		}
	})

	t.Run("stops after bounded retries when 429 persists", func(t *testing.T) {
		t.Parallel()

		attempts := 0
		client := New(func(context.Context) (Token, error) {
			return Token{AccessToken: "tok", ExpiresAt: time.Now().Add(time.Hour)}, nil
		})
		client.sleep = func(context.Context, time.Duration) error { return nil }
		client.http = &http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				attempts++
				return jsonResponse(http.StatusTooManyRequests, `{}`, map[string]string{"Retry-After": "1"}), nil
			}),
		}

		err := client.AddPlaylistTracks(context.Background(), "pl-1", []string{"spotify:track:1"})
		if err == nil {
			t.Fatal("expected rate-limit error after exhausting bounded retries")
		}
		// 1 initial attempt + 3 bounded retries = 4 total attempts.
		if attempts != 4 {
			t.Errorf("attempts = %d, want 4", attempts)
		}
	})
}

func TestClientCreateAndAddPlaylistTracks_PrimaryAndFallbackPaths(t *testing.T) {
	t.Parallel()

	t.Run("primary /me/playlists and /playlists/{id}/items", func(t *testing.T) {
		t.Parallel()

		var createBody createPlaylistRequest
		var addBody addPlaylistItemsRequest

		client := New(func(context.Context) (Token, error) {
			return Token{AccessToken: "tok", ExpiresAt: time.Now().Add(time.Hour)}, nil
		})
		client.http = &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/v1/me/playlists":
					_ = json.NewDecoder(r.Body).Decode(&createBody)
					return jsonResponse(http.StatusCreated, map[string]any{
						"id":          "pl-abc",
						"name":        createBody.Name,
						"description": createBody.Description,
						"public":      createBody.Public,
						"uri":         "spotify:playlist:pl-abc",
						"external_urls": map[string]string{
							"spotify": "https://open.spotify.com/playlist/pl-abc",
						},
					}, nil), nil
				case r.Method == http.MethodPost && r.URL.Path == "/v1/playlists/pl-abc/items":
					_ = json.NewDecoder(r.Body).Decode(&addBody)
					return jsonResponse(http.StatusCreated, `{"snapshot_id":"snap-1"}`, nil), nil
				default:
					return jsonResponse(http.StatusNotFound, `{}`, nil), nil
				}
			}),
		}

		pl, err := client.CreatePlaylist(context.Background(), "Road Trip", "Highway songs", false)
		if err != nil {
			t.Fatalf("CreatePlaylist failed: %v", err)
		}
		if pl.ID != "pl-abc" || pl.URL != "https://open.spotify.com/playlist/pl-abc" || pl.Public {
			t.Fatalf("unexpected playlist: %+v", pl)
		}
		if createBody.Name != "Road Trip" || createBody.Description != "Highway songs" || createBody.Public {
			t.Errorf("unexpected createBody: %+v", createBody)
		}

		if err := client.AddPlaylistTracks(context.Background(), pl.ID, []string{"spotify:track:1", "spotify:track:2"}); err != nil {
			t.Fatalf("AddPlaylistTracks failed: %v", err)
		}
		if len(addBody.URIs) != 2 || addBody.URIs[0] != "spotify:track:1" {
			t.Errorf("unexpected addBody: %+v", addBody)
		}
	})

	t.Run("falls back to /users/{id}/playlists and /tracks on 404", func(t *testing.T) {
		t.Parallel()

		var paths []string
		client := New(func(context.Context) (Token, error) {
			return Token{AccessToken: "tok", ExpiresAt: time.Now().Add(time.Hour)}, nil
		})
		client.http = &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				paths = append(paths, r.Method+" "+r.URL.Path)
				switch r.URL.Path {
				case "/v1/me/playlists":
					return jsonResponse(http.StatusNotFound, `{}`, nil), nil
				case "/v1/me":
					return jsonResponse(http.StatusOK, `{"id":"user-42"}`, nil), nil
				case "/v1/users/user-42/playlists":
					return jsonResponse(http.StatusCreated, `{"id":"pl-legacy","name":"Mix","uri":"spotify:playlist:pl-legacy"}`, nil), nil
				case "/v1/playlists/pl-legacy/items":
					return jsonResponse(http.StatusNotFound, `{}`, nil), nil
				case "/v1/playlists/pl-legacy/tracks":
					return jsonResponse(http.StatusCreated, `{"snapshot_id":"snap-2"}`, nil), nil
				default:
					return jsonResponse(http.StatusInternalServerError, `{}`, nil), nil
				}
			}),
		}

		pl, err := client.CreatePlaylist(context.Background(), "Mix", "", true)
		if err != nil {
			t.Fatalf("CreatePlaylist fallback failed: %v", err)
		}
		if pl.URL != "https://open.spotify.com/playlist/pl-legacy" {
			t.Errorf("expected fallback URL, got %q", pl.URL)
		}
		if err := client.AddPlaylistTracks(context.Background(), pl.ID, []string{"spotify:track:1"}); err != nil {
			t.Fatalf("AddPlaylistTracks fallback failed: %v", err)
		}
		if len(paths) != 5 {
			t.Errorf("paths = %v, want 5 requests across primary and fallback", paths)
		}
	})
}

func TestTracksFromSearchviewPayload(t *testing.T) {
	t.Parallel()

	payload := map[string]any{
		"results": map[string]any{
			"tracks": map[string]any{
				"hits": []any{
					map[string]any{
						"uri":  "spotify:track:1",
						"name": "Everlost (Part II)",
						"artists": []any{
							map[string]any{"name": "In Flames"},
						},
						"album": map[string]any{"name": "Lunar Strain"},
					},
				},
			},
			"topHit": map[string]any{
				"hits": []any{
					map[string]any{
						"uri":  "spotify:track:1", // duplicate
						"name": "Everlost (Part II)",
					},
					map[string]any{
						"uri":  "spotify:track:2",
						"name": "Everlost (Part I)",
						"artists": []any{
							map[string]any{"name": "In Flames"},
						},
					},
				},
			},
		},
	}

	tracks := tracksFromSearchviewPayload(payload, 5)
	if len(tracks) != 2 {
		t.Fatalf("len(tracks) = %d, want 2 (%+v)", len(tracks), tracks)
	}
	if tracks[0].URI != "spotify:track:1" || tracks[0].Album != "Lunar Strain" || tracks[1].URI != "spotify:track:2" {
		t.Errorf("unexpected parsed tracks: %+v", tracks)
	}
}

func TestHybridSearchTracks_StickyFailoverOn429(t *testing.T) {
	t.Parallel()

	webCalls := 0
	connectCalls := 0

	webClient := New(func(context.Context) (Token, error) {
		return Token{AccessToken: "tok", ExpiresAt: time.Now().Add(time.Hour)}, nil
	})
	webClient.http = &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			webCalls++
			// Long Retry-After (>5s) triggers immediate 429 return to HybridClient.
			return jsonResponse(http.StatusTooManyRequests, `{}`, map[string]string{"Retry-After": "30"}), nil
		}),
	}

	connectHTTP := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			connectCalls++
			if r.URL.Host == "api-partner.spotify.com" {
				return jsonResponse(http.StatusOK, map[string]any{
					"data": map[string]any{
						"searchV2": map[string]any{
							"tracksV2": map[string]any{
								"items": []any{
									map[string]any{
										"item": map[string]any{
											"data": map[string]any{
												"uri":          "spotify:track:pf1",
												"name":         "Yellow",
												"albumOfTrack": map[string]any{"name": "Parachutes"},
												"artists": map[string]any{
													"items": []any{
														map[string]any{"profile": map[string]any{"name": "Coldplay"}},
													},
												},
											},
										},
									},
								},
							},
						},
					},
				}, nil), nil
			}
			return jsonResponse(http.StatusBadRequest, ``, nil), nil
		}),
	}
	connectClient := &ConnectClient{
		web:  webClient,
		http: connectHTTP,
		session: &connectSession{
			token:           Token{AccessToken: "tok", ExpiresAt: time.Now().Add(time.Hour)},
			clientToken:     "ctok",
			clientTokenTill: time.Now().Add(time.Hour),
			clientVersion:   "1.3.17.472",
			deviceID:        "dev-1",
		},
	}

	hybrid := NewHybridClient(webClient, connectClient)

	for range 3 {
		tracks, err := hybrid.SearchTracks(context.Background(), "track:Yellow artist:Coldplay", 5)
		if err != nil {
			t.Fatalf("HybridClient.SearchTracks failed: %v", err)
		}
		if len(tracks) != 1 || tracks[0].URI != "spotify:track:pf1" || tracks[0].Album != "Parachutes" {
			t.Fatalf("unexpected tracks: %+v", tracks)
		}
	}

	if webCalls != 1 {
		t.Errorf("webCalls = %d, want 1 (sticky failover after first 429)", webCalls)
	}
	if connectCalls != 3 {
		t.Errorf("connectCalls = %d, want 3", connectCalls)
	}
}

func TestSanitizeSearchViewQuery(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		want string
	}{
		{`track:"Everlost (Part II)" artist:"In Flames"`, "In Flames Everlost (Part II)"},
		{`track:Yellow artist:Coldplay`, "Coldplay Yellow"},
		{`In Flames Acoustic Medley`, "In Flames Acoustic Medley"},
	}
	for _, tc := range tests {
		if got := sanitizeSearchViewQuery(tc.in); got != tc.want {
			t.Errorf("sanitizeSearchViewQuery(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestConnectClient_CreateAndAddPlaylistTracksViaSpclient(t *testing.T) {
	t.Parallel()

	var seenRequests []string
	var permLevel string
	var addedItems int

	connectHTTP := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seenRequests = append(seenRequests, r.Method+" "+r.URL.Path)
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/playlist/v2/playlist":
				return jsonResponse(http.StatusOK, `{"uri":"spotify:playlist:sp123","revision":"rev1"}`, nil), nil
			case r.Method == http.MethodPost && r.URL.Path == "/playlist-permission/v1/playlist/sp123/permission/base":
				var body map[string]string
				_ = json.NewDecoder(r.Body).Decode(&body)
				permLevel = body["permission_level"]
				return jsonResponse(http.StatusOK, `{"resultingPermission":{"permissionLevel":"BLOCKED"}}`, nil), nil
			case r.Method == http.MethodGet && r.URL.Path == "/playlist/v2/playlist/sp123":
				return jsonResponse(http.StatusOK, `{"ownerUsername":"ignatij"}`, nil), nil
			case r.Method == http.MethodPost && r.URL.Path == "/playlist/v2/user/ignatij/rootlist/changes":
				return jsonResponse(http.StatusOK, `{"revision":"rev2"}`, nil), nil
			case r.Method == http.MethodPost && r.URL.Path == "/playlist/v2/playlist/sp123/changes":
				var body struct {
					Deltas []struct {
						Ops []struct {
							Add struct {
								Items []map[string]string `json:"items"`
							} `json:"add"`
						} `json:"ops"`
					} `json:"deltas"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				if len(body.Deltas) > 0 && len(body.Deltas[0].Ops) > 0 {
					addedItems = len(body.Deltas[0].Ops[0].Add.Items)
				}
				return jsonResponse(http.StatusOK, `{"revision":"rev3"}`, nil), nil
			default:
				return jsonResponse(http.StatusNotFound, `{}`, nil), nil
			}
		}),
	}

	cc := &ConnectClient{
		http: connectHTTP,
		session: &connectSession{
			token:           Token{AccessToken: "tok", ExpiresAt: time.Now().Add(time.Hour)},
			clientToken:     "ctok",
			clientTokenTill: time.Now().Add(time.Hour),
			clientVersion:   "1.3.17.472",
			deviceID:        "dev-1",
		},
	}

	pl, err := cc.CreatePlaylist(context.Background(), "In Flames Favorites", "Top tracks", false)
	if err != nil {
		t.Fatalf("CreatePlaylist failed: %v", err)
	}
	if pl.ID != "sp123" || pl.URL != "https://open.spotify.com/playlist/sp123" || pl.Public {
		t.Fatalf("unexpected playlist: %+v", pl)
	}
	if permLevel != "BLOCKED" {
		t.Errorf("permission_level = %q, want BLOCKED for private playlist", permLevel)
	}

	if err := cc.AddPlaylistTracks(context.Background(), pl.ID, []string{"spotify:track:1", "spotify:track:2"}); err != nil {
		t.Fatalf("AddPlaylistTracks failed: %v", err)
	}
	if addedItems != 2 {
		t.Errorf("addedItems = %d, want 2", addedItems)
	}
	if len(seenRequests) != 5 {
		t.Errorf("seenRequests = %v, want 5 requests", seenRequests)
	}
}
