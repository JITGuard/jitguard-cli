package api

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/JITGuard/jitguard-cli/internal/credstore"
)

// SessionSource is the TokenSource backed by the credential store. It reads
// the stored access token for each request and rotates the stored tokens when
// the API answers 401 and a refresh token is available.
type SessionSource struct {
	store  credstore.Store
	client *Client
	mu     sync.Mutex
}

// NewSessionSource connects a credential store to the API client that
// performs refresh-token rotation.
func NewSessionSource(store credstore.Store, client *Client) *SessionSource {
	return &SessionSource{store: store, client: client}
}

// AccessToken returns the stored access token or ErrNotLoggedIn.
func (s *SessionSource) AccessToken(ctx context.Context) (string, error) {
	if s.store == nil {
		return "", errors.New("credential store is not configured")
	}
	credentials, err := s.store.Load(ctx)
	if err != nil {
		if errors.Is(err, credstore.ErrNotFound) {
			return "", ErrNotLoggedIn
		}
		return "", fmt.Errorf("load stored credentials: %w", err)
	}
	if credentials.AccessToken == "" {
		return "", ErrNotLoggedIn
	}
	return credentials.AccessToken, nil
}

// Refresh rotates the stored session using its refresh token.
func (s *SessionSource) Refresh(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.store == nil || s.client == nil {
		return errors.New("credential store is not configured")
	}
	credentials, err := s.store.Load(ctx)
	if err != nil {
		if errors.Is(err, credstore.ErrNotFound) {
			return ErrNotLoggedIn
		}
		return fmt.Errorf("load stored credentials: %w", err)
	}
	if credentials.RefreshToken == "" {
		return ErrSessionExpired
	}
	token, err := s.client.RefreshToken(ctx, credentials.RefreshToken)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && isSessionEndingErrorCode(apiErr.ErrorCode()) {
			return fmt.Errorf("%w: %s", ErrSessionExpired, apiErr.DetailText())
		}
		return err
	}
	rotated := CredentialsFromToken(token)
	if err := s.store.Save(ctx, rotated); err != nil {
		return fmt.Errorf("save refreshed credentials: %w", err)
	}
	return nil
}

// CredentialsFromToken converts a token response into the persisted shape.
func CredentialsFromToken(token *TokenResponse) credstore.Credentials {
	return credstore.Credentials{
		SessionID:            token.SessionID,
		AccessToken:          token.AccessToken,
		RefreshToken:         token.RefreshToken,
		TokenType:            token.TokenType,
		AccessTokenExpiresAt: token.AccessTokenExpiresAt,
	}
}
