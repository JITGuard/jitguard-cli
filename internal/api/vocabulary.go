package api

// RequestDisplayState is the derived CLI presentation state of an Access request.
type RequestDisplayState string

const (
	// DisplayStateChecking means the request is accepted and awaiting evaluation.
	DisplayStateChecking RequestDisplayState = "checking"
	// DisplayStatePendingApproval means the request is awaiting an approval decision.
	DisplayStatePendingApproval RequestDisplayState = "pending_approval"
	// DisplayStateApproved means the request is approved and awaiting a Promotion.
	DisplayStateApproved RequestDisplayState = "approved"
	// DisplayStateGranted means a Promotion exists for the request.
	DisplayStateGranted RequestDisplayState = "granted"
	// DisplayStateDenied means the request was denied by policy.
	DisplayStateDenied RequestDisplayState = "denied"
	// DisplayStateRejected means the request was rejected before publication.
	DisplayStateRejected RequestDisplayState = "rejected"
	// DisplayStateFailed means the request failed during grant or processing.
	DisplayStateFailed RequestDisplayState = "failed"
	// DisplayStateExpired means the request expired without a decision.
	DisplayStateExpired RequestDisplayState = "expired"
)

// IsTerminal reports whether the display state is a final outcome.
func (s RequestDisplayState) IsTerminal() bool {
	switch s {
	case DisplayStateGranted, DisplayStateDenied, DisplayStateRejected, DisplayStateFailed, DisplayStateExpired:
		return true
	default:
		return false
	}
}

// RequestStatusActive filters for requests with an active Promotion.
const RequestStatusActive = "active"

// RequestOutcomeApproved is the Access request outcome for a granted request.
const RequestOutcomeApproved = "approved"

// ErrorCode is a stable machine-readable problem error code.
type ErrorCode string

const (
	ErrorCodeInvalidGrant          ErrorCode = "invalid_grant"
	ErrorCodeInvalidRequest        ErrorCode = "invalid_request"
	ErrorCodeAccessDenied          ErrorCode = "access_denied"
	ErrorCodeAuthorizationPending  ErrorCode = "authorization_pending"
	ErrorCodeSlowDown              ErrorCode = "slow_down"
	ErrorCodeExpiredToken          ErrorCode = "expired_token"
	ErrorCodeRateLimited           ErrorCode = "rate_limited"
	ErrorCodeNotFound              ErrorCode = "not_found"
	ErrorCodeIdempotencyConflict   ErrorCode = "idempotency_conflict"
	ErrorCodeIdempotencyInProgress ErrorCode = "idempotency_in_progress"
	ErrorCodePublishFailed         ErrorCode = "publish_failed"
	ErrorCodeDurationExceeded      ErrorCode = "duration_exceeded"
	ErrorCodePairNotEligible       ErrorCode = "pair_not_eligible"
	ErrorCodePairAlreadyActive     ErrorCode = "pair_already_active"
	ErrorCodeCLIVersionUnsupported ErrorCode = "cli_version_unsupported"
)
