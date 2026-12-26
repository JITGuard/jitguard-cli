package cli

import (
	"context"
	"flag"
	"strings"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/requeststate"
)

// historyDefaultLimit is the minimum number of recent terminal outcomes shown without --all.
const historyDefaultLimit = 25

func historyCommand() *Command {
	var all bool
	return &Command{
		Name:    "history",
		Summary: "List terminal Access request outcomes and ended Promotions",
		Usage:   "jitguard history [--all] [--endpoint URL] [--json]",
		Description: "Lists your terminal outcomes newest first: denied, rejected, expired\n" +
			"and failed Access requests plus ended Promotions, with reason codes.\n" +
			"Use --all to fetch every page.",
		Flags: func(fs *flag.FlagSet) {
			fs.BoolVar(&all, "all", false, "fetch all pages of request history")
		},
		Run: func(ctx context.Context, inv *Invocation) error {
			return runHistory(ctx, inv, all)
		},
	}
}

func runHistory(ctx context.Context, inv *Invocation, all bool) error {
	if len(inv.Args) != 0 {
		return &UsageError{Message: "history does not accept positional arguments"}
	}
	client, err := inv.authenticatedClient()
	if err != nil {
		return err
	}
	result, err := loadHistory(ctx, client, all)
	if err != nil {
		return mapAPIError("could not load history", err)
	}
	if inv.Output.IsJSON() {
		return inv.Output.WriteJSON(result)
	}
	if len(result.Items) == 0 {
		inv.Output.Human("No request history.\n")
		return nil
	}
	for _, item := range result.Items {
		inv.Output.Human("%s\n", historyLine(item))
	}
	if result.NextCursor != nil {
		inv.Output.Human("More request history is available. Run `jitguard history --all` to see all.\n")
	}
	return nil
}

func loadHistory(ctx context.Context, client *api.Client, all bool) (api.RequestsPage, error) {
	result := api.RequestsPage{Items: make([]api.RequestSummary, 0)}
	limit := listPageSize
	if !all {
		limit = historyDefaultLimit
	}
	err := paginateRequests(ctx, client, api.ListRequestsOptions{Limit: limit}, func(page *api.RequestsPage) (bool, error) {
		result.Items = append(result.Items, requeststate.FilterHistory(page.Items)...)
		next := ""
		if page.NextCursor != nil {
			next = strings.TrimSpace(*page.NextCursor)
		}
		if all {
			return next == "", nil
		}
		if len(result.Items) >= historyDefaultLimit || next == "" {
			if next != "" {
				result.NextCursor = &next
			}
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return api.RequestsPage{}, err
	}
	return result, nil
}

func historyLine(item api.RequestSummary) string {
	parts := []string{
		formatTimestamp(item.RequestedAt),
		item.AccessRequestID,
		requeststate.HistoryOutcomeLabel(item),
	}
	if code := requeststate.HistoryReasonCode(item); code != "" {
		parts = append(parts, "reason code: "+code)
	}
	parts = append(parts, accountLabel(item.AccountName, item.AccountID), permissionSetLabel(item.PermissionSetName, item.PermissionSetARN))
	if item.Promotion != nil && item.Promotion.EndedAt != nil {
		parts = append(parts, "ended "+formatTimestamp(*item.Promotion.EndedAt))
	}
	return strings.Join(parts, "  ")
}
