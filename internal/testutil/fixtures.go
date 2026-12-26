// Package testutil provides typed Access request fixtures shared by tests.
package testutil

import (
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

const (
	RequestID         = "AR#01J8ZINTERACTION00000001"
	RequesterEmail    = "ada@example.com"
	AccountID         = "267047063437"
	AccountName       = "Prod"
	PermissionSetName = "JitGuard-Admin"
	PermissionSetARN  = "arn:aws:sso:::permissionSet/ssoins-itest/ps-itest-admin"
	Reason            = "incident response"
)

func MustTime(value string) time.Time {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		panic(err)
	}
	return parsed
}

func StringPtr(value string) *string {
	return &value
}

type SummaryOption func(*api.RequestSummary)

func WithApprovalExpiresAt(t time.Time) SummaryOption {
	return func(item *api.RequestSummary) { item.ApprovalExpiresAt = &t }
}

func WithPromotion(promotion api.RequestPromotion) SummaryOption {
	return func(item *api.RequestSummary) { item.Promotion = &promotion }
}

func WithReasonCode(code string) SummaryOption {
	return func(item *api.RequestSummary) { item.ReasonCode = code }
}

func WithDurationSeconds(seconds int) SummaryOption {
	return func(item *api.RequestSummary) { item.DurationSeconds = seconds }
}

func WithReason(reason string) SummaryOption {
	return func(item *api.RequestSummary) { item.Reason = reason }
}

func WithRequesterEmail(email string) SummaryOption {
	return func(item *api.RequestSummary) { item.RequesterEmail = email }
}

func WithPromotedEmail(email string) SummaryOption {
	return func(item *api.RequestSummary) { item.PromotedEmail = email }
}

func WithAccount(id, name string) SummaryOption {
	return func(item *api.RequestSummary) {
		item.AccountID = id
		item.AccountName = name
	}
}

func WithPermissionSet(arn, name string) SummaryOption {
	return func(item *api.RequestSummary) {
		item.PermissionSetARN = arn
		item.PermissionSetName = name
	}
}

func Summary(id, displayState string, requestedAt time.Time, opts ...SummaryOption) api.RequestSummary {
	item := api.RequestSummary{
		AccessRequestID:   id,
		RequesterEmail:    RequesterEmail,
		PromotedEmail:     RequesterEmail,
		AccountID:         AccountID,
		AccountName:       AccountName,
		PermissionSetARN:  PermissionSetARN,
		PermissionSetName: PermissionSetName,
		RequestedAt:       requestedAt,
		DurationSeconds:   7200,
		Reason:            Reason,
		State:             displayState,
		DisplayState:      api.RequestDisplayState(displayState),
	}
	switch displayState {
	case "approved":
		item.Outcome = "approved"
	case "granted":
		item.State = "approved"
		item.Outcome = "approved"
	case "denied", "rejected", "failed", "expired":
		item.Outcome = displayState
		item.ReasonCode = "reason_" + displayState
	}
	for _, opt := range opts {
		opt(&item)
	}
	return item
}

type PromotionOption func(*api.RequestPromotion)

func WithPromotionExpiresAt(t time.Time) PromotionOption {
	return func(promotion *api.RequestPromotion) { promotion.ExpiresAt = &t }
}

func WithPromotionEndedAt(t time.Time) PromotionOption {
	return func(promotion *api.RequestPromotion) { promotion.EndedAt = &t }
}

func WithPromotionEndReason(code string) PromotionOption {
	return func(promotion *api.RequestPromotion) { promotion.EndReason = code }
}

func WithPromotionDemotionPending(pending bool) PromotionOption {
	return func(promotion *api.RequestPromotion) { promotion.DemotionPending = &pending }
}

func Promotion(promotionID, status string, startedAt time.Time, opts ...PromotionOption) api.RequestPromotion {
	promotion := api.RequestPromotion{
		PromotionID: promotionID,
		Status:      status,
		StartedAt:   startedAt,
	}
	for _, opt := range opts {
		opt(&promotion)
	}
	return promotion
}

type DetailOption func(*api.RequestDetail)

func WithRequesterDisplayName(name string) DetailOption {
	return func(detail *api.RequestDetail) { detail.RequesterDisplayName = name }
}

func WithCause(cause string) DetailOption {
	return func(detail *api.RequestDetail) { detail.Cause = cause }
}

func WithRuleID(id string) DetailOption {
	return func(detail *api.RequestDetail) { detail.RuleID = id }
}

func WithApprovalID(id string) DetailOption {
	return func(detail *api.RequestDetail) { detail.ApprovalID = id }
}

func WithPromotionID(id string) DetailOption {
	return func(detail *api.RequestDetail) { detail.PromotionID = id }
}

func WithUpdatedAt(t time.Time) DetailOption {
	return func(detail *api.RequestDetail) { detail.UpdatedAt = t }
}

func WithResolvedAt(t time.Time) DetailOption {
	return func(detail *api.RequestDetail) { detail.ResolvedAt = &t }
}

func DetailFrom(summary api.RequestSummary, opts ...DetailOption) api.RequestDetail {
	detail := api.RequestDetail{
		RequestSummary: summary,
		UpdatedAt:      summary.RequestedAt,
	}
	for _, opt := range opts {
		opt(&detail)
	}
	return detail
}
