package cli_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/credstore"
)

const (
	testRequestID         = "AR#01J8ZINTERACTION00000001"
	testAccountID         = "267047063437"
	testAccountName       = "Prod"
	testPermissionSetName = "JitGuard-Admin"
	testPermissionSetARN  = "arn:aws:sso:::permissionSet/ssoins-itest/ps-itest-admin"
)

// authenticate seeds a stored CLI session for the harness server's endpoint.
func (h *harness) authenticate() {
	h.t.Helper()
	endpoint := h.server.URL + "/api/v1/cli"
	err := h.store.Save(context.Background(), credstore.Credentials{
		Endpoint:             endpoint,
		SessionID:            testSessionID,
		AccessToken:          testAccess,
		RefreshToken:         testRefresh,
		TokenType:            "Bearer",
		AccessTokenExpiresAt: fixedNow.Add(15 * time.Minute),
	})
	if err != nil {
		h.t.Fatalf("seed stored credentials: %v", err)
	}
}

func summaryJSON(id, displayState, requestedAt string) map[string]any {
	state := displayState
	switch displayState {
	case "granted", "approved":
		state = "approved"
	}
	item := map[string]any{
		"accessRequestId":   id,
		"requesterEmail":    "ada@example.com",
		"promotedEmail":     "ada@example.com",
		"accountId":         testAccountID,
		"accountName":       testAccountName,
		"permissionSetArn":  testPermissionSetARN,
		"permissionSetName": testPermissionSetName,
		"requestedAt":       requestedAt,
		"durationSeconds":   7200,
		"reason":            "incident response",
		"state":             state,
		"displayState":      displayState,
		"promotion":         nil,
	}
	if displayState == "granted" || displayState == "approved" || displayState == "denied" ||
		displayState == "rejected" || displayState == "failed" || displayState == "expired" {
		item["outcome"] = state
	}
	if displayState == "denied" || displayState == "rejected" || displayState == "failed" || displayState == "expired" {
		item["reasonCode"] = "reason_" + displayState
	}
	return item
}

func activePromotion(id, promotionID, startedAt, expiresAt string) map[string]any {
	item := summaryJSON(id, "granted", startedAt)
	item["promotion"] = map[string]any{
		"promotionId": promotionID,
		"status":      "active",
		"startedAt":   startedAt,
		"expiresAt":   expiresAt,
	}
	return item
}

func endedPromotion(id, promotionID, status, requestedAt, startedAt, expiresAt, endedAt, endReason string) map[string]any {
	item := summaryJSON(id, "granted", requestedAt)
	item["promotion"] = map[string]any{
		"promotionId": promotionID,
		"status":      status,
		"startedAt":   startedAt,
		"expiresAt":   expiresAt,
		"endedAt":     endedAt,
		"endReason":   endReason,
	}
	return item
}

func detailJSON(id, displayState, requestedAt string) map[string]any {
	item := summaryJSON(id, displayState, requestedAt)
	item["updatedAt"] = requestedAt
	return item
}

func writeRequestsPage(w http.ResponseWriter, items []map[string]any, nextCursor any) {
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":      items,
		"nextCursor": nextCursor,
	}, nil)
}

func requireQuery(t *testing.T, r *http.Request, key, want string) {
	t.Helper()
	if got := r.URL.Query().Get(key); got != want {
		t.Errorf("query %s = %q, want %q (URI %q)", key, got, want, r.RequestURI)
	}
}
