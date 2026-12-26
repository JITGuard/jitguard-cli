package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

type actionRequestCapture struct {
	mu          sync.Mutex
	methods     []string
	paths       []string
	escaped     []string
	queries     []string
	keys        []string
	auths       []string
	bodies      []string
	contentType []string
}

func (c *actionRequestCapture) capture(r *http.Request) {
	var body []byte
	if r.Body != nil {
		buf := make([]byte, 0, 128)
		tmp := make([]byte, 128)
		for {
			n, err := r.Body.Read(tmp)
			if n > 0 {
				buf = append(buf, tmp[:n]...)
			}
			if err != nil {
				break
			}
		}
		body = buf
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.methods = append(c.methods, r.Method)
	c.paths = append(c.paths, r.URL.Path)
	c.escaped = append(c.escaped, r.URL.EscapedPath())
	c.queries = append(c.queries, r.URL.RawQuery)
	c.keys = append(c.keys, r.Header.Get("Idempotency-Key"))
	c.auths = append(c.auths, r.Header.Get("Authorization"))
	c.bodies = append(c.bodies, string(body))
	c.contentType = append(c.contentType, r.Header.Get("Content-Type"))
}

func (c *actionRequestCapture) snapshot() (methods, escaped, queries, keys, auths, bodies, contentTypes []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	copyOf := func(in []string) []string { return append([]string(nil), in...) }
	return copyOf(c.methods), copyOf(c.escaped), copyOf(c.queries), copyOf(c.keys), copyOf(c.auths), copyOf(c.bodies), copyOf(c.contentType)
}

func writeActionJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func newActionTestClient(t *testing.T, serverURL string) *api.Client {
	t.Helper()
	client, err := api.NewClient(api.Options{Endpoint: serverURL, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	client.SetTokenSource(stubTokenSource{access: "test-access-token"})
	return client
}

func TestExtendPromotionClientRequest(t *testing.T) {
	capture := &actionRequestCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.capture(r)
		writeActionJSON(w, http.StatusAccepted, map[string]any{"state": "accepted"})
	}))
	defer server.Close()
	client := newActionTestClient(t, server.URL)

	response, err := client.ExtendPromotion(context.Background(), "GRANT#1", 3600, "key-1")
	if err != nil {
		t.Fatalf("ExtendPromotion() error = %v", err)
	}
	if response.State != "accepted" {
		t.Fatalf("response = %+v, want accepted", response)
	}
	methods, escaped, _, keys, auths, bodies, contentTypes := capture.snapshot()
	if len(methods) != 1 || methods[0] != http.MethodPost {
		t.Fatalf("methods = %v, want POST", methods)
	}
	if escaped[0] != "/api/v1/cli/promotions/GRANT%231/extend" {
		t.Fatalf("escaped path = %q, want encoded promotion id", escaped[0])
	}
	if keys[0] != "key-1" {
		t.Fatalf("Idempotency-Key = %q, want key-1", keys[0])
	}
	if auths[0] != "Bearer test-access-token" {
		t.Fatalf("Authorization = %q, want bearer token", auths[0])
	}
	if bodies[0] != `{"extraDurationSeconds":3600}` {
		t.Fatalf("body = %q, want exact extend body", bodies[0])
	}
	if contentTypes[0] != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", contentTypes[0])
	}
}

func TestEndPromotionClientRequestSendsNoBody(t *testing.T) {
	capture := &actionRequestCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.capture(r)
		writeActionJSON(w, http.StatusAccepted, map[string]any{"state": "accepted"})
	}))
	defer server.Close()
	client := newActionTestClient(t, server.URL)
	if _, err := client.EndPromotion(context.Background(), "GRANT#1", "key-end"); err != nil {
		t.Fatalf("EndPromotion() error = %v", err)
	}
	methods, escaped, _, keys, _, bodies, _ := capture.snapshot()
	if len(methods) != 1 || methods[0] != http.MethodPost {
		t.Fatalf("methods = %v, want POST", methods)
	}
	if escaped[0] != "/api/v1/cli/promotions/GRANT%231/end" || keys[0] != "key-end" || bodies[0] != "" {
		t.Fatalf("end request = path %q key %q body %q", escaped[0], keys[0], bodies[0])
	}
}

