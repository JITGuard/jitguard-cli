package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

const (
	// listPageSize is the server maximum page size for request listings.
	listPageSize = 100
	// pendingApprovalDisplayState is the derived state of requests waiting on an approval decision.
	pendingApprovalDisplayState = "pending_approval"
	// activePromotionStatus filters realized Promotions that are still active.
	activePromotionStatus = "active"
)

// authenticatedClient opens the credential store and builds an authenticated client.
func (inv *Invocation) authenticatedClient() (*api.Client, error) {
	store, err := inv.App.OpenStore(inv.Output)
	if err != nil {
		return nil, fmt.Errorf("could not open credential store: %w", err)
	}
	return inv.AuthenticatedClient(store)
}

// mapAPIError leaves session, upgrade and cancellation errors intact and adds action context to others.
func mapAPIError(action string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var upgradeErr *api.VersionUnsupportedError
	if errors.As(err, &upgradeErr) {
		return err
	}
	if errors.Is(err, api.ErrNotLoggedIn) || errors.Is(err, api.ErrSessionExpired) {
		return err
	}
	return fmt.Errorf("%s: %w", action, err)
}

// mapAccessRequestError adds a generic not-found message for unknown or foreign request ids.
func mapAccessRequestError(action, id string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var upgradeErr *api.VersionUnsupportedError
	if errors.As(err, &upgradeErr) {
		return err
	}
	if errors.Is(err, api.ErrNotLoggedIn) || errors.Is(err, api.ErrSessionExpired) {
		return err
	}
	var apiErr *api.APIError
	if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusNotFound || apiErr.ErrorCode() == "not_found") {
		return fmt.Errorf("access request %s was not found", id)
	}
	return fmt.Errorf("%s: %w", action, err)
}

// listRequestsAll follows keyset pagination until the server reports no next cursor.
func listRequestsAll(ctx context.Context, client *api.Client, status string, limit int) ([]api.RequestSummary, error) {
	items := make([]api.RequestSummary, 0)
	seen := map[string]bool{}
	cursor := ""
	for {
		if seen[cursor] {
			return nil, errors.New("pagination cursor did not advance")
		}
		seen[cursor] = true
		page, err := client.ListRequests(ctx, api.ListRequestsOptions{
			Status: status,
			Limit:  limit,
			Cursor: cursor,
		})
		if err != nil {
			return nil, err
		}
		items = append(items, page.Items...)
		if page.NextCursor == nil {
			return items, nil
		}
		next := strings.TrimSpace(*page.NextCursor)
		if next == "" {
			return items, nil
		}
		cursor = next
	}
}

type statusResult struct {
	PendingRequests  []api.RequestSummary `json:"pendingRequests"`
	ActivePromotions []api.RequestSummary `json:"activePromotions"`
}

func statusCommand() *Command {
	return &Command{
		Name:    "status",
		Summary: "Show pending Access requests and active Promotions",
		Usage:   "jitguard status [--endpoint URL] [--json]",
		Description: "Shows your Access requests waiting on approval, followed by your\n" +
			"active Promotions with remaining time and expiry.",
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
	pending, err := listRequestsAll(ctx, client, pendingApprovalDisplayState, listPageSize)
	if err != nil {
		return mapAPIError("could not load status", err)
	}
	active, err := listRequestsAll(ctx, client, activePromotionStatus, listPageSize)
	if err != nil {
		return mapAPIError("could not load status", err)
	}
	result := statusResult{
		PendingRequests:  make([]api.RequestSummary, 0, len(pending)),
		ActivePromotions: make([]api.RequestSummary, 0, len(active)),
	}
	for _, item := range pending {
		if item.DisplayState == pendingApprovalDisplayState {
			result.PendingRequests = append(result.PendingRequests, item)
		}
	}
	for _, item := range active {
		if item.DisplayState == "granted" && item.Promotion != nil && item.Promotion.Status == activePromotionStatus {
			result.ActivePromotions = append(result.ActivePromotions, item)
		}
	}
	if inv.Output.IsJSON() {
		return inv.Output.WriteJSON(result)
	}
	renderStatus(inv.Output, result, inv.now())
	return nil
}

func renderStatus(out *Output, result statusResult, now time.Time) {
	if len(result.PendingRequests) == 0 && len(result.ActivePromotions) == 0 {
		out.Human("No pending Access requests.\nNo active Promotions.\n")
		return
	}
	out.Human("Pending Access requests:\n")
	if len(result.PendingRequests) == 0 {
		out.Human("  None.\n")
	} else {
		for _, item := range result.PendingRequests {
			// The read surface exposes requestedAt and durationSeconds but not the
			// separate Approval-record expiry, so show the requested window expiry.
			expiry := requestedExpiry(item)
			out.Human("  %s  %s  %s  waiting since %s  expires %s  waiting on approval\n",
				item.AccessRequestID,
				accountLabel(item.AccountName, item.AccountID),
				permissionSetLabel(item.PermissionSetName, item.PermissionSetARN),
				formatTimestamp(item.RequestedAt),
				formatTimestamp(expiry),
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

func requestedExpiry(item api.RequestSummary) time.Time {
	if item.DurationSeconds <= 0 {
		return item.RequestedAt
	}
	return item.RequestedAt.Add(durationFromSeconds(item.DurationSeconds))
}

func durationFromSeconds(seconds int) time.Duration {
	return time.Duration(seconds) * time.Second
}

func accountLabel(name, id string) string {
	name = strings.TrimSpace(name)
	id = strings.TrimSpace(id)
	switch {
	case id == "":
		return name
	case name == "" || name == id:
		return id
	default:
		return name + " (" + id + ")"
	}
}

func permissionSetLabel(name, arn string) string {
	name = strings.TrimSpace(name)
	arn = strings.TrimSpace(arn)
	if name == "" {
		return arn
	}
	return name
}

func formatTimestamp(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05 UTC")
}

func formatDuration(duration time.Duration) string {
	if duration < 0 {
		duration = 0
	}
	totalSeconds := int64(duration / time.Second)
	if totalSeconds < 60 {
		return fmt.Sprintf("%ds", totalSeconds)
	}
	totalMinutes := totalSeconds / 60
	if totalMinutes < 60 {
		return fmt.Sprintf("%dm", totalMinutes)
	}
	hours := totalMinutes / 60
	minutes := totalMinutes % 60
	if hours >= 24 {
		days := hours / 24
		hours = hours % 24
		if hours > 0 {
			return fmt.Sprintf("%dd %dh", days, hours)
		}
		return fmt.Sprintf("%dd", days)
	}
	if minutes > 0 {
		return fmt.Sprintf("%dh %dm", hours, minutes)
	}
	return fmt.Sprintf("%dh", hours)
}
