package cli

import (
	"context"
	"errors"
	"flag"
	"strings"

	"github.com/JITGuard/jitguard-cli/internal/api"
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

type historyResult struct {
	Items      []api.RequestSummary `json:"items"`
	NextCursor *string              `json:"nextCursor"`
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

func loadHistory(ctx context.Context, client *api.Client, all bool) (historyResult, error) {
	result := historyResult{Items: make([]api.RequestSummary, 0)}
	limit := listPageSize
	if !all {
		limit = historyDefaultLimit
	}
	seen := map[string]bool{}
	cursor := ""
	for {
		if seen[cursor] {
			return historyResult{}, errors.New("pagination cursor did not advance")
		}
		seen[cursor] = true
		page, err := client.ListRequests(ctx, api.ListRequestsOptions{
			Limit:  limit,
			Cursor: cursor,
		})
		if err != nil {
			return historyResult{}, err
		}
		for _, item := range page.Items {
			if isHistoryOutcome(item) {
				result.Items = append(result.Items, item)
			}
		}
		next := ""
		if page.NextCursor != nil {
			next = strings.TrimSpace(*page.NextCursor)
		}
		if all {
			if next == "" {
				return result, nil
			}
			cursor = next
			continue
		}
		if len(result.Items) >= historyDefaultLimit || next == "" {
			if next != "" {
				result.NextCursor = &next
			}
			return result, nil
		}
		cursor = next
	}
}

func isHistoryOutcome(item api.RequestSummary) bool {
	switch item.DisplayState {
	case "denied", "rejected", "failed", "expired":
		return true
	case "granted":
		if item.Promotion == nil {
			return false
		}
		return item.Promotion.Status == "completed" || item.Promotion.Status == "cancelled"
	default:
		return false
	}
}

func historyLine(item api.RequestSummary) string {
	parts := []string{
		formatTimestamp(item.RequestedAt),
		item.AccessRequestID,
		historyOutcomeLabel(item),
	}
	if code := historyReasonCode(item); code != "" {
		parts = append(parts, "reason code: "+code)
	}
	parts = append(parts, accountLabel(item.AccountName, item.AccountID), permissionSetLabel(item.PermissionSetName, item.PermissionSetARN))
	if item.Promotion != nil && item.Promotion.EndedAt != nil {
		parts = append(parts, "ended "+formatTimestamp(*item.Promotion.EndedAt))
	}
	return strings.Join(parts, "  ")
}

func historyOutcomeLabel(item api.RequestSummary) string {
	switch item.DisplayState {
	case "denied", "rejected", "failed", "expired":
		return item.DisplayState
	case "granted":
		if item.Promotion == nil {
			return "granted"
		}
		switch item.Promotion.Status {
		case "completed":
			return "ended (Promotion completed)"
		case "cancelled":
			return "ended (Promotion cancelled)"
		default:
			return "granted (Promotion " + item.Promotion.Status + ")"
		}
	default:
		return item.DisplayState
	}
}

func historyReasonCode(item api.RequestSummary) string {
	if item.Promotion != nil && item.Promotion.EndReason != "" {
		return item.Promotion.EndReason
	}
	return item.ReasonCode
}
