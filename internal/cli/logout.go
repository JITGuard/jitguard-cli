package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/credstore"
)

func logoutCommand() *Command {
	return &Command{
		Name:    "logout",
		Summary: "Revoke the current CLI session and clear local credentials",
		Usage:   "jitguard logout [--endpoint URL] [--json]",
		Description: "Revokes the current CLI session on the server and clears the\n" +
			"credentials stored on this device.",
		Run: runLogout,
	}
}

func runLogout(ctx context.Context, inv *Invocation) error {
	if len(inv.Args) != 0 {
		return &UsageError{Message: "logout does not accept positional arguments"}
	}
	client, err := inv.NewClient()
	if err != nil {
		return err
	}
	store, err := inv.App.OpenStore(inv.Output)
	if err != nil {
		return fmt.Errorf("open credential store: %w", err)
	}
	endpoint := client.BaseURL()
	credentials, err := store.Load(ctx, endpoint)
	switch {
	case errors.Is(err, credstore.ErrNotFound):
		if inv.Output.IsJSON() {
			return inv.Output.Event("logged_out", map[string]any{
				"alreadyLoggedOut": true,
				"serverRevoked":    false,
			})
		}
		inv.Output.Human("Already logged out; no stored CLI session for %s.\n", endpoint)
		return nil
	case err != nil:
		return fmt.Errorf("load stored credentials: %w", err)
	case credentials.Endpoint != endpoint:
		if inv.Output.IsJSON() {
			return inv.Output.Event("logged_out", map[string]any{
				"alreadyLoggedOut": true,
				"serverRevoked":    false,
			})
		}
		inv.Output.Human("Already logged out; no stored CLI session for %s.\n", endpoint)
		return nil
	}

	client.SetTokenSource(api.NewSessionSource(store, client))
	_, revokeErr := client.RevokeSession(ctx, credentials.SessionID)
	if clearErr := store.Delete(ctx, endpoint); clearErr != nil {
		if revokeErr != nil {
			return fmt.Errorf("clear stored credentials: %w (server revocation also failed: %v)", clearErr, revokeErr)
		}
		return fmt.Errorf("session %s was revoked but local credentials could not be cleared: %w", credentials.SessionID, clearErr)
	}
	if revokeErr != nil {
		var upgradeErr *api.VersionUnsupportedError
		if errors.As(revokeErr, &upgradeErr) {
			return upgradeErr
		}
		var apiErr *api.APIError
		if errors.Is(revokeErr, api.ErrSessionExpired) || (errors.As(revokeErr, &apiErr) && apiErr.StatusCode == http.StatusNotFound) {
			if inv.Output.IsJSON() {
				return inv.Output.Event("logged_out", map[string]any{
					"sessionId":               credentials.SessionID,
					"serverRevoked":           false,
					"localCredentialsCleared": true,
				})
			}
			inv.Output.Human("Logged out. CLI session %s was already expired, revoked or no longer exists; local credentials were cleared.\n", credentials.SessionID)
			return nil
		}
		inv.Output.Warnf(
			"local CLI credentials were cleared, but server-side revocation could not be confirmed for CLI session %s: %v. Revoke this device from Slack (`/jit devices`) or the JITGuard console if it may still be active.",
			credentials.SessionID,
			revokeErr,
		)
		if inv.Output.IsJSON() {
			return inv.Output.Event("logged_out", map[string]any{
				"sessionId":               credentials.SessionID,
				"serverRevoked":           false,
				"localCredentialsCleared": true,
			})
		}
		inv.Output.Human("Logged out locally; credentials cleared.\n")
		return nil
	}
	if inv.Output.IsJSON() {
		return inv.Output.Event("logged_out", map[string]any{
			"sessionId":               credentials.SessionID,
			"serverRevoked":           true,
			"localCredentialsCleared": true,
		})
	}
	inv.Output.Human("Logged out. CLI session %s was revoked and local credentials were cleared.\n", credentials.SessionID)
	return nil
}
