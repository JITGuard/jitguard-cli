package cli

import (
	"context"
	"reflect"
	"strings"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/requeststate"
)

// watchWaitSeconds is the bounded server-side long-poll window used by watch.
const watchWaitSeconds = 20

func watchCommand() *Command {
	return &Command{
		Name:    "watch",
		Summary: "Watch one Access request until it reaches a terminal state",
		Usage:   "jitguard watch <accessRequestId> [--endpoint URL] [--json]",
		Description: "Long-polls one of your Access requests, printing each changed view\n" +
			"until a terminal state is reached. Ctrl-C stops watching without\n" +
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
	var last *api.RequestDetail
	headerPrinted := false
	for {
		detail, err := client.GetRequest(ctx, id, watchWaitSeconds)
		if err != nil {
			return mapAccessRequestError("could not watch access request "+id, id, err)
		}
		if last == nil || !reflect.DeepEqual(*last, *detail) {
			if inv.Output.IsJSON() {
				if err := inv.Output.WriteJSON(detail); err != nil {
					return err
				}
			} else {
				if !headerPrinted {
					inv.Output.Human("Watching %s. Press Ctrl-C to stop watching; the request will not be cancelled.\n", id)
					headerPrinted = true
				}
				renderWatchView(inv.Output, detail)
			}
			snapshot := *detail
			last = &snapshot
		}
		if requeststate.IsTerminalDisplayState(string(detail.DisplayState)) {
			return nil
		}
	}
}

func renderWatchView(out *Output, detail *api.RequestDetail) {
	parts := []string{
		detail.AccessRequestID + ": " + requeststate.RequestStateLabel(detail),
		accountLabel(detail.AccountName, detail.AccountID),
		permissionSetLabel(detail.PermissionSetName, detail.PermissionSetARN),
	}
	if field, ok := pendingApprovalExpiryField(detail); ok {
		parts = append(parts, field.Label+": "+field.Value)
	}
	if detail.Promotion != nil {
		parts = append(parts, "Promotion: "+detail.Promotion.PromotionID, "Status: "+detail.Promotion.Status)
		for _, field := range promotionLifecycleFields(detail.Promotion) {
			parts = append(parts, field.Label+": "+field.Value)
		}
	}
	if detail.ReasonCode != "" {
		parts = append(parts, "Reason code: "+detail.ReasonCode)
	}
	out.Human("%s\n", strings.Join(parts, "  "))
}
