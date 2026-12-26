package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

// generateIdempotencyKey mints one fresh key for a logical mutating action.
func generateIdempotencyKey() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate idempotency key: %w", err)
	}
	return "jitguard-" + hex.EncodeToString(raw[:]), nil
}

func extendCommand() *Command {
	return &Command{
		Name:    "extend",
		Summary: "Extend an active Promotion",
		Usage:   "jitguard extend [flags] [promotionId] [duration]",
		Description: "Requests an extension of an active Promotion you own by an\n" +
			"additional duration (for example 2, 2h, 90m or 1.5 hours).\n" +
			"With no promotionId, picks one of your active Promotions interactively.\n" +
			"The engine applies the extension asynchronously.",
		Run: runExtend,
	}
}

func endCommand() *Command {
	return &Command{
		Name:    "end",
		Summary: "End an active Promotion early",
		Usage:   "jitguard end [flags] [promotionId]",
		Description: "Requests early termination of an active Promotion you own.\n" +
			"With no promotionId, picks one of your active Promotions interactively.\n" +
			"The engine ends the Promotion asynchronously.",
		Run: runEnd,
	}
}

func isInteractive(inv *Invocation) bool {
	return inv.App.deps.IsTTY(inv.App.deps.Stdin)
}

func authenticatedClient(inv *Invocation) (*api.Client, error) {
	store, err := inv.App.OpenStore(inv.Output)
	if err != nil {
		return nil, fmt.Errorf("open credential store: %w", err)
	}
	return inv.AuthenticatedClient(store)
}

func runExtend(ctx context.Context, inv *Invocation) error {
	if len(inv.Args) > 2 {
		return &UsageError{Message: "extend accepts at most a promotionId and a duration"}
	}
	var promotionID, durationText string
	switch len(inv.Args) {
	case 2:
		promotionID = strings.TrimSpace(inv.Args[0])
		durationText = strings.TrimSpace(inv.Args[1])
		if promotionID == "" || durationText == "" {
			return &UsageError{Message: "promotionId and duration must not be empty"}
		}
	case 1:
		arg := strings.TrimSpace(inv.Args[0])
		if arg == "" {
			return &UsageError{Message: "promotionId must not be empty"}
		}
		if _, err := parseDurationSeconds(arg); err == nil {
			durationText = arg
		} else {
			promotionID = arg
		}
	}
	interactive := isInteractive(inv)
	switch {
	case promotionID == "" && durationText == "" && !interactive:
		return &UsageError{Message: "promotionId and duration are required when stdin is not a terminal; run `jitguard extend <promotionId> <duration>`"}
	case promotionID == "" && durationText != "" && !interactive:
		return &UsageError{Message: "promotionId is required when stdin is not a terminal; run `jitguard extend <promotionId> <duration>`"}
	case promotionID != "" && durationText == "" && !interactive:
		return &UsageError{Message: "duration is required when stdin is not a terminal; run `jitguard extend <promotionId> <duration>`"}
	}
	var extraSeconds int
	if durationText != "" {
		seconds, err := parseDurationSeconds(durationText)
		if err != nil {
			return &UsageError{Message: err.Error()}
		}
		extraSeconds = seconds
	}
	client, err := authenticatedClient(inv)
	if err != nil {
		return err
	}
	if promotionID == "" {
		picked, pickErr := pickActivePromotion(ctx, inv, client, "extend")
		if pickErr != nil {
			return pickErr
		}
		promotionID = picked.PromotionID
	}
	if durationText == "" {
		seconds, promptErr := promptAdditionalDuration(ctx, inv)
		if promptErr != nil {
			return promptErr
		}
		extraSeconds = seconds
	}
	var accepted *api.ActionAcceptedResponse
	err = runIdempotentAction(ctx, inv, func(key string) error {
		var callErr error
		accepted, callErr = client.ExtendPromotion(ctx, promotionID, extraSeconds, key)
		return callErr
	})
	if err != nil {
		return wrapPromotionError("extend", promotionID, extraSeconds, err)
	}
	return renderExtendAccepted(inv.Output, promotionID, extraSeconds, accepted)
}

