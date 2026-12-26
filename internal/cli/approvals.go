package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

func approvalsCommand() *Command {
	return &Command{
		Name:    "approvals",
		Summary: "List pending approval requests where you are an approver",
		Usage:   "jitguard approvals [flags]",
		Description: "Lists pending approval requests for your Customer where your\n" +
			"verified email is one of the approvers.",
		Run: runApprovals,
	}
}

func approveCommand() *Command {
	return &Command{
		Name:    "approve",
		Summary: "Approve a pending approval request",
		Usage:   "jitguard approve [flags] <approvalId>",
		Description: "Submits an approved decision for a pending approval request.\n" +
			"The engine remains the authority and applies the decision asynchronously.",
		Run: func(ctx context.Context, inv *Invocation) error {
			return runApprovalDecision(ctx, inv, "approve", "approved")
		},
	}
}

func denyCommand() *Command {
	return &Command{
		Name:    "deny",
		Summary: "Deny a pending approval request",
		Usage:   "jitguard deny [flags] <approvalId>",
		Description: "Submits a denied decision for a pending approval request.\n" +
			"The engine remains the authority and applies the decision asynchronously.",
		Run: func(ctx context.Context, inv *Invocation) error {
			return runApprovalDecision(ctx, inv, "deny", "denied")
		},
	}
}

func runApprovals(ctx context.Context, inv *Invocation) error {
	if len(inv.Args) != 0 {
		return &UsageError{Message: "approvals does not accept positional arguments"}
	}
	client, err := authenticatedClient(inv)
	if err != nil {
		return err
	}
	approvals, err := client.ListApprovals(ctx)
	if err != nil {
		var upgradeErr *api.VersionUnsupportedError
		if errors.As(err, &upgradeErr) {
			return err
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, api.ErrNotLoggedIn) || errors.Is(err, api.ErrSessionExpired) {
			return err
		}
		return fmt.Errorf("could not load pending approvals: %w", err)
	}
	return renderApprovals(inv.Output, approvals)
}

func renderApprovals(out *Output, approvals []api.Approval) error {
	if approvals == nil {
		approvals = []api.Approval{}
	}
	if out.IsJSON() {
		return out.WriteJSON(struct {
			Event     string         `json:"event"`
			Count     int            `json:"count"`
			Approvals []api.Approval `json:"approvals"`
		}{
			Event:     "approvals",
			Count:     len(approvals),
			Approvals: approvals,
		})
	}
	if len(approvals) == 0 {
		out.Human("No pending approvals.\n")
		return nil
	}
	out.Human("Pending approvals (%d):\n", len(approvals))
	for i, approval := range approvals {
		out.Human("\n%d) Approval request: %s\n", i+1, approval.ApprovalID)
		out.Human("   Account: %s\n", formatNameAndID(approval.AccountName, approval.AccountID))
		out.Human("   Permission set: %s\n", formatNameAndID(approval.PermissionSetName, approval.PermissionSetArn))
		requester := approval.RequesterEmail
		if name := strings.TrimSpace(approval.RequesterDisplayName); name != "" {
			requester = fmt.Sprintf("%s (%s)", approval.RequesterEmail, name)
		}
		out.Human("   Requester: %s\n", requester)
		reason := strings.TrimSpace(approval.Reason)
		if reason == "" {
			reason = "(none)"
		}
		out.Human("   Reason: %s\n", reason)
		out.Human("   Requested: %s\n", approval.RequestedAt)
		expires := strings.TrimSpace(approval.ExpiresAt)
		if expires == "" {
			expires = "(no expiry)"
		}
		out.Human("   Expires: %s\n", expires)
		if approval.DurationSeconds > 0 {
			out.Human("   Duration: %s (%d seconds)\n", formatDurationSeconds(approval.DurationSeconds), approval.DurationSeconds)
		}
	}
	return nil
}

func formatNameAndID(name, id string) string {
	name = strings.TrimSpace(name)
	id = strings.TrimSpace(id)
	switch {
	case name == "":
		return id
	case id == "" || name == id:
		return name
	default:
		return fmt.Sprintf("%s (%s)", name, id)
	}
}

func runApprovalDecision(ctx context.Context, inv *Invocation, verb, decision string) error {
	if len(inv.Args) > 1 {
		return &UsageError{Message: fmt.Sprintf("%s accepts at most one approvalId", verb)}
	}
	if len(inv.Args) == 0 {
		return &UsageError{Message: fmt.Sprintf("%s requires an approvalId", verb)}
	}
	approvalID := strings.TrimSpace(inv.Args[0])
	if approvalID == "" {
		return &UsageError{Message: "approvalId must not be empty"}
	}
	client, err := authenticatedClient(inv)
	if err != nil {
		return err
	}
	var accepted *api.ActionAcceptedResponse
	err = runIdempotentAction(ctx, inv, func(key string) error {
		var callErr error
		accepted, callErr = client.DecideApproval(ctx, approvalID, decision, key)
		return callErr
	})
	if err != nil {
		return wrapApprovalDecisionError(verb, approvalID, err)
	}
	return renderApprovalDecision(inv.Output, approvalID, decision, accepted)
}

func wrapApprovalDecisionError(verb, approvalID string, err error) error {
	var upgradeErr *api.VersionUnsupportedError
	if errors.As(err, &upgradeErr) {
		return err
	}
	var apiErr *api.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode() {
		case "approval_not_found", "not_approver":
			return fmt.Errorf("cannot %s approval request %s: %s", verb, approvalID, apiErr.Error())
		case "approval_not_pending":
			return fmt.Errorf("cannot %s approval request %s: %s (it may already have been decided or expired)", verb, approvalID, apiErr.Error())
		case "idempotency_conflict":
			return fmt.Errorf("cannot %s approval request %s: idempotency key conflict: %s Rerun the command to mint a fresh key.", verb, approvalID, apiErr.Error())
		}
		if apiErr.StatusCode >= 400 {
			return fmt.Errorf("cannot %s approval request %s: %w", verb, approvalID, err)
		}
	}
	if errors.Is(err, api.ErrNotLoggedIn) || errors.Is(err, api.ErrSessionExpired) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("cannot %s approval request %s: %w", verb, approvalID, err)
}

func renderApprovalDecision(out *Output, approvalID, decision string, accepted *api.ActionAcceptedResponse) error {
	next := "The engine will apply the decision asynchronously; run `jitguard approvals` to see remaining requests."
	if out.IsJSON() {
		return out.Event("approval_decision_submitted", map[string]any{
			"approvalId": approvalID,
			"decision":   decision,
			"state":      accepted.State,
			"next":       next,
		})
	}
	out.Human("Approval decision submitted for %s: %s (accepted).\n%s\n", approvalID, decision, next)
	return nil
}
