package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/JITGuard/jitguard-cli/internal/api"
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
	client, store, err := inv.openCredentialSession()
	if err != nil {
		return err
	}
	session, err := inv.loadAuthenticatedSession(ctx, client, store)
	if err != nil {
		if errors.Is(err, api.ErrNotLoggedIn) {
			return reportAlreadyLoggedOut(inv.Output, client.BaseURL())
		}
		return err
	}
	return revokeAndClearCredentials(ctx, inv.Output, session)
}

func revokeAndClearCredentials(ctx context.Context, out *Output, session *authenticatedSession) error {
	sessionID := session.credentials.SessionID
	endpoint := session.client.BaseURL()
	_, revokeErr := session.client.RevokeSession(ctx, sessionID)
	if clearErr := session.store.Delete(ctx, endpoint); clearErr != nil {
		if revokeErr != nil {
			return fmt.Errorf("clear stored credentials: %w (server revocation also failed: %v)", clearErr, revokeErr)
		}
		return fmt.Errorf("session %s was revoked but local credentials could not be cleared: %w", sessionID, clearErr)
	}
	if revokeErr == nil {
		return reportLoggedOut(out, sessionID, true, "Logged out. CLI session %s was revoked and local credentials were cleared.\n", sessionID)
	}
	if isSessionGone(revokeErr) {
		return reportLoggedOut(out, sessionID, false, "Logged out. CLI session %s was already expired, revoked or no longer exists; local credentials were cleared.\n", sessionID)
	}
	warnRevocationUnconfirmed(out, sessionID, revokeErr)
	var upgradeErr *api.VersionUnsupportedError
	if errors.As(revokeErr, &upgradeErr) {
		return upgradeErr
	}
	return reportLoggedOut(out, sessionID, false, "Logged out locally; credentials cleared.\n")
}

func isSessionGone(err error) bool {
	if errors.Is(err, api.ErrSessionExpired) {
		return true
	}
	var apiErr *api.APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}

func warnRevocationUnconfirmed(out *Output, sessionID string, revokeErr error) {
	out.Warnf(
		"local CLI credentials were cleared, but server-side revocation could not be confirmed for CLI session %s: %v. Revoke this device from Slack (`/jit devices`) or the JITGuard console if it may still be active.",
		sessionID,
		revokeErr,
	)
}

func reportAlreadyLoggedOut(out *Output, endpoint string) error {
	if out.IsJSON() {
		return out.Event("logged_out", map[string]any{
			"alreadyLoggedOut": true,
			"serverRevoked":    false,
		})
	}
	out.Human("Already logged out; no stored CLI session for %s.\n", endpoint)
	return nil
}

func reportLoggedOut(out *Output, sessionID string, serverRevoked bool, humanFormat string, args ...any) error {
	if out.IsJSON() {
		return out.Event("logged_out", map[string]any{
			"sessionId":               sessionID,
			"serverRevoked":           serverRevoked,
			"localCredentialsCleared": true,
		})
	}
	out.Human(humanFormat, args...)
	return nil
}
