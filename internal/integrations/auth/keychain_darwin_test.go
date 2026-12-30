//go:build darwin

package auth

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestFormatKeychainSaveCommand(t *testing.T) {
	t.Parallel()

	payload := []byte(`{"cookies":[{"name":"sp_dc","value":"secret-cookie"}]}`)
	got := formatKeychainSaveCommand("spotpilot-session", "spotpilot", payload)

	wantPrefix := "add-generic-password -U -a spotpilot-session -s spotpilot -X "
	if !strings.HasPrefix(got, wantPrefix) {
		t.Fatalf("unexpected command prefix: %q", got)
	}
	if !strings.HasSuffix(got, "\n") {
		t.Fatalf("expected trailing newline in command: %q", got)
	}
	if strings.Contains(got, "secret-cookie") {
		t.Fatalf("expected hex-encoded payload, found plaintext cookie in %q", got)
	}

	hexPart := strings.TrimSpace(strings.TrimPrefix(got, wantPrefix))
	decoded, err := hex.DecodeString(hexPart)
	if err != nil {
		t.Fatalf("hex decode failed: %v", err)
	}
	if string(decoded) != string(payload) {
		t.Fatalf("decoded payload = %q, want %q", string(decoded), string(payload))
	}
}

func TestDecodeKeychainPayload(t *testing.T) {
	t.Parallel()

	rawJSON := `{"cookies":[{"name":"sp_dc","value":"abc"}]}`
	hexJSON := hex.EncodeToString([]byte(rawJSON))

	tests := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{name: "raw JSON", input: rawJSON},
		{name: "hex encoded JSON", input: hexJSON},
		{name: "empty", input: "", wantErr: true},
		{name: "corrupted", input: "not-json-or-hex", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sess, err := decodeKeychainPayload(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(sess.Cookies) != 1 || sess.Cookies[0].Name != "sp_dc" || sess.Cookies[0].Value != "abc" {
				t.Fatalf("unexpected session: %+v", sess)
			}
		})
	}
}

func TestClassifySecurityExit(t *testing.T) {
	t.Parallel()

	if err := classifySecurityExit(securityExitItemNotFound, "The specified item could not be found"); err != nil {
		t.Fatalf("expected nil for item-not-found exit 44, got %v", err)
	}

	err := classifySecurityExit(36, "User interaction is not allowed.")
	if err == nil {
		t.Fatal("expected error for keychain access failure exit 36")
	}
	if !strings.Contains(err.Error(), "exit 36") || !strings.Contains(err.Error(), "User interaction is not allowed") {
		t.Fatalf("unexpected error message: %v", err)
	}

	errNoStderr := classifySecurityExit(1, "")
	if errNoStderr == nil || !strings.Contains(errNoStderr.Error(), "exit 1") {
		t.Fatalf("unexpected error without stderr: %v", errNoStderr)
	}
}
