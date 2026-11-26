//go:build darwin

package auth

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

const (
	keychainService = "spotpilot"
	keychainAccount = "spotpilot-session"
)

type keychainStore struct{}

// newKeychainStore returns a keychainStore. On macOS the security CLI is
// always present, so this never fails.
func newKeychainStore() (CredentialStore, error) {
	return &keychainStore{}, nil
}

func (k *keychainStore) Load(ctx context.Context) (*Session, error) {
	out, err := exec.CommandContext(ctx, "security", "find-generic-password",
		"-a", keychainAccount, "-s", keychainService, "-w").Output()
	if err != nil {
		// A non-zero exit (e.g. item not found) is not a store error.
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading from keychain: %w", err)
	}
	sess, err := decodeKeychainPayload(strings.TrimSpace(string(out)))
	if err != nil {
		// Corrupted or unrecognised entry — treat as no session.
		return nil, nil
	}
	return sess, nil
}

func (k *keychainStore) Save(ctx context.Context, sess *Session) error {
	data, err := marshalSession(sess)
	if err != nil {
		return fmt.Errorf("encoding session: %w", err)
	}

	// Pass the secret over stdin via `security -i` with hex encoding (-X)
	// so session cookies are never exposed in process arguments (argv/ps).
	cmd := exec.CommandContext(ctx, "security", "-i")
	cmd.Stdin = strings.NewReader(formatKeychainSaveCommand(keychainAccount, keychainService, data))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("writing to keychain: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (k *keychainStore) Clear(ctx context.Context) error {
	err := exec.CommandContext(ctx, "security", "delete-generic-password",
		"-a", keychainAccount, "-s", keychainService).Run()
	// A non-zero exit simply means the item was not present — that is fine.
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return nil
	}
	return err
}

func formatKeychainSaveCommand(account, service string, data []byte) string {
	return fmt.Sprintf("add-generic-password -U -a %s -s %s -X %s\n",
		account, service, hex.EncodeToString(data))
}

func decodeKeychainPayload(raw string) (*Session, error) {
	if raw == "" {
		return nil, errors.New("empty keychain payload")
	}
	if sess, err := unmarshalSession([]byte(raw)); err == nil {
		return sess, nil
	}
	decoded, err := hex.DecodeString(raw)
	if err != nil {
		return nil, err
	}
	return unmarshalSession(decoded)
}
