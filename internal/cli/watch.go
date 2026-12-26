package cli

import (
	"context"
	"strings"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

// watchWaitSeconds is the bounded server-side long-poll window used by watch.
const watchWaitSeconds = 20

func watchCommand() *Command {
	return &Command{
		Name:    "watch",
		Summary: "Watch one Access request until it reaches a terminal state",
		Usage:   "jitguard watch <accessRequestId> [--endpoint URL] [--json]",
		Description: "Long-polls one of your Access requests, printing each view as it\n" +
			"changes until a terminal state is reached. Ctrl-C stops watching without\n" +
			"cancelling the request.",
		Run: runWatch,
	}
}

func runWatch(ctx context.Context, inv *Invocation) error {
	id, err := singleRequestID("watch", inv.Args)
	if err != nil {
		return err
	}
	client, err := inv.authenticatedClient()
	if err != nil {
		return err
	}
	first := true
	for {
		detail, err := client.GetRequest(ctx, id, watchWaitSeconds)
		if err != nil {
			return mapAccessRequestError("could not watch access request "+id, id, err)
		}
		if inv.Output.IsJSON() {
			if err := inv.Output.WriteJSON(detail); err != nil {
				return err
			}
		} else {
			if first {
				inv.Output.Human("Watching %s. Press Ctrl-C to stop watching; the request will not be cancelled.\n", id)
			}
			renderWatchView(inv.Output, detail)
		}
		first = false
		if isTerminalDisplayState(detail.DisplayState) {
			return nil
		}
	}
}

func isTerminalDisplayState(state string) bool {
	switch state {
	case "granted", "denied", "rejected", "failed", "expired":
		return true
	default:
		return false
	}
}

func renderWatchView(out *Output, detail *api.RequestDetail) {
	parts := []string{
		detail.AccessRequestID + ": " + requestStateLabel(detail),
		accountLabel(detail.AccountName, detail.AccountID),
		permissionSetLabel(detail.PermissionSetName, detail.PermissionSetARN),
	}
	if detail.Promotion == nil && detail.DisplayState == pendingApprovalDisplayState {
		parts = append(parts, "Expires: "+formatTimestamp(requestedExpiry(detail.RequestSummary)))
	}
	if detail.Promotion != nil {
		parts = append(parts, "Promotion: "+detail.Promotion.PromotionID, "Status: "+detail.Promotion.Status)
		if detail.Promotion.ExpiresAt != nil {
			parts = append(parts, "Expires: "+formatTimestamp(*detail.Promotion.ExpiresAt))
		}
		if detail.Promotion.EndedAt != nil {
			parts = append(parts, "Ended: "+formatTimestamp(*detail.Promotion.EndedAt))
		}
		if detail.Promotion.EndReason != "" {
			parts = append(parts, "Reason code: "+detail.Promotion.EndReason)
		}
	}
	if detail.ReasonCode != "" {
		parts = append(parts, "Reason code: "+detail.ReasonCode)
	}
	out.Human("%s\n", strings.Join(parts, "  "))
}
