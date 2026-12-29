package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/ignatij/spotpilot/internal/app"
	"github.com/ignatij/spotpilot/internal/config"
	"github.com/ignatij/spotpilot/internal/domain"
	"github.com/ignatij/spotpilot/internal/output"
)

type stubStore struct{}

func (stubStore) Load(context.Context) (*app.Session, error) {
	return &app.Session{Cookies: []app.Cookie{{Name: "sp_dc", Value: "tok"}, {Name: "sp_t", Value: "dev"}}}, nil
}
func (stubStore) Save(context.Context, *app.Session) error { return nil }
func (stubStore) Clear(context.Context) error              { return nil }

type stubLoginPerformer struct{}

func (stubLoginPerformer) PerformLogin(context.Context) (*app.Session, error) {
	return &app.Session{Cookies: []app.Cookie{{Name: "sp_dc", Value: "tok"}, {Name: "sp_t", Value: "dev"}}}, nil
}

type stubPlaylistClient struct {
	searchByQuery map[string][]domain.Track
	createdName   string
	createdDesc   string
	createdPublic bool
	addedURIs     []string
	createCalled  bool
}

func (s *stubPlaylistClient) SearchTracks(_ context.Context, query string, _ int) ([]domain.Track, error) {
	return s.searchByQuery[query], nil
}

func (s *stubPlaylistClient) CreatePlaylist(_ context.Context, name, description string, public bool) (*domain.Playlist, error) {
	s.createCalled = true
	s.createdName = name
	s.createdDesc = description
	s.createdPublic = public
	return &domain.Playlist{
		ID:          "pl-xyz",
		Name:        name,
		Description: description,
		Public:      public,
		URI:         "spotify:playlist:pl-xyz",
		URL:         "https://open.spotify.com/playlist/pl-xyz",
	}, nil
}

func (s *stubPlaylistClient) AddPlaylistTracks(_ context.Context, _ string, uris []string) error {
	s.addedURIs = append(s.addedURIs, uris...)
	return nil
}

func runTestPlaylistCmd(t *testing.T, client app.PlaylistClient, args []string, stdin string) (int, string, string) {
	t.Helper()

	var flags rootFlags
	root := &cobra.Command{
		Use:           "spotpilot",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().BoolVar(&flags.plain, "plain", false, "")
	root.PersistentFlags().BoolVar(&flags.verbose, "verbose", false, "")
	root.PersistentFlags().BoolVar(&flags.debug, "debug", false, "")

	cfgFor := func() (config.Config, error) {
		return config.Config{Plain: flags.plain, Verbose: flags.verbose, Debug: flags.debug}, nil
	}

	plCmd := &cobra.Command{Use: "playlist"}
	plCmd.AddCommand(newPlaylistCreateCmd(&flags, cfgFor, func(config.Config) (*app.Playlist, error) {
		return app.NewPlaylist(app.NewLogin(stubStore{}, stubLoginPerformer{}), client), nil
	}))
	root.AddCommand(plCmd)
	root.SetArgs(args)
	root.SetIn(strings.NewReader(stdin))

	var stdout, stderr bytes.Buffer
	code := executeRoot(root, &flags, args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestPlaylistCreate_ValidationErrors(t *testing.T) {
	t.Parallel()

	client := &stubPlaylistClient{}

	tests := []struct {
		name  string
		args  []string
		stdin string
	}{
		{
			name:  "missing playlist name",
			args:  []string{"playlist", "create", "--tracks", "Metallica - One"},
			stdin: "",
		},
		{
			name:  "conflicting file and tracks flags",
			args:  []string{"playlist", "create", "--name", "Mix", "--file", "a.txt", "--tracks", "Metallica - One"},
			stdin: "",
		},
		{
			name:  "interactive with stdin input",
			args:  []string{"playlist", "create", "--name", "Mix", "--interactive"},
			stdin: "Metallica - One\n",
		},
		{
			name:  "empty stdin input",
			args:  []string{"playlist", "create", "--name", "Mix"},
			stdin: "   \n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			code, stdout, _ := runTestPlaylistCmd(t, client, tc.args, tc.stdin)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2 (stdout=%q)", code, stdout)
			}
			var env output.Envelope
			if err := json.Unmarshal([]byte(stdout), &env); err != nil {
				t.Fatalf("invalid JSON envelope: %v", err)
			}
			if env.OK || env.Command != "playlist create" {
				t.Errorf("unexpected envelope: %+v", env)
			}
		})
	}
}

