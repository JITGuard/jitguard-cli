package cli

import (
	"context"
	"strings"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/requeststate"
)

func statusCommand() *Command {
	return &Command{
		Name:    "status",
		Summary: "Show pending Access requests and active Promotions",
		Usage:   "jitguard status [--endpoint URL] [--json]",
		Description: "Shows your Access requests waiting on approval, followed by your\n" +
			"active Promotions with remaining time and expiry. Pending requests and\n" +
			"active Promotions stay visible even when older than the 7-day history window.",
		Run: runStatus,
	}
}

func runStatus(ctx context.Context, inv *Invocation) error {
	if len(inv.Args) != 0 {
		return &UsageError{Message: "status does not accept positional arguments"}
	}
	client, err := inv.authenticatedClient()
	if err != nil {
		return err
	}
	pending, err := listRequestsAll(ctx, client, requeststate.DisplayPendingApproval, listPageSize)
	if err != nil {
		return mapAPIError("could not load status", err)
	}
	active, err := listRequestsAll(ctx, client, requeststate.PromotionActive, listPageSize)
	if err != nil {
		return mapAPIError("could not load status", err)
	}
	result := requeststate.DeriveStatus(pending, active)
	if inv.Output.IsJSON() {
		return inv.Output.WriteJSON(result)
	}
	renderStatus(inv.Output, result, inv.now())
	return nil
}

func renderStatus(out *Output, result requeststate.Status, now time.Time) {
	if len(result.PendingRequests) == 0 && len(result.ActivePromotions) == 0 {
		out.Human("No pending Access requests.\nNo active Promotions.\n")
		return
	}
	out.Human("Pending Access requests:\n")
	if len(result.PendingRequests) == 0 {
		out.Human("  None.\n")
	} else {
		for _, item := range result.PendingRequests {
			out.Human("  %s  %s  %s  waiting since %s  approval expiry %s  waiting on approval\n",
				item.AccessRequestID,
				accountLabel(item.AccountName, item.AccountID),
				permissionSetLabel(item.PermissionSetName, item.PermissionSetARN),
				formatTimestamp(item.RequestedAt),
				approvalExpiryValue(item),
			)
		}
	}
	out.Human("\nActive Promotions:\n")
	if len(result.ActivePromotions) == 0 {
		out.Human("  None.\n")
		return
	}
	for _, item := range result.ActivePromotions {
		renderActivePromotionLine(out, item, now)
	}
}

func renderActivePromotionLine(out *Output, item api.RequestSummary, now time.Time) {
	parts := []string{
		accountLabel(item.AccountName, item.AccountID),
		permissionSetLabel(item.PermissionSetName, item.PermissionSetARN),
	}
	if item.Promotion != nil {
		if item.Promotion.ExpiresAt != nil {
			remaining := item.Promotion.ExpiresAt.Sub(now)
			if remaining < 0 {
				remaining = 0
			}
			parts = append(parts, "remaining "+formatDuration(remaining))
			parts = append(parts, "expires "+formatTimestamp(*item.Promotion.ExpiresAt))
		} else {
			parts = append(parts, "remaining unknown", "expires unknown")
		}
		parts = append(parts, "Promotion "+item.Promotion.PromotionID)
	}
	if item.AccessRequestID != "" {
		parts = append(parts, "(request "+item.AccessRequestID+")")
	}
	out.Human("  %s\n", strings.Join(parts, "  "))
}
