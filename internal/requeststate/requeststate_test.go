package requeststate_test

import (
	"testing"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/requeststate"
)

func summary(id, displayState, promotionStatus string) api.RequestSummary {
	item := api.RequestSummary{
		AccessRequestID: id,
		DisplayState:    api.RequestDisplayState(displayState),
	}
	if promotionStatus != "" {
		item.Promotion = &api.RequestPromotion{
			PromotionID: "GRANT#" + id,
			Status:      promotionStatus,
		}
	}
	return item
}

func TestTerminalDisplayStatesFollowTheContractVocabulary(t *testing.T) {
	for _, state := range []string{"granted", "denied", "rejected", "failed", "expired"} {
		if !requeststate.IsTerminalDisplayState(state) {
			t.Errorf("IsTerminalDisplayState(%q) = false, want true", state)
		}
		if requeststate.IsInFlightDisplayState(state) {
			t.Errorf("IsInFlightDisplayState(%q) = true, want false", state)
		}
	}
	for _, state := range []string{"checking", "pending_approval", "approved"} {
		if requeststate.IsTerminalDisplayState(state) {
			t.Errorf("IsTerminalDisplayState(%q) = true, want false", state)
		}
		if !requeststate.IsInFlightDisplayState(state) {
			t.Errorf("IsInFlightDisplayState(%q) = false, want true", state)
		}
	}
	for _, state := range []string{"", "unknown"} {
		if requeststate.IsTerminalDisplayState(state) || requeststate.IsInFlightDisplayState(state) {
			t.Errorf("state %q should be neither terminal nor in-flight", state)
		}
	}
}

func TestIsHistoryOutcomeCoversTerminalRequestsAndEndedPromotions(t *testing.T) {
	for _, state := range []string{"denied", "rejected", "failed", "expired"} {
		if !requeststate.IsHistoryOutcome(summary("AR#1", state, "")) {
			t.Errorf("terminal outcome %q should be history", state)
		}
	}
	for _, status := range []string{"completed", "cancelled"} {
		if !requeststate.IsHistoryOutcome(summary("AR#1", "granted", status)) {
			t.Errorf("granted Promotion %q should be history", status)
		}
	}
	for _, state := range []string{"checking", "pending_approval", "approved"} {
		if requeststate.IsHistoryOutcome(summary("AR#1", state, "")) {
			t.Errorf("in-flight state %q should not be history", state)
		}
	}
	if requeststate.IsHistoryOutcome(summary("AR#1", "granted", "active")) {
		t.Error("active Promotion should not be history")
	}
	if requeststate.IsHistoryOutcome(summary("AR#1", "granted", "")) {
		t.Error("granted without a Promotion should not be history")
	}
}

func TestFilterHistoryKeepsOnlyTerminalOutcomesInOrder(t *testing.T) {
	items := []api.RequestSummary{
		summary("AR#active", "granted", "active"),
		summary("AR#denied", "denied", ""),
		summary("AR#pending", "pending_approval", ""),
		summary("AR#completed", "granted", "completed"),
		summary("AR#expired", "expired", ""),
	}
	got := requeststate.FilterHistory(items)
	if len(got) != 3 || got[0].AccessRequestID != "AR#denied" || got[1].AccessRequestID != "AR#completed" || got[2].AccessRequestID != "AR#expired" {
		t.Fatalf("FilterHistory() = %+v, want denied, completed, expired", got)
	}
}

func TestHistoryOutcomeLabelAndReasonCode(t *testing.T) {
	tests := []struct {
		name string
		item api.RequestSummary
		want string
	}{
		{name: "denied", item: summary("AR#1", "denied", ""), want: "denied"},
		{name: "rejected", item: summary("AR#1", "rejected", ""), want: "rejected"},
		{name: "failed", item: summary("AR#1", "failed", ""), want: "failed"},
		{name: "expired", item: summary("AR#1", "expired", ""), want: "expired"},
		{name: "granted without promotion", item: summary("AR#1", "granted", ""), want: "granted"},
		{name: "completed promotion", item: summary("AR#1", "granted", "completed"), want: "ended (Promotion completed)"},
		{name: "cancelled promotion", item: summary("AR#1", "granted", "cancelled"), want: "ended (Promotion cancelled)"},
		{name: "other promotion status", item: summary("AR#1", "granted", "active"), want: "granted (Promotion active)"},
		{name: "in-flight", item: summary("AR#1", "checking", ""), want: "checking"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := requeststate.HistoryOutcomeLabel(tt.item); got != tt.want {
				t.Fatalf("HistoryOutcomeLabel() = %q, want %q", got, tt.want)
			}
		})
	}

	item := summary("AR#1", "granted", "cancelled")
	item.Promotion.EndReason = "cancelled"
	item.ReasonCode = "ignored"
	if got := requeststate.HistoryReasonCode(item); got != "cancelled" {
		t.Fatalf("HistoryReasonCode() = %q, want Promotion end reason", got)
	}
	item.Promotion.EndReason = ""
	if got := requeststate.HistoryReasonCode(item); got != "ignored" {
		t.Fatalf("HistoryReasonCode() = %q, want request reason code", got)
	}
}