func runEnd(ctx context.Context, inv *Invocation) error {
	if len(inv.Args) > 1 {
		return &UsageError{Message: "end accepts at most a promotionId"}
	}
	promotionID := ""
	if len(inv.Args) == 1 {
		promotionID = strings.TrimSpace(inv.Args[0])
		if promotionID == "" {
			return &UsageError{Message: "promotionId must not be empty"}
		}
	}
	if promotionID == "" && !isInteractive(inv) {
		return &UsageError{Message: "promotionId is required when stdin is not a terminal; run `jitguard end <promotionId>`"}
	}
	client, err := authenticatedClient(inv)
	if err != nil {
		return err
	}
	if promotionID == "" {
		picked, pickErr := pickActivePromotion(ctx, inv, client, "end")
		if pickErr != nil {
			return pickErr
		}
		promotionID = picked.PromotionID
	}
	var accepted *api.ActionAcceptedResponse
	err = runIdempotentAction(ctx, inv, func(key string) error {
		var callErr error
		accepted, callErr = client.EndPromotion(ctx, promotionID, key)
		return callErr
	})
	if err != nil {
		return wrapPromotionError("end", promotionID, 0, err)
	}
	return renderEndAccepted(inv.Output, promotionID, accepted)
}

func renderEndAccepted(out *Output, promotionID string, accepted *api.ActionAcceptedResponse) error {
	next := fmt.Sprintf("The engine will end the Promotion asynchronously; check `jitguard status` or `jitguard show %s`.", promotionID)
	if out.IsJSON() {
		return out.Event("promotion_end_requested", map[string]any{
			"promotionId": promotionID,
			"state":       accepted.State,
			"next":        next,
		})
	}
	out.Human("End requested for Promotion %s: accepted.\n%s\n", promotionID, next)
	return nil
}

func renderExtendAccepted(out *Output, promotionID string, extraSeconds int, accepted *api.ActionAcceptedResponse) error {
	next := fmt.Sprintf("The engine will apply the extension asynchronously; check `jitguard status` or `jitguard show %s`.", promotionID)
	if out.IsJSON() {
		return out.Event("promotion_extend_requested", map[string]any{
			"promotionId":          promotionID,
			"extraDurationSeconds": extraSeconds,
			"state":                accepted.State,
			"next":                 next,
		})
	}
	out.Human("Extension requested for Promotion %s: +%s (%d seconds) accepted.\n%s\n",
		promotionID, formatDurationSeconds(extraSeconds), extraSeconds, next)
	return nil
}

func wrapPromotionError(action, promotionID string, extraSeconds int, err error) error {
	var upgradeErr *api.VersionUnsupportedError
	if errors.As(err, &upgradeErr) {
		return err
	}
	var apiErr *api.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode() {
		case "promotion_not_found":
			return fmt.Errorf("cannot %s Promotion %s: %s", action, promotionID, apiErr.Error())
		case "not_owner":
			return fmt.Errorf("cannot %s Promotion %s: %s", action, promotionID, apiErr.Error())
		case "promotion_not_active":
			return fmt.Errorf("cannot %s Promotion %s: %s", action, promotionID, apiErr.Error())
		case "duration_exceeded":
			detail := apiErr.DetailText()
			if apiErr.Problem.MaxExtraDurationSeconds > 0 || apiErr.Problem.MaxDurationSeconds > 0 {
				parts := make([]string, 0, 2)
				if apiErr.Problem.MaxExtraDurationSeconds > 0 {
					extra := apiErr.Problem.MaxExtraDurationSeconds
					parts = append(parts, fmt.Sprintf("maximum extra duration is %s (%d seconds)", formatDurationSeconds(extra), extra))
				}
				if apiErr.Problem.MaxDurationSeconds > 0 {
					total := apiErr.Problem.MaxDurationSeconds
					parts = append(parts, fmt.Sprintf("maximum total duration is %s (%d seconds)", formatDurationSeconds(total), total))
				}
				detail = detail + " " + strings.Join(parts, "; ") + "."
			}
			return fmt.Errorf("cannot %s Promotion %s by %s (%d seconds): %s", action, promotionID, formatDurationSeconds(extraSeconds), extraSeconds, detail)
		case "idempotency_conflict":
			return fmt.Errorf("cannot %s Promotion %s: idempotency key conflict: %s Rerun the command to mint a fresh key.", action, promotionID, apiErr.Error())
		}
		if apiErr.StatusCode >= 400 {
			return fmt.Errorf("cannot %s Promotion %s: %w", action, promotionID, err)
		}
	}
	if errors.Is(err, api.ErrNotLoggedIn) || errors.Is(err, api.ErrSessionExpired) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("cannot %s Promotion %s: %w", action, promotionID, err)
}

const (
	maxActionAttempts    = 4
	actionRetryBaseDelay = time.Second
	maxActionRetryDelay  = 30 * time.Second
)

