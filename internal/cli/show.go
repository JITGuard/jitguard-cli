package cli

import (
	"context"
	"strings"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/requeststate"
)

func showCommand() *Command {
	return &Command{
		Name:    "show",
		Summary: "Show one Access request across its lifecycle",
		Usage:   "jitguard show <accessRequestId> [--endpoint URL] [--json]",
		Description: "Shows one of your Access requests by id: its state (checking,\n" +
			"pending approval, approved, granted or ended), approval expiry while\n" +
			"pending, Promotion status, expiry and reason code when terminal.",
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
	out.Human("  State: %s\n", requeststate.RequestStateLabel(detail))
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
	if field, ok := pendingApprovalExpiryField(detail); ok {
		out.Human("  %s: %s\n", field.Label, field.Value)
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
	for _, field := range promotionLifecycleFields(promotion) {
		out.Human("    %s: %s\n", field.Label, field.Value)
	}
	if promotion.DemotionPending != nil {
		out.Human("    Demotion pending: %t\n", *promotion.DemotionPending)
	}
}