func TestPlaylistCreate_DryRunAndYesFromFile(t *testing.T) {
	t.Parallel()

	trackFile := filepath.Join(t.TempDir(), "tracks.txt")
	content := "1. Metallica - Master of Puppets\n2. One\n3. Unknown Band - Missing Track\n"
	if err := os.WriteFile(trackFile, []byte(content), 0o600); err != nil {
		t.Fatalf("writing track file: %v", err)
	}

	makeClient := func() *stubPlaylistClient {
		return &stubPlaylistClient{
			searchByQuery: map[string][]domain.Track{
				`track:"Master of Puppets" artist:Metallica`: {
					{URI: "spotify:track:mop", Title: "Master of Puppets", Artist: "Metallica", Album: "Master of Puppets"},
				},
				`track:One`: {
					{URI: "spotify:track:one-met", Title: "One", Artist: "Metallica", Album: "...And Justice for All"},
					{URI: "spotify:track:one-u2", Title: "One", Artist: "U2", Album: "Achtung Baby"},
				},
				`One`: {},
				`track:"Missing Track" artist:"Unknown Band"`: {},
				`Unknown Band Missing Track`:                  {},
			},
		}
	}

	t.Run("dry-run previews without creating playlist", func(t *testing.T) {
		t.Parallel()

		client := makeClient()
		code, stdout, _ := runTestPlaylistCmd(t, client, []string{
			"playlist", "create", "--name", "Metal Mix", "--file", trackFile, "--dry-run",
		}, "")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0 (stdout=%q)", code, stdout)
		}
		if client.createCalled {
			t.Fatal("expected dry-run not to call CreatePlaylist")
		}

		var env struct {
			OK     bool                    `json:"ok"`
			Result playlistCreateResultDTO `json:"result"`
		}
		if err := json.Unmarshal([]byte(stdout), &env); err != nil {
			t.Fatalf("unmarshal envelope: %v", err)
		}
		if !env.OK || !env.Result.DryRun || env.Result.Created {
			t.Fatalf("unexpected dry-run result: %+v", env)
		}
		if env.Result.Summary.MatchedCount != 1 || env.Result.Summary.AmbiguousCount != 1 || env.Result.Summary.UnmatchedCount != 1 {
			t.Errorf("unexpected summary: %+v", env.Result.Summary)
		}
		if len(env.Result.Ambiguous) != 1 || len(env.Result.Ambiguous[0].Candidates) != 2 {
			t.Errorf("expected ambiguous alternatives in dry-run output: %+v", env.Result.Ambiguous)
		}
	})

	t.Run("yes creates playlist with partial matches and outputs URL", func(t *testing.T) {
		t.Parallel()

		client := makeClient()
		code, stdout, _ := runTestPlaylistCmd(t, client, []string{
			"--plain", "playlist", "create", "--name", "Metal Mix", "--description", "Test desc", "--public", "--file", trackFile, "--yes",
		}, "")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0 (stdout=%q)", code, stdout)
		}
		if !client.createCalled || !client.createdPublic || client.createdDesc != "Test desc" {
			t.Fatalf("unexpected create state: called=%v public=%v desc=%q", client.createCalled, client.createdPublic, client.createdDesc)
		}
		if len(client.addedURIs) != 1 || client.addedURIs[0] != "spotify:track:mop" {
			t.Errorf("addedURIs = %v, want [spotify:track:mop]", client.addedURIs)
		}
		if !strings.Contains(stdout, "https://open.spotify.com/playlist/pl-xyz") {
			t.Errorf("expected playlist URL in plain output, got %q", stdout)
		}
	})

	t.Run("interactive allows swapping ambiguous track and confirming", func(t *testing.T) {
		t.Parallel()

		client := makeClient()
		// Pick candidate 2 ("U2 - One") for the ambiguous track, then confirm "y".
		code, stdout, stderr := runTestPlaylistCmd(t, client, []string{
			"playlist", "create", "--name", "Interactive Mix", "--file", trackFile, "--interactive",
		}, "2\ny\n")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0 (stdout=%q stderr=%q)", code, stdout, stderr)
		}
		if !client.createCalled {
			t.Fatal("expected playlist to be created after confirmation")
		}
		if len(client.addedURIs) != 2 || client.addedURIs[0] != "spotify:track:mop" || client.addedURIs[1] != "spotify:track:one-u2" {
			t.Errorf("addedURIs = %v, want [mop, one-u2] in original order", client.addedURIs)
		}
		if !strings.Contains(stderr, "Matched (1):") || !strings.Contains(stderr, "Ambiguous (1):") || !strings.Contains(stderr, "Unmatched (1):") {
			t.Errorf("expected review summary on stderr, got:\n%s", stderr)
		}
	})

	t.Run("interactive cancel does not write to Spotify", func(t *testing.T) {
		t.Parallel()

		client := makeClient()
		code, stdout, _ := runTestPlaylistCmd(t, client, []string{
			"playlist", "create", "--name", "Cancelled Mix", "--file", trackFile, "--interactive",
		}, "s\nn\n")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0 (stdout=%q)", code, stdout)
		}
		if client.createCalled {
			t.Fatal("expected cancelled interactive run not to create playlist")
		}
		var env struct {
			OK     bool                    `json:"ok"`
			Result playlistCreateResultDTO `json:"result"`
		}
		if err := json.Unmarshal([]byte(stdout), &env); err != nil {
			t.Fatalf("unmarshal envelope: %v", err)
		}
		if !env.OK || env.Result.Created || !env.Result.Cancelled {
			t.Errorf("expected cancelled=true created=false, got %+v", env.Result)
		}
	})
}

