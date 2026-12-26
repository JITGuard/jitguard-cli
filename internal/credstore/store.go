// Package credstore persists the CLI session credentials.
//
// The preferred backend is the OS keychain (macOS Keychain, Windows Credential
// Manager, Linux Secret Service). Where no keychain is available the CLI falls
// back to a user-only file and emits a visible warning. Tokens are never
// accepted as command-line flags and must never be logged.
package credstore

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrNotFound is returned by Load when no credentials have been stored.
var ErrNotFound = errors.New("no stored CLI credentials")

// Credentials is the session issued by POST /cli/auth/token. The JSON shape is
// the keyring secret and the fallback file body; it must never be printed or
// logged.
type Credentials struct {
	SessionID            string    `json:"sessionId"`
	AccessToken          string    `json:"accessToken"`
	RefreshToken         string    `json:"refreshToken"`
	TokenType            string    `json:"tokenType"`
	AccessTokenExpiresAt time.Time `json:"accessTokenExpiresAt"`
}

// Store is the credential storage seam. Save replaces any existing
// credentials; Load returns ErrNotFound when none exist; Delete is idempotent.
type Store interface {
	Save(ctx context.Context, credentials Credentials) error
	Load(ctx context.Context) (Credentials, error)
	Delete(ctx context.Context) error
}

func validate(credentials Credentials) error {
	switch {
	case credentials.SessionID == "":
		return errors.New("stored credentials are missing sessionId")
	case credentials.AccessToken == "":
		return errors.New("stored credentials are missing accessToken")
	case credentials.RefreshToken == "":
		return errors.New("stored credentials are missing refreshToken")
	case credentials.AccessTokenExpiresAt.IsZero():
		return errors.New("stored credentials are missing accessTokenExpiresAt")
	default:
		return nil
	}
}

func checkContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("credential store: %w", err)
	}
	return nil
}
