package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

func passthroughError(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var upgradeErr *api.VersionUnsupportedError
	if errors.As(err, &upgradeErr) {
		return true
	}
	return errors.Is(err, api.ErrNotLoggedIn) || errors.Is(err, api.ErrSessionExpired)
}

// mapAPIError leaves session, upgrade and cancellation errors intact and adds action context to others.
func mapAPIError(action string, err error) error {
	if err == nil || passthroughError(err) {
		return err
	}
	return fmt.Errorf("%s: %w", action, err)
}

// mapAccessRequestError maps unknown or foreign ids to a generic not-found error.
func mapAccessRequestError(action, id string, err error) error {
	if err == nil || passthroughError(err) {
		return err
	}
	var apiErr *api.APIError
	if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusNotFound || apiErr.ErrorCode() == "not_found") {
		return fmt.Errorf("access request %s was not found", id)
	}
	return fmt.Errorf("%s: %w", action, err)
}