// runIdempotentAction mints one fresh Idempotency-Key per logical action and
// retries timeouts, 503 publish failures and in-progress conflicts with that
// same key and identical request body. The action closure rebuilds the
// deterministic body on each attempt.
func runIdempotentAction(ctx context.Context, inv *Invocation, action func(key string) error) error {
	key, err := inv.App.deps.NewIdempotencyKey()
	if err != nil {
		return err
	}
	if strings.TrimSpace(key) == "" || len(key) > 256 {
		return errors.New("generated idempotency key is invalid")
	}
	var lastErr error
	for attempt := 1; attempt <= maxActionAttempts; attempt++ {
		lastErr = action(key)
		if lastErr == nil {
			return nil
		}
		wait, retry := actionRetryDelay(lastErr, attempt)
		if !retry {
			return lastErr
		}
		if attempt == maxActionAttempts {
			return fmt.Errorf("after %d attempts: %w", maxActionAttempts, lastErr)
		}
		if sleepErr := inv.App.deps.Sleep(ctx, wait); sleepErr != nil {
			return sleepErr
		}
	}
	return lastErr
}

func actionRetryDelay(err error, attempt int) (time.Duration, bool) {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return 0, false
	}
	var upgradeErr *api.VersionUnsupportedError
	if errors.As(err, &upgradeErr) {
		return 0, false
	}
	backoff := actionRetryBaseDelay << (attempt - 1)
	if backoff > maxActionRetryDelay {
		backoff = maxActionRetryDelay
	}
	var networkErr *api.NetworkError
	if errors.As(err, &networkErr) {
		return backoff, true
	}
	var apiErr *api.APIError
	if errors.As(err, &apiErr) {
		switch {
		case apiErr.StatusCode == http.StatusServiceUnavailable:
			if apiErr.RetryAfter > 0 {
				return apiErr.RetryAfter, true
			}
			return backoff, true
		case apiErr.StatusCode == http.StatusConflict && apiErr.ErrorCode() == "idempotency_in_progress":
			if apiErr.RetryAfter > 0 {
				return apiErr.RetryAfter, true
			}
			return backoff, true
		}
	}
	return 0, false
}

// parseDurationSeconds accepts hours as a bare number (2, 1.5) or a Go-style
// duration suffix/combination (2h, 90m, 45s, 1h30m), returning whole seconds.
func parseDurationSeconds(raw string) (int, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return 0, errors.New("duration is empty")
	}
	var seconds *big.Rat
	if isPlainDecimal(value) {
		rat, ok := new(big.Rat).SetString(value)
		if !ok {
			return 0, fmt.Errorf("invalid duration %q", raw)
		}
		seconds = rat.Mul(rat, big.NewRat(int64(time.Hour/time.Second), 1))
	} else {
		parsed, err := time.ParseDuration(value)
		if err != nil {
			return 0, fmt.Errorf("invalid duration %q: use hours (2, 1.5) or a suffix such as 2h, 90m, 45s", raw)
		}
		seconds = new(big.Rat).SetInt64(int64(parsed / time.Second))
		if parsed%time.Second != 0 {
			return 0, fmt.Errorf("invalid duration %q: must be a whole number of seconds", raw)
		}
	}
	if seconds.Sign() <= 0 {
		return 0, fmt.Errorf("invalid duration %q: must be greater than zero", raw)
	}
	if !seconds.IsInt() {
		return 0, fmt.Errorf("invalid duration %q: must be a whole number of seconds", raw)
	}
	whole := seconds.Num()
	if !whole.IsInt64() || whole.Int64() > math.MaxInt32 {
		return 0, fmt.Errorf("invalid duration %q: is too large", raw)
	}
	return int(whole.Int64()), nil
}

func isPlainDecimal(value string) bool {
	if value == "" {
		return false
	}
	dot := false
	digits := 0
	for _, char := range value {
		switch {
		case char >= '0' && char <= '9':
			digits++
		case char == '.':
			if dot {
				return false
			}
			dot = true
		default:
			return false
		}
	}
	return digits > 0
}

func formatDurationSeconds(seconds int) string {
	if seconds <= 0 {
		return "0s"
	}
	hours := seconds / 3600
	minutes := (seconds % 3600) / 60
	remaining := seconds % 60
	parts := make([]string, 0, 3)
	if hours > 0 {
		parts = append(parts, fmt.Sprintf("%dh", hours))
	}
	if minutes > 0 {
		parts = append(parts, fmt.Sprintf("%dm", minutes))
	}
	if remaining > 0 {
		parts = append(parts, fmt.Sprintf("%ds", remaining))
	}
	return strings.Join(parts, "")
}
