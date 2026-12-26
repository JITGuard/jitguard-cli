package api

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/JITGuard/jitguard-cli/internal/credstore"
)

// SessionSource is the TokenSource backed by the credential store.
type SessionSource struct {
	store  credstore.Store
	client *Client
	mu     sync.Mutex
}

// NewSessionSource connects a credential store to the API client that performs refresh-token rotation.
func NewSessionSource(store credstore.Store, client *Client) *SessionSource {
	return &SessionSource{store: store, client: client}
}

// AccessToken returns the stored access token or ErrNotLoggedIn.
func (s *SessionSource) AccessToken(ctx context.Context) (string, error) {
	credentials, err := s.load(ctx)
	if err != nil {
		return "", err
	}
	if credentials.AccessToken == "" {
		return "", ErrNotLoggedIn
	}
	return credentials.AccessToken, nil
}

func (s *SessionSource) load(ctx context.Context) (credstore.Credentials, error) {
	if s.store == nil || s.client == nil {
		return credstore.Credentials{}, errors.New("credential store is not configured")
	}
	endpoint := s.client.BaseURL()
	credentials, err := s.store.Load(ctx, endpoint)
	if err != nil {
		if errors.Is(err, credstore.ErrNotFound) {
			return credstore.Credentials{}, ErrNotLoggedIn
		}
		return credstore.Credentials{}, fmt.Errorf("load stored credentials: %w", err)
	}
	if credentials.Endpoint != endpoint {
		return credstore.Credentials{}, ErrNotLoggedIn
	}
	return credentials, nil
}

// Refresh rotates the stored session using its refresh token.
func (s *SessionSource) Refresh(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	credentials, err := s.load(ctx)
	if err != nil {
		return err
	}
	if credentials.RefreshToken == "" {
		return ErrSessionExpired
	}
	token, err := s.client.RefreshToken(ctx, credentials.RefreshToken)
	if err != nil {
		return sessionEndingError(err)
	}
	rotated := CredentialsFromToken(token, s.client.BaseURL())
	if err := s.store.Save(ctx, rotated); err != nil {
		return fmt.Errorf("save refreshed credentials: %w", err)
	}
	return nil
}

// CredentialsFromToken converts a token response into the persisted shape for endpoint.
func CredentialsFromToken(token *TokenResponse, endpoint string) credstore.Credentials {
	return credstore.Credentials{
		Endpoint:             endpoint,
		SessionID:            token.SessionID,
		AccessToken:          token.AccessToken,
		RefreshToken:         token.RefreshToken,
		TokenType:            token.TokenType,
		AccessTokenExpiresAt: token.AccessTokenExpiresAt,
	}
}
