// Package credstore persists CLI session credentials per API endpoint.
package credstore

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrNotFound is returned by Load when no credentials exist for the endpoint.
var ErrNotFound = errors.New("no stored CLI credentials")

// Credentials is a stored CLI session bound to one API endpoint.
type Credentials struct {
	Endpoint             string    `json:"endpoint"`
	SessionID            string    `json:"sessionId"`
	AccessToken          string    `json:"accessToken"`
	RefreshToken         string    `json:"refreshToken"`
	TokenType            string    `json:"tokenType"`
	AccessTokenExpiresAt time.Time `json:"accessTokenExpiresAt"`
}

// Store saves credentials for their endpoint and loads or deletes one endpoint's credentials.
type Store interface {
	Save(ctx context.Context, credentials Credentials) error
	Load(ctx context.Context, endpoint string) (Credentials, error)
	Delete(ctx context.Context, endpoint string) error
}

func validate(credentials Credentials) error {
	switch {
	case credentials.Endpoint == "":
		return errors.New("stored credentials are missing endpoint")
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