func TestPlaylistCreate_StdinPipedWithYes(t *testing.T) {
	t.Parallel()

	client := &stubPlaylistClient{
		searchByQuery: map[string][]domain.Track{
			`track:Yellow artist:Coldplay`: {
				{URI: "spotify:track:yellow", Title: "Yellow", Artist: "Coldplay", Album: "Parachutes"},
			},
		},
	}

	code, stdout, _ := runTestPlaylistCmd(t, client, []string{
		"playlist", "create", "--name", "Piped Mix", "--yes",
	}, "Coldplay - Yellow\n")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stdout=%q)", code, stdout)
	}
	if !client.createCalled || len(client.addedURIs) != 1 || client.addedURIs[0] != "spotify:track:yellow" {
		t.Errorf("unexpected client calls: created=%v uris=%v", client.createCalled, client.addedURIs)
	}
}

func TestPlaylistCreate_DirectURIsFlag(t *testing.T) {
	t.Parallel()

	t.Run("commits reviewed URIs without searching", func(t *testing.T) {
		t.Parallel()

		client := &stubPlaylistClient{}
		code, stdout, _ := runTestPlaylistCmd(t, client, []string{
			"playlist", "create", "--name", "Agent Mix",
			"--uris", "spotify:track:aaa111,https://open.spotify.com/track/bbb222?si=test",
			"--yes",
		}, "")
		if code != 0 {
			t.Fatalf("exit code = %d, want 0 (stdout=%q)", code, stdout)
		}
		if !client.createCalled || len(client.addedURIs) != 2 || client.addedURIs[0] != "spotify:track:aaa111" || client.addedURIs[1] != "spotify:track:bbb222" {
			t.Errorf("unexpected created playlist URIs: created=%v uris=%v", client.createCalled, client.addedURIs)
		}
	})

	t.Run("invalid URI returns validation error", func(t *testing.T) {
		t.Parallel()

		client := &stubPlaylistClient{}
		code, stdout, _ := runTestPlaylistCmd(t, client, []string{
			"playlist", "create", "--name", "Agent Mix",
			"--uris", "not-a-spotify-uri",
			"--yes",
		}, "")
		if code != 2 {
			t.Fatalf("exit code = %d, want 2 (stdout=%q)", code, stdout)
		}
	})
}
