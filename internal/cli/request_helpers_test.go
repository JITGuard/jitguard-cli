package cli_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/credstore"
	"github.com/JITGuard/jitguard-cli/internal/testutil"
)

// authenticate seeds a stored CLI session for the harness server's endpoint.
func (h *harness) authenticate() {
	h.t.Helper()
	h.saveCredentials(h.server.URL+"/api/v1/cli", testSessionID)
}

// saveCredentials stores a CLI session for endpoint in the harness credential store.
func (h *harness) saveCredentials(endpoint, sessionID string) {
	h.t.Helper()
	err := h.store.Save(context.Background(), credstore.Credentials{
		Endpoint:             endpoint,
		SessionID:            sessionID,
		AccessToken:          testAccess,
		RefreshToken:         testRefresh,
		TokenType:            "Bearer",
		AccessTokenExpiresAt: fixedNow.Add(15 * time.Minute),
	})
	if err != nil {
		h.t.Fatalf("seed stored credentials: %v", err)
	}
}

func noServerHandler(t *testing.T) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("server must not be called: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	})
}

func writeRequestsPage(w http.ResponseWriter, page api.RequestsPage) {
	if page.Items == nil {
		page.Items = []api.RequestSummary{}
	}
	writeJSON(w, http.StatusOK, page, nil)
}

func requireQuery(t *testing.T, r *http.Request, key, want string) {
	t.Helper()
	if got := r.URL.Query().Get(key); got != want {
		t.Errorf("query %s = %q, want %q (URI %q)", key, got, want, r.RequestURI)
	}
}

func versionHeaders(latest, minimum string) map[string]string {
	return map[string]string{
		api.HeaderLatestVersion:  latest,
		api.HeaderMinimumVersion: minimum,
	}
}

func ptrTime(t time.Time) *time.Time {
	return &t
}

func pendingSummary(id string, requestedAt time.Time, approvalExpiresAt *time.Time) api.RequestSummary {
	opts := []testutil.SummaryOption{}
	if approvalExpiresAt != nil {
		opts = append(opts, testutil.WithApprovalExpiresAt(*approvalExpiresAt))
	}
	return testutil.Summary(id, "pending_approval", requestedAt, opts...)
}

func activeSummary(id, promotionID string, startedAt, expiresAt time.Time) api.RequestSummary {
	promotion := testutil.Promotion(promotionID, "active", startedAt, testutil.WithPromotionExpiresAt(expiresAt))
	return testutil.Summary(id, "granted", startedAt, testutil.WithPromotion(promotion))
}

func endedSummary(id, promotionID, status string, requestedAt, startedAt, expiresAt, endedAt time.Time, endReason string) api.RequestSummary {
	promotion := testutil.Promotion(
		promotionID,
		status,
		startedAt,
		testutil.WithPromotionExpiresAt(expiresAt),
		testutil.WithPromotionEndedAt(endedAt),
		testutil.WithPromotionEndReason(endReason),
	)
	return testutil.Summary(id, "granted", requestedAt, testutil.WithPromotion(promotion))
}

func getRequestsHandler(t *testing.T, handle func(w http.ResponseWriter, r *http.Request)) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if r.URL.Path != "/api/v1/cli/requests" {
			t.Errorf("path = %q, want /api/v1/cli/requests", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer "+testAccess {
			t.Errorf("Authorization = %q, want bearer access token", r.Header.Get("Authorization"))
		}
		handle(w, r)
	})
}

func getRequestDetailHandler(t *testing.T, id, waitSeconds string, handle func(w http.ResponseWriter, r *http.Request)) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if r.URL.Path != "/api/v1/cli/requests/"+id {
			t.Errorf("path = %q, want /api/v1/cli/requests/%s", r.URL.Path, id)
		}
		escaped := url.PathEscape(id)
		if !strings.Contains(r.RequestURI, escaped) {
			t.Errorf("RequestURI = %q, want escaped %q", r.RequestURI, escaped)
		}
		if r.Header.Get("Authorization") != "Bearer "+testAccess {
			t.Errorf("Authorization = %q, want bearer access token", r.Header.Get("Authorization"))
		}
		query := r.URL.Query()
		if waitSeconds == "" {
			if _, present := query["waitSeconds"]; present {
				t.Errorf("unexpected waitSeconds query: %q", r.RequestURI)
			}
		} else if got := query.Get("waitSeconds"); got != waitSeconds {
			t.Errorf("waitSeconds = %q, want %s", got, waitSeconds)
		}
		handle(w, r)
	})
}
