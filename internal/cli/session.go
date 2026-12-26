package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/credstore"
)

type authenticatedSession struct {
	client      *api.Client
	store       credstore.Store
	credentials credstore.Credentials
}

// openAuthenticatedSession loads endpoint-scoped credentials and wires token refresh into the API client.
func (inv *Invocation) openAuthenticatedSession(ctx context.Context) (*authenticatedSession, error) {
	client, err := inv.NewClient()
	if err != nil {
		return nil, err
	}
	store, err := inv.App.OpenStore(inv.Output)
	if err != nil {
		return nil, fmt.Errorf("open credential store: %w", err)
	}
	endpoint := client.BaseURL()
	credentials, err := store.Load(ctx, endpoint)
	if err != nil {
		if errors.Is(err, credstore.ErrNotFound) {
			return nil, api.ErrNotLoggedIn
		}
		return nil, fmt.Errorf("load stored credentials: %w", err)
	}
	if credentials.Endpoint != endpoint || credentials.SessionID == "" || credentials.AccessToken == "" {
		return nil, api.ErrNotLoggedIn
	}
	client.SetTokenSource(api.NewSessionSource(store, client))
	return &authenticatedSession{client: client, store: store, credentials: credentials}, nil
}
