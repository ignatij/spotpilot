package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/ignatij/spotpilot/internal/output"
)

func TestExecute_CLIContract(t *testing.T) {
	t.Parallel()

	badConfig := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(badConfig, []byte("unknown_key: true\n"), 0o600); err != nil {
		t.Fatalf("writing bad config: %v", err)
	}

	info := BuildInfo{Version: "1.2.3", Commit: "abc1234", BuildDate: "2026-04-12"}

	tests := []struct {
		name        string
		args        []string
		wantCode    int
		wantOK      bool
		wantCommand string
		wantState   output.State
	}{
		{
			name:        "version success",
			args:        []string{"version"},
			wantCode:    0,
			wantOK:      true,
			wantCommand: "version",
			wantState:   output.StateOK,
		},
		{
			name:        "unknown command emits validation envelope",
			args:        []string{"bogus"},
			wantCode:    2,
			wantOK:      false,
			wantCommand: "spotpilot",
			wantState:   output.StateError,
		},
		{
			name:        "unknown flag emits validation envelope",
			args:        []string{"--nope", "status"},
			wantCode:    2,
			wantOK:      false,
			wantCommand: "spotpilot",
			wantState:   output.StateError,
		},
		{
			name:        "play too many args emits validation envelope",
			args:        []string{"play", "a", "b"},
			wantCode:    2,
			wantOK:      false,
			wantCommand: "play",
			wantState:   output.StateError,
		},
		{
			name:        "status unexpected arg emits validation envelope",
			args:        []string{"status", "extra"},
			wantCode:    2,
			wantOK:      false,
			wantCommand: "status",
			wantState:   output.StateError,
		},
		{
			name:        "invalid config emits validation envelope",
			args:        []string{"--config", badConfig, "status"},
			wantCode:    2,
			wantOK:      false,
			wantCommand: "status",
			wantState:   output.StateError,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer
			gotCode := Execute(info, tc.args, &stdout, &stderr)
			if gotCode != tc.wantCode {
				t.Fatalf("exit code = %d, want %d (stdout=%q stderr=%q)", gotCode, tc.wantCode, stdout.String(), stderr.String())
			}

			var env output.Envelope
			if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
				t.Fatalf("stdout is not valid JSON envelope: %v (raw=%q)", err, stdout.String())
			}
			if env.OK != tc.wantOK {
				t.Errorf("ok = %v, want %v", env.OK, tc.wantOK)
			}
			if env.Command != tc.wantCommand {
				t.Errorf("command = %q, want %q", env.Command, tc.wantCommand)
			}
			if env.State != tc.wantState {
				t.Errorf("state = %q, want %q", env.State, tc.wantState)
			}
			if env.Message == "" {
				t.Error("expected non-empty message")
			}
		})
	}
}

func TestExecuteRoot_ErrorCategories(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		err       error
		wantCode  int
		wantState output.State
	}{
		{
			name:      "generic error",
			err:       errors.New("boom"),
			wantCode:  1,
			wantState: output.StateError,
		},
		{
			name:      "validation error",
			err:       &output.AppError{Cat: output.CategoryValidation, Message: "invalid input"},
			wantCode:  2,
			wantState: output.StateError,
		},
		{
			name:      "auth error",
			err:       &output.AppError{Cat: output.CategoryAuth, Message: "Not logged in"},
			wantCode:  3,
			wantState: output.StateNotLoggedIn,
		},
		{
			name:      "not found error",
			err:       &output.AppError{Cat: output.CategoryNotFound, Message: "no match"},
			wantCode:  4,
			wantState: output.StateNotFound,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var flags rootFlags
			root := &cobra.Command{
				Use:           "spotpilot",
				SilenceUsage:  true,
				SilenceErrors: true,
			}
			root.AddCommand(&cobra.Command{
				Use: "probe",
				RunE: func(_ *cobra.Command, _ []string) error {
					return cmdErr("probe", tc.err)
				},
			})
			root.SetArgs([]string{"probe"})

			var stdout, stderr bytes.Buffer
			gotCode := executeRoot(root, &flags, []string{"probe"}, &stdout, &stderr)
			if gotCode != tc.wantCode {
				t.Fatalf("exit code = %d, want %d", gotCode, tc.wantCode)
			}

			var env output.Envelope
			if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
				t.Fatalf("invalid JSON envelope: %v (raw=%q)", err, stdout.String())
			}
			if env.OK {
				t.Error("expected ok=false")
			}
			if env.Command != "probe" {
				t.Errorf("command = %q, want probe", env.Command)
			}
			if env.State != tc.wantState {
				t.Errorf("state = %q, want %q", env.State, tc.wantState)
			}
		})
	}
}

func TestExecute_PlainValidationError(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	code := Execute(BuildInfo{Version: "dev"}, []string{"--plain", "bogus"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	line := strings.TrimSpace(stdout.String())
	if !strings.Contains(line, `unknown command "bogus"`) {
		t.Errorf("unexpected plain error output: %q", line)
	}
	if strings.Contains(line, "{") {
		t.Errorf("expected plain line, got JSON-like output: %q", line)
	}
}