func TestDecideApprovalClientRequest(t *testing.T) {
	capture := &actionRequestCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.capture(r)
		writeActionJSON(w, http.StatusAccepted, map[string]any{"state": "accepted"})
	}))
	defer server.Close()
	client := newActionTestClient(t, server.URL)
	if _, err := client.DecideApproval(context.Background(), "approval#1", "denied", "key-deny"); err != nil {
		t.Fatalf("DecideApproval() error = %v", err)
	}
	methods, escaped, _, keys, _, bodies, _ := capture.snapshot()
	if len(methods) != 1 || methods[0] != http.MethodPost {
		t.Fatalf("methods = %v, want POST", methods)
	}
	if escaped[0] != "/api/v1/cli/approvals/approval%231/decision" || keys[0] != "key-deny" {
		t.Fatalf("decision request = path %q key %q", escaped[0], keys[0])
	}
	if bodies[0] != `{"decision":"denied"}` {
		t.Fatalf("body = %q, want exact decision body", bodies[0])
	}
}

func TestActionClientValidatesInputsWithoutCallingAPI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("server must not be called for invalid client input: %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()
	client := newActionTestClient(t, server.URL)
	if _, err := client.ExtendPromotion(context.Background(), "", 3600, "key"); err == nil {
		t.Fatal("ExtendPromotion() with empty id error = nil, want error")
	}
	if _, err := client.ExtendPromotion(context.Background(), "promo-1", 0, "key"); err == nil {
		t.Fatal("ExtendPromotion() with zero duration error = nil, want error")
	}
	if _, err := client.ExtendPromotion(context.Background(), "promo-1", 60, " "); err == nil {
		t.Fatal("ExtendPromotion() with blank idempotency key error = nil, want error")
	}
	if _, err := client.EndPromotion(context.Background(), "promo-1", strings.Repeat("x", 257)); err == nil {
		t.Fatal("EndPromotion() with oversized idempotency key error = nil, want error")
	}
	if _, err := client.DecideApproval(context.Background(), "approval-1", "maybe", "key"); err == nil {
		t.Fatal("DecideApproval() with invalid decision error = nil, want error")
	}
}

func TestActionClientRejectsUnexpectedAcceptedState(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeActionJSON(w, http.StatusAccepted, map[string]any{"state": "pending"})
	}))
	defer server.Close()
	client := newActionTestClient(t, server.URL)
	_, err := client.ExtendPromotion(context.Background(), "promo-1", 60, "key")
	if err == nil || !strings.Contains(err.Error(), "unexpected state") {
		t.Fatalf("ExtendPromotion() error = %v, want unexpected state error", err)
	}
}

func TestListApprovalsClientRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/cli/approvals" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-access-token" {
			t.Errorf("Authorization = %q, want bearer token", r.Header.Get("Authorization"))
		}
		writeActionJSON(w, http.StatusOK, map[string]any{
			"approvals": []any{
				map[string]any{
					"approvalId":        "request-1",
					"accountId":         "267047063437",
					"accountName":       "the_wilmotts",
					"permissionSetArn":  "arn:aws:sso:::permissionSet/ssoins-itest/ps-admin",
					"permissionSetName": "JitGuard-Admin",
					"requesterEmail":    "requester@test.com",
					"reason":            "incident response",
					"requestedAt":       "2026-12-01T09:00:00.000Z",
					"durationSeconds":   3600,
				},
			},
		})
	}))
	defer server.Close()
	client := newActionTestClient(t, server.URL)
	approvals, err := client.ListApprovals(context.Background())
	if err != nil {
		t.Fatalf("ListApprovals() error = %v", err)
	}
	if len(approvals) != 1 || approvals[0].ApprovalID != "request-1" || approvals[0].AccountName != "the_wilmotts" || approvals[0].RequesterEmail != "requester@test.com" {
		t.Fatalf("approvals = %+v", approvals)
	}
}

