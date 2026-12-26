package cli

import (
	"context"
	"strings"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

func showCommand() *Command {
	return &Command{
		Name:    "show",
		Summary: "Show one Access request across its lifecycle",
		Usage:   "jitguard show <accessRequestId> [--endpoint URL] [--json]",
		Description: "Shows one of your Access requests by id: its state (checking,\n" +
			"pending approval, approved, granted or ended), Promotion status, expiry\n" +
			"and reason code when terminal.",
		Run: runShow,
	}
}

func runShow(ctx context.Context, inv *Invocation) error {
	id, err := singleRequestID("show", inv.Args)
	if err != nil {
		return err
	}
	client, err := inv.authenticatedClient()
	if err != nil {
		return err
	}
	detail, err := client.GetRequest(ctx, id, 0)
	if err != nil {
		return mapAccessRequestError("could not load access request "+id, id, err)
	}
	if inv.Output.IsJSON() {
		return inv.Output.WriteJSON(detail)
	}
	renderRequestDetail(inv.Output, detail)
	return nil
}

func singleRequestID(commandName string, args []string) (string, error) {
	if len(args) != 1 {
		return "", &UsageError{Message: commandName + " requires exactly one access request id"}
	}
	id := strings.TrimSpace(args[0])
	if id == "" {
		return "", &UsageError{Message: commandName + " requires a non-empty access request id"}
	}
	return id, nil
}

func renderRequestDetail(out *Output, detail *api.RequestDetail) {
	out.Human("Access request %s\n", detail.AccessRequestID)
	out.Human("  State: %s\n", requestStateLabel(detail))
	out.Human("  Account: %s\n", accountLabel(detail.AccountName, detail.AccountID))
	out.Human("  Permission set: %s\n", permissionSetLabel(detail.PermissionSetName, detail.PermissionSetARN))
	if detail.RequesterDisplayName != "" {
		out.Human("  Requester: %s <%s>\n", detail.RequesterDisplayName, detail.RequesterEmail)
	} else {
		out.Human("  Requester: %s\n", detail.RequesterEmail)
	}
	if detail.PromotedEmail != "" && detail.PromotedEmail != detail.RequesterEmail {
		out.Human("  Promoted user: %s\n", detail.PromotedEmail)
	}
	out.Human("  Requested: %s\n", formatTimestamp(detail.RequestedAt))
	out.Human("  Duration: %s\n", formatDurationSeconds(detail.DurationSeconds))
	if detail.Promotion == nil && inFlightDisplayState(detail.DisplayState) {
		out.Human("  Expires: %s\n", formatTimestamp(requestedExpiry(detail.RequestSummary)))
	}
	if detail.Reason != "" {
		out.Human("  Reason: %s\n", detail.Reason)
	}
	if detail.RuleID != "" {
		out.Human("  Rule: %s\n", detail.RuleID)
	}
	if detail.ApprovalID != "" {
		out.Human("  Approval: %s\n", detail.ApprovalID)
	}
	if detail.Outcome != "" {
		out.Human("  Outcome: %s\n", detail.Outcome)
	}
	if detail.ReasonCode != "" {
		out.Human("  Reason code: %s\n", detail.ReasonCode)
	}
	if detail.Cause != "" {
		out.Human("  Cause: %s\n", detail.Cause)
	}
	if detail.PromotionID != "" && detail.Promotion == nil {
		out.Human("  Promotion: %s\n", detail.PromotionID)
	}
	if detail.Promotion != nil {
		renderPromotionDetail(out, detail.Promotion)
	}
	out.Human("  Updated: %s\n", formatTimestamp(detail.UpdatedAt))
	if detail.ResolvedAt != nil {
		out.Human("  Resolved: %s\n", formatTimestamp(*detail.ResolvedAt))
	}
}

func renderPromotionDetail(out *Output, promotion *api.RequestPromotion) {
	out.Human("  Promotion: %s\n", promotion.PromotionID)
	out.Human("    Status: %s\n", promotion.Status)
	out.Human("    Started: %s\n", formatTimestamp(promotion.StartedAt))
	if promotion.ExpiresAt != nil {
		out.Human("    Expires: %s\n", formatTimestamp(*promotion.ExpiresAt))
	}
	if promotion.EndedAt != nil {
		out.Human("    Ended: %s\n", formatTimestamp(*promotion.EndedAt))
	}
	if promotion.EndReason != "" {
		out.Human("    Reason code: %s\n", promotion.EndReason)
	}
	if promotion.DemotionPending != nil {
		out.Human("    Demotion pending: %t\n", *promotion.DemotionPending)
	}
}

func requestStateLabel(detail *api.RequestDetail) string {
	switch detail.DisplayState {
	case "checking":
		return "checking — waiting for evaluation"
	case pendingApprovalDisplayState:
		return "pending approval — waiting on approval"
	case "approved":
		return "approved — awaiting grant"
	case "granted":
		if detail.Promotion == nil {
			return "granted"
		}
		switch detail.Promotion.Status {
		case "active":
			return "granted — Promotion active"
		case "completed":
			return "ended — Promotion completed"
		case "cancelled":
			return "ended — Promotion cancelled"
		default:
			return "granted — Promotion " + detail.Promotion.Status
		}
	case "":
		return detail.State
	default:
		return detail.DisplayState
	}
}

func inFlightDisplayState(state string) bool {
	switch state {
	case "checking", pendingApprovalDisplayState, "approved":
		return true
	default:
		return false
	}
}

func formatDurationSeconds(seconds int) string {
	if seconds <= 0 {
		return formatDuration(0)
	}
	return formatDuration(durationFromSeconds(seconds))
}
