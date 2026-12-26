package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"text/tabwriter"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

func devicesCommand() *Command {
	return &Command{
		Name:    "devices",
		Summary: "List or revoke your enrolled CLI sessions",
		Usage:   "jitguard devices [revoke <session-id>] [--endpoint URL] [--json]",
		Description: "Lists your own enrolled CLI sessions with device label, platform,\n" +
			"CLI version, created and last-used times, marking the current session.\n" +
			"Use `jitguard devices revoke <session-id>` to revoke one of your sessions;\n" +
			"revoking the current session also clears local credentials.",
		Run: runDevices,
	}
}

func runDevices(ctx context.Context, inv *Invocation) error {
	if len(inv.Args) == 0 {
		return runDevicesList(ctx, inv)
	}
	if inv.Args[0] == "revoke" {
		return runDevicesRevoke(ctx, inv, inv.Args[1:])
	}
	return &UsageError{Message: fmt.Sprintf("unknown devices subcommand %q", inv.Args[0])}
}

func runDevicesList(ctx context.Context, inv *Invocation) error {
	session, err := inv.openAuthenticatedSession(ctx)
	if err != nil {
		return err
	}
	response, err := session.client.ListSessions(ctx)
	if err != nil {
		return err
	}
	for i := range response.Sessions {
		response.Sessions[i].Current = response.Sessions[i].SessionID == session.credentials.SessionID
	}
	if inv.Output.IsJSON() {
		return inv.Output.WriteJSON(response)
	}
	return renderSessionsTable(inv.Output, response.Sessions)
}

func runDevicesRevoke(ctx context.Context, inv *Invocation, args []string) error {
	if len(args) == 0 {
		return &UsageError{Message: "devices revoke requires a session id"}
	}
	if len(args) > 1 {
		return &UsageError{Message: "devices revoke accepts exactly one session id"}
	}
	sessionID := strings.TrimSpace(args[0])
	if sessionID == "" {
		return &UsageError{Message: "devices revoke requires a session id"}
	}
	session, err := inv.openAuthenticatedSession(ctx)
	if err != nil {
		return err
	}
	if _, err := session.client.RevokeSession(ctx, sessionID); err != nil {
		var apiErr *api.APIError
		if errors.As(err, &apiErr) {
			switch apiErr.StatusCode {
			case http.StatusNotFound:
				return fmt.Errorf("CLI session %s was not found or does not belong to you", sessionID)
			case http.StatusForbidden:
				return fmt.Errorf("you are not allowed to revoke CLI session %s: %s", sessionID, apiErr.DetailText())
			}
		}
		return err
	}
	current := sessionID == session.credentials.SessionID
	if current {
		if err := session.store.Delete(ctx, session.client.BaseURL()); err != nil {
			return fmt.Errorf("CLI session %s was revoked but local credentials could not be cleared: %w", sessionID, err)
		}
	}
	if inv.Output.IsJSON() {
		return inv.Output.Event("session_revoked", map[string]any{
			"sessionId":               sessionID,
			"current":                 current,
			"localCredentialsCleared": current,
		})
	}
	if current {
		inv.Output.Human("Revoked CLI session %s. You have been signed out on this device; local credentials were cleared.\n", sessionID)
		return nil
	}
	inv.Output.Human("Revoked CLI session %s.\n", sessionID)
	return nil
}

func renderSessionsTable(out *Output, sessions []api.CliSession) error {
	if len(sessions) == 0 {
		out.Human("No CLI sessions found.\n")
		return nil
	}
	writer := tabwriter.NewWriter(out.Stdout(), 0, 4, 2, ' ', 0)
	fmt.Fprintln(writer, "ID\tDEVICE\tPLATFORM\tCLI VERSION\tSTATUS\tCREATED\tLAST USED\tCURRENT")
	for _, session := range sessions {
		current := "-"
		if session.Current {
			current = "current"
		}
		fmt.Fprintf(
			writer,
			"%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			session.SessionID,
			session.DeviceLabel,
			session.Platform,
			session.CLIVersion,
			session.Status,
			session.CreatedAt,
			session.LastUsedAt,
			current,
		)
	}
	return writer.Flush()
}