func TestListApprovalsClientEmptyArrayIsNotNil(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"approvals":[]}`))
	}))
	defer server.Close()
	client := newActionTestClient(t, server.URL)
	approvals, err := client.ListApprovals(context.Background())
	if err != nil {
		t.Fatalf("ListApprovals() error = %v", err)
	}
	if approvals == nil || len(approvals) != 0 {
		t.Fatalf("approvals = %#v, want non-nil empty slice", approvals)
	}
}

func TestListActivePromotionsClientFollowsPagesAndFiltersActive(t *testing.T) {
	capture := &actionRequestCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.capture(r)
		if r.URL.Path != "/api/v1/cli/requests" {
			t.Errorf("path = %q, want /api/v1/cli/requests", r.URL.Path)
		}
		if r.URL.Query().Get("status") != "active" || r.URL.Query().Get("limit") != "100" {
			t.Errorf("query = %q, want status=active and limit=100", r.URL.RawQuery)
		}
		if r.URL.Query().Get("cursor") == "cursor-1" {
			writeActionJSON(w, http.StatusOK, map[string]any{
				"items": []any{
					map[string]any{
						"accountId":         "222",
						"accountName":       "prod",
						"permissionSetArn":  "arn:ps-readonly",
						"permissionSetName": "ReadOnly",
						"promotion": map[string]any{
							"promotionId": "promo-2",
							"status":      "active",
							"startedAt":   "2026-12-01T09:00:00.000Z",
							"expiresAt":   "2026-12-01T12:00:00.000Z",
						},
					},
				},
				"nextCursor": nil,
			})
			return
		}
		writeActionJSON(w, http.StatusOK, map[string]any{
			"items": []any{
				map[string]any{
					"accountId":         "111",
					"accountName":       "dev",
					"permissionSetArn":  "arn:ps-admin",
					"permissionSetName": "Admin",
					"promotion": map[string]any{
						"promotionId": "promo-1",
						"status":      "active",
						"startedAt":   "2026-12-01T08:00:00.000Z",
						"expiresAt":   "2026-12-01T11:00:00.000Z",
					},
				},
				map[string]any{
					"accountId":         "333",
					"accountName":       "old",
					"permissionSetArn":  "arn:ps-old",
					"permissionSetName": "Old",
					"promotion": map[string]any{
						"promotionId": "promo-9",
						"status":      "completed",
						"startedAt":   "2026-11-01T08:00:00.000Z",
					},
				},
				map[string]any{
					"accountId":         "444",
					"accountName":       "none",
					"permissionSetArn":  "arn:ps-none",
					"permissionSetName": "None",
					"promotion":         nil,
				},
			},
			"nextCursor": "cursor-1",
		})
	}))
	defer server.Close()
	client := newActionTestClient(t, server.URL)
	promotions, err := client.ListActivePromotions(context.Background())
	if err != nil {
		t.Fatalf("ListActivePromotions() error = %v", err)
	}
	if len(promotions) != 2 {
		t.Fatalf("promotions = %+v, want 2 active Promotions across pages", promotions)
	}
	if promotions[0].PromotionID != "promo-1" || promotions[0].AccountName != "dev" || promotions[0].PermissionSetName != "Admin" || promotions[0].ExpiresAt != "2026-12-01T11:00:00.000Z" {
		t.Fatalf("promotions[0] = %+v", promotions[0])
	}
	if promotions[1].PromotionID != "promo-2" || promotions[1].AccountName != "prod" {
		t.Fatalf("promotions[1] = %+v", promotions[1])
	}
	methods, _, queries, _, _, _, _ := capture.snapshot()
	if len(methods) != 2 || methods[0] != http.MethodGet || methods[1] != http.MethodGet {
		t.Fatalf("methods = %v, want two GET pages", methods)
	}
	if !strings.Contains(queries[0], "status=active") || !strings.Contains(queries[1], "cursor=cursor-1") {
		t.Fatalf("queries = %v, want active page then cursor page", queries)
	}
}
