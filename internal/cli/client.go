package cli

import (
	"fmt"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

// authenticatedClient opens the credential store and builds an authenticated client.
func (inv *Invocation) authenticatedClient() (*api.Client, error) {
	store, err := inv.App.OpenStore(inv.Output)
	if err != nil {
		return nil, fmt.Errorf("could not open credential store: %w", err)
	}
	return inv.AuthenticatedClient(store)
}
