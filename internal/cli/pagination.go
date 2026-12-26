package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

// listPageSize is the server maximum page size for request listings.
const listPageSize = 100

type requestPageVisitor func(page *api.RequestsPage) (stop bool, err error)

// paginateRequests follows keyset pagination and guards against a non-advancing cursor.
func paginateRequests(ctx context.Context, client *api.Client, opts api.ListRequestsOptions, visit requestPageVisitor) error {
	seen := map[string]bool{}
	cursor := ""
	for {
		if seen[cursor] {
			return errors.New("pagination cursor did not advance")
		}
		seen[cursor] = true
		pageOpts := opts
		pageOpts.Cursor = cursor
		page, err := client.ListRequests(ctx, pageOpts)
		if err != nil {
			return err
		}
		stop, err := visit(page)
		if err != nil {
			return err
		}
		if stop || page.NextCursor == nil {
			return nil
		}
		next := strings.TrimSpace(*page.NextCursor)
		if next == "" {
			return nil
		}
		cursor = next
	}
}

func listRequestsAll(ctx context.Context, client *api.Client, status string, limit int) ([]api.RequestSummary, error) {
	items := make([]api.RequestSummary, 0)
	err := paginateRequests(ctx, client, api.ListRequestsOptions{Status: status, Limit: limit}, func(page *api.RequestsPage) (bool, error) {
		items = append(items, page.Items...)
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	return items, nil
}
