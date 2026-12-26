// Package requeststate holds the pure Access request display-state rules and labels.
package requeststate

import "github.com/JITGuard/jitguard-cli/internal/api"

const (
	DisplayChecking        = "checking"
	DisplayPendingApproval = "pending_approval"
	DisplayApproved        = "approved"
	DisplayGranted         = "granted"
	DisplayDenied          = "denied"
	DisplayRejected        = "rejected"
	DisplayFailed          = "failed"
	DisplayExpired         = "expired"

	PromotionActive    = "active"
	PromotionCompleted = "completed"
	PromotionCancelled = "cancelled"
)

var (
	terminalRequestOutcomes = []string{DisplayDenied, DisplayRejected, DisplayFailed, DisplayExpired}
	terminalDisplayStates   = append([]string{DisplayGranted}, terminalRequestOutcomes...)
	inFlightDisplayStates   = []string{DisplayChecking, DisplayPendingApproval, DisplayApproved}
	terminalDisplayStateSet = toSet(terminalDisplayStates)
	inFlightDisplayStateSet = toSet(inFlightDisplayStates)
	terminalOutcomeSet      = toSet(terminalRequestOutcomes)
)

func toSet(values []string) map[string]struct{} {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		set[value] = struct{}{}
	}
	return set
}

// IsTerminalDisplayState reports whether a display state ends the request.
func IsTerminalDisplayState(state string) bool {
	_, ok := terminalDisplayStateSet[state]
	return ok
}

// IsInFlightDisplayState reports whether a display state is still in progress.
func IsInFlightDisplayState(state string) bool {
	_, ok := inFlightDisplayStateSet[state]
	return ok
}

// IsHistoryOutcome reports whether a request belongs in terminal history.
func IsHistoryOutcome(item api.RequestSummary) bool {
	if _, ok := terminalOutcomeSet[string(item.DisplayState)]; ok {
		return true
	}
	if item.DisplayState != DisplayGranted || item.Promotion == nil {
		return false
	}
	return item.Promotion.Status == PromotionCompleted || item.Promotion.Status == PromotionCancelled
}

// FilterHistory keeps only terminal outcome requests, preserving order.
func FilterHistory(items []api.RequestSummary) []api.RequestSummary {
	filtered := make([]api.RequestSummary, 0, len(items))
	for _, item := range items {
		if IsHistoryOutcome(item) {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

// HistoryOutcomeLabel renders the terminal outcome label for history rows.
func HistoryOutcomeLabel(item api.RequestSummary) string {
	if _, ok := terminalOutcomeSet[string(item.DisplayState)]; ok {
		return string(item.DisplayState)
	}
	if item.DisplayState == DisplayGranted {
		if item.Promotion == nil {
			return DisplayGranted
		}
		switch item.Promotion.Status {
		case PromotionCompleted:
			return "ended (Promotion completed)"
		case PromotionCancelled:
			return "ended (Promotion cancelled)"
		default:
			return "granted (Promotion " + item.Promotion.Status + ")"
		}
	}
	return string(item.DisplayState)
}

// HistoryReasonCode picks the Promotion end reason before the request reason code.
func HistoryReasonCode(item api.RequestSummary) string {
	if item.Promotion != nil && item.Promotion.EndReason != "" {
		return item.Promotion.EndReason
	}
	return item.ReasonCode
}

// IsActivePromotion reports whether a request has an active Promotion.
func IsActivePromotion(item api.RequestSummary) bool {
	return item.DisplayState == DisplayGranted &&
		item.Promotion != nil &&
		item.Promotion.Status == PromotionActive
}

// Status is the split status view of pending requests and active Promotions.
type Status struct {
	PendingRequests  []api.RequestSummary `json:"pendingRequests"`
	ActivePromotions []api.RequestSummary `json:"activePromotions"`
}

// DeriveStatus filters pending requests and active Promotions from list reads.
func DeriveStatus(pending, active []api.RequestSummary) Status {
	result := Status{
		PendingRequests:  make([]api.RequestSummary, 0, len(pending)),
		ActivePromotions: make([]api.RequestSummary, 0, len(active)),
	}
	for _, item := range pending {
		if item.DisplayState == DisplayPendingApproval {
			result.PendingRequests = append(result.PendingRequests, item)
		}
	}
	for _, item := range active {
		if IsActivePromotion(item) {
			result.ActivePromotions = append(result.ActivePromotions, item)
		}
	}
	return result
}

// RequestStateLabel renders the lifecycle label for one request detail.
func RequestStateLabel(detail *api.RequestDetail) string {
	switch detail.DisplayState {
	case DisplayChecking:
		return "checking — waiting for evaluation"
	case DisplayPendingApproval:
		return "pending approval — waiting on approval"
	case DisplayApproved:
		return "approved — awaiting grant"
	case DisplayGranted:
		if detail.Promotion == nil {
			return DisplayGranted
		}
		switch detail.Promotion.Status {
		case PromotionActive:
			return "granted — Promotion active"
		case PromotionCompleted:
			return "ended — Promotion completed"
		case PromotionCancelled:
			return "ended — Promotion cancelled"
		default:
			return "granted — Promotion " + detail.Promotion.Status
		}
	case "":
		return detail.State
	default:
		return string(detail.DisplayState)
	}
}