func TestDeriveStatusFiltersPendingAndActivePromotions(t *testing.T) {
	pending := []api.RequestSummary{
		summary("AR#pending", "pending_approval", ""),
		summary("AR#checking", "checking", ""),
	}
	active := []api.RequestSummary{
		summary("AR#active", "granted", "active"),
		summary("AR#completed", "granted", "completed"),
		summary("AR#pending-granted", "pending_approval", ""),
	}
	got := requeststate.DeriveStatus(pending, active)
	if len(got.PendingRequests) != 1 || got.PendingRequests[0].AccessRequestID != "AR#pending" {
		t.Fatalf("PendingRequests = %+v, want AR#pending", got.PendingRequests)
	}
	if len(got.ActivePromotions) != 1 || got.ActivePromotions[0].AccessRequestID != "AR#active" {
		t.Fatalf("ActivePromotions = %+v, want AR#active", got.ActivePromotions)
	}

	empty := requeststate.DeriveStatus(nil, nil)
	if empty.PendingRequests == nil || len(empty.PendingRequests) != 0 {
		t.Fatalf("empty PendingRequests = %#v, want non-nil empty slice", empty.PendingRequests)
	}
	if empty.ActivePromotions == nil || len(empty.ActivePromotions) != 0 {
		t.Fatalf("empty ActivePromotions = %#v, want non-nil empty slice", empty.ActivePromotions)
	}
}

func TestRequestStateLabelCoversLifecycleAndPromotionStatuses(t *testing.T) {
	tests := []struct {
		name   string
		detail api.RequestDetail
		want   string
	}{
		{name: "checking", detail: api.RequestDetail{RequestSummary: api.RequestSummary{DisplayState: "checking"}}, want: "checking — waiting for evaluation"},
		{name: "pending", detail: api.RequestDetail{RequestSummary: api.RequestSummary{DisplayState: "pending_approval"}}, want: "pending approval — waiting on approval"},
		{name: "approved", detail: api.RequestDetail{RequestSummary: api.RequestSummary{DisplayState: "approved"}}, want: "approved — awaiting grant"},
		{name: "granted without promotion", detail: api.RequestDetail{RequestSummary: api.RequestSummary{DisplayState: "granted"}}, want: "granted"},
		{name: "active promotion", detail: api.RequestDetail{RequestSummary: api.RequestSummary{DisplayState: "granted", Promotion: &api.RequestPromotion{Status: "active"}}}, want: "granted — Promotion active"},
		{name: "completed promotion", detail: api.RequestDetail{RequestSummary: api.RequestSummary{DisplayState: "granted", Promotion: &api.RequestPromotion{Status: "completed"}}}, want: "ended — Promotion completed"},
		{name: "cancelled promotion", detail: api.RequestDetail{RequestSummary: api.RequestSummary{DisplayState: "granted", Promotion: &api.RequestPromotion{Status: "cancelled"}}}, want: "ended — Promotion cancelled"},
		{name: "other promotion status", detail: api.RequestDetail{RequestSummary: api.RequestSummary{DisplayState: "granted", Promotion: &api.RequestPromotion{Status: "ending"}}}, want: "granted — Promotion ending"},
		{name: "empty display state falls back to stored state", detail: api.RequestDetail{RequestSummary: api.RequestSummary{State: "approved"}}, want: "approved"},
		{name: "unknown display state passes through", detail: api.RequestDetail{RequestSummary: api.RequestSummary{DisplayState: "custom"}}, want: "custom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := requeststate.RequestStateLabel(&tt.detail); got != tt.want {
				t.Fatalf("RequestStateLabel() = %q, want %q", got, tt.want)
			}
		})
	}
}
