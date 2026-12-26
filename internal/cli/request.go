package cli

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/JITGuard/jitguard-cli/internal/api"
	"github.com/JITGuard/jitguard-cli/internal/duration"
	"github.com/JITGuard/jitguard-cli/internal/exitcode"
	"github.com/JITGuard/jitguard-cli/internal/requestopts"
	"github.com/JITGuard/jitguard-cli/internal/tui"
)

const (
	maxRequestSubmitAttempts = 4
	defaultSubmitRetryDelay  = time.Second
	maxObserveAttempts       = 4
	observeInterval          = 500 * time.Millisecond
	observeWaitSeconds       = 1
	idempotencyKeyPrefix     = "cli-request-"
)

// WizardRunFunc runs the interactive request wizard; tests inject a deterministic driver.
type WizardRunFunc func(ctx context.Context, options []api.RequestOption, prefill api.CreateRequestInput) (api.CreateRequestInput, error)

// exitStatusError returns a process exit code without printing an extra error line.
type exitStatusError struct {
	code int
}

func (e *exitStatusError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

var reservedCommandNames = map[string]bool{
	"request":   true,
	"status":    true,
	"show":      true,
	"watch":     true,
	"history":   true,
	"extend":    true,
	"end":       true,
	"approvals": true,
	"approve":   true,
	"deny":      true,
	"devices":   true,
	"login":     true,
	"logout":    true,
	"help":      true,
	"version":   true,
}

func requestCommand() *Command {
	return &Command{
		Name:    "request",
		Summary: "Request temporary access to an AWS account",
		Usage: "jitguard request [<account> <permission-set> <hours>] [flags]\n" +
			"       jitguard [<account> <permission-set> <hours>] [flags]",
		Description: "Requests temporary access for an eligible account and permission set.\n" +
			"With all three positionals it submits without a TUI; omitted values are\n" +
			"collected in an interactive wizard when run in a terminal. Accounts resolve\n" +
			"by exact ID, case-insensitive exact name or unique prefix; durations accept\n" +
			"2, 2h, 90m or 1.5 and are validated against the pair's maximum.",
		Flags: registerRequestFlags,
		Run:   runRequest,
	}
}

func registerRequestFlags(fs *flag.FlagSet) {
	fs.String("reason", "", "optional reason for the request")
}

func defaultWizardRunner(d Deps) WizardRunFunc {
	return func(ctx context.Context, options []api.RequestOption, prefill api.CreateRequestInput) (api.CreateRequestInput, error) {
		model := tui.New(options, prefill)
		program := tea.NewProgram(model,
			tea.WithInput(d.Stdin),
			tea.WithOutput(d.Stdout),
			tea.WithContext(ctx),
			tea.WithAltScreen(),
		)
		final, err := program.Run()
		if err != nil {
			if ctx.Err() != nil {
				return api.CreateRequestInput{}, ctx.Err()
			}
			return api.CreateRequestInput{}, err
		}
		if finalModel, ok := final.(*tui.Model); ok {
			model = finalModel
		}
		if model.Cancelled() {
			return api.CreateRequestInput{}, context.Canceled
		}
		if selection, ok := model.Done(); ok {
			return selection, nil
		}
		return api.CreateRequestInput{}, errors.New("request wizard ended without submitting")
	}
}

func runRequest(ctx context.Context, inv *Invocation) error {
	args := inv.Args
	if len(args) > 3 {
		return &UsageError{Message: "request accepts at most three positional arguments: <account> <permission-set> <hours>"}
	}
	if len(args) < 3 {
		if !inv.App.deps.IsTTY || inv.Output.IsJSON() {
			return &UsageError{Message: "incomplete request: specify <account> <permission-set> <hours>, or run in a terminal to use the wizard"}
		}
	}
	if inv.ReasonSet && len([]rune(inv.Reason)) > 500 {
		return &UsageError{Message: "reason must be 500 characters or fewer"}
	}

	var durationSeconds int
	if len(args) == 3 {
		parsed, err := duration.Parse(args[2])
		if err != nil {
			return &UsageError{Message: err.Error()}
		}
		durationSeconds = parsed
	}

	store, err := inv.App.OpenStore(inv.Output)
	if err != nil {
		return err
	}
	client, err := inv.AuthenticatedClient(store)
	if err != nil {
		return err
	}
	optionsResponse, err := client.RequestOptions(ctx)
	if err != nil {
		return fmt.Errorf("could not load request options: %w", err)
	}
	options := optionsResponse.Options
	resolver := newRequestResolver(options, client)

	if len(options) == 0 && len(args) < 3 {
		return errors.New("there are no eligible account and permission-set pairs to request")
	}

	prefill := api.CreateRequestInput{}
	if inv.ReasonSet {
		prefill.Reason = inv.Reason
	}

	var account requestopts.Account
	if len(args) >= 1 {
		account, err = resolver.ResolveAccount(ctx, args[0])
		if err != nil {
			return err
		}
		prefill.AccountID = account.ID
	}
	var option api.RequestOption
	if len(args) >= 2 {
		option, err = resolver.ResolvePermissionSet(ctx, account, args[1])
		if err != nil {
			return err
		}
		prefill.PermissionSetARN = option.PermissionSetARN
	}
	if len(args) == 3 {
		if err := validateDurationForPair(durationSeconds, option.MaxDurationSeconds); err != nil {
			return err
		}
		input := api.CreateRequestInput{
			AccountID:        option.AccountID,
			PermissionSetARN: option.PermissionSetARN,
			DurationSeconds:  durationSeconds,
			Reason:           inv.Reason,
		}
		return submitRequest(ctx, inv, client, option, input)
	}

	if len(args) == 1 && len(requestopts.PermissionSets(options, account.ID)) == 0 {
		return fmt.Errorf("account %q (%s) has no eligible permission sets to request", account.Name, account.ID)
	}

	selection, err := inv.App.deps.RunWizard(ctx, options, prefill)
	if err != nil {
		return err
	}
	selected, ok := findRequestOption(options, selection.AccountID, selection.PermissionSetARN)
	if !ok {
		return errors.New("the selected account and permission set are no longer available; run `jitguard request` again")
	}
	if selection.DurationSeconds < 1 {
		return &UsageError{Message: "duration must be greater than zero"}
	}
	if err := validateDurationForPair(selection.DurationSeconds, selected.MaxDurationSeconds); err != nil {
		return err
	}
	if selected.ReasonRequired && strings.TrimSpace(selection.Reason) == "" {
		return &UsageError{Message: "a reason is required for this request"}
	}
	return submitRequest(ctx, inv, client, selected, selection)
}

func findRequestOption(options []api.RequestOption, accountID, permissionSetARN string) (api.RequestOption, bool) {
	for _, option := range options {
		if option.AccountID == accountID && option.PermissionSetARN == permissionSetARN {
			return option, true
		}
	}
	return api.RequestOption{}, false
}

func randomIdempotencyKey() (string, error) {
	random := make([]byte, 16)
	if _, err := cryptorand.Read(random); err != nil {
		return "", err
	}
	return idempotencyKeyPrefix + hex.EncodeToString(random), nil
}

func submitRequest(ctx context.Context, inv *Invocation, client *api.Client, option api.RequestOption, input api.CreateRequestInput) error {
	input.Reason = strings.TrimSpace(input.Reason)
	if len([]rune(input.Reason)) > 500 {
		return &UsageError{Message: "reason must be 500 characters or fewer"}
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return fmt.Errorf("encode request body: %w", err)
	}
	idempotencyKey, err := inv.App.deps.GenerateIdempotencyKey()
	if err != nil {
		return fmt.Errorf("generate idempotency key: %w", err)
	}
	accepted, err := submitAcceptedRequest(ctx, inv, client, option, payload, idempotencyKey)
	if err != nil {
		return err
	}
	detail, observeErr := observeRequest(ctx, inv, client, accepted.AccessRequestID)
	if observeErr != nil {
		detail = nil
	}
	return renderRequestOutcome(inv, option, input, accepted, detail)
}

func submitAcceptedRequest(ctx context.Context, inv *Invocation, client *api.Client, option api.RequestOption, payload []byte, idempotencyKey string) (api.CreateRequestResponse, error) {
	for attempt := 1; ; attempt++ {
		response, submitErr := client.SubmitRequest(ctx, idempotencyKey, payload)
		if submitErr == nil {
			return *response, nil
		}
		if ctx.Err() != nil {
			return api.CreateRequestResponse{}, ctx.Err()
		}
		var upgradeErr *api.VersionUnsupportedError
		if errors.As(submitErr, &upgradeErr) {
			return api.CreateRequestResponse{}, submitErr
		}
		var apiErr *api.APIError
		if errors.As(submitErr, &apiErr) {
			if mapped := mapSubmitAPIError(apiErr, option); mapped != nil {
				return api.CreateRequestResponse{}, mapped
			}
			if isRetryableSubmitError(apiErr) {
				if attempt >= maxRequestSubmitAttempts {
					return api.CreateRequestResponse{}, exhaustedSubmitError(apiErr, attempt)
				}
				if err := inv.App.deps.Sleep(ctx, retryDelayFor(apiErr)); err != nil {
					return api.CreateRequestResponse{}, err
				}
				continue
			}
			return api.CreateRequestResponse{}, apiErr
		}
		var networkErr *api.NetworkError
		if errors.As(submitErr, &networkErr) {
			if attempt >= maxRequestSubmitAttempts {
				return api.CreateRequestResponse{}, fmt.Errorf("could not submit the access request after %d attempts: %w", attempt, networkErr)
			}
			if err := inv.App.deps.Sleep(ctx, defaultSubmitRetryDelay); err != nil {
				return api.CreateRequestResponse{}, err
			}
			continue
		}
		if errors.Is(submitErr, context.Canceled) || errors.Is(submitErr, context.DeadlineExceeded) {
			return api.CreateRequestResponse{}, submitErr
		}
		return api.CreateRequestResponse{}, submitErr
	}
}

func mapSubmitAPIError(apiErr *api.APIError, option api.RequestOption) error {
	identity := identityFromOption(option)
	switch apiErr.ErrorCode() {
	case api.ErrorCodeIdempotencyConflict:
		return errors.New("internal error (client bug, idempotency_conflict): the Idempotency-Key was already used with a different request body; no request was submitted")
	case api.ErrorCodeDurationExceeded:
		if apiErr.Problem.MaxDurationSeconds > 0 {
			return fmt.Errorf("duration exceeds the maximum of %s: %s",
				duration.Format(apiErr.Problem.MaxDurationSeconds), apiErr.DetailText())
		}
		return fmt.Errorf("duration exceeds the maximum: %s", apiErr.DetailText())
	case api.ErrorCodePairNotEligible:
		return fmt.Errorf("account %q and permission set %q are not eligible to request: %s",
			identity.AccountName, identity.PermissionSetName, apiErr.DetailText())
	case api.ErrorCodePairAlreadyActive:
		return fmt.Errorf("account %q and permission set %q are already active: %s",
			identity.AccountName, identity.PermissionSetName, apiErr.DetailText())
	case api.ErrorCodeInvalidRequest:
		return fmt.Errorf("invalid request: %s", apiErr.DetailText())
	default:
		return nil
	}
}

func isRetryableSubmitError(apiErr *api.APIError) bool {
	if apiErr.ErrorCode() == api.ErrorCodeIdempotencyInProgress {
		return true
	}
	switch apiErr.StatusCode {
	case http.StatusTooManyRequests, http.StatusRequestTimeout, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func retryDelayFor(apiErr *api.APIError) time.Duration {
	if apiErr.RetryAfter > 0 {
		return apiErr.RetryAfter
	}
	return defaultSubmitRetryDelay
}

func exhaustedSubmitError(apiErr *api.APIError, attempts int) error {
	switch {
	case apiErr.StatusCode == http.StatusTooManyRequests:
		return fmt.Errorf("JITGuard is rate limiting requests; try again shortly after %d attempts: %s", attempts, apiErr.DetailText())
	case apiErr.ErrorCode() == api.ErrorCodeIdempotencyInProgress:
		return fmt.Errorf("the access request is still being processed after %d attempts; retry shortly: %s", attempts, apiErr.DetailText())
	default:
		return fmt.Errorf("could not submit the access request after %d attempts: %s", attempts, apiErr.DetailText())
	}
}

func observeRequest(ctx context.Context, inv *Invocation, client *api.Client, accessRequestID string) (*api.RequestDetail, error) {
	for attempt := 1; attempt <= maxObserveAttempts; attempt++ {
		detail, err := client.GetRequest(ctx, accessRequestID, observeWaitSeconds)
		if err == nil {
			if requestDisplayState(detail).IsTerminal() || attempt == maxObserveAttempts {
				return detail, nil
			}
			continue
		}
		if !shouldRetryObservation(err) || attempt == maxObserveAttempts {
			return nil, err
		}
		delay := observeInterval
		var apiErr *api.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusTooManyRequests && apiErr.RetryAfter > delay {
			delay = apiErr.RetryAfter
		}
		if sleepErr := inv.App.deps.Sleep(ctx, delay); sleepErr != nil {
			return nil, sleepErr
		}
	}
	return nil, errors.New("no access request state was returned")
}

func shouldRetryObservation(err error) bool {
	if errors.Is(err, api.ErrSessionExpired) || errors.Is(err, api.ErrNotLoggedIn) {
		return false
	}
	var upgradeErr *api.VersionUnsupportedError
	if errors.As(err, &upgradeErr) {
		return false
	}
	var apiErr *api.APIError
	if errors.As(err, &apiErr) {
		if apiErr.StatusCode == http.StatusNotFound ||
			apiErr.StatusCode == http.StatusTooManyRequests ||
			apiErr.StatusCode == http.StatusRequestTimeout {
			return true
		}
		return apiErr.StatusCode >= 500
	}
	var networkErr *api.NetworkError
	return errors.As(err, &networkErr)
}

func requestDisplayState(detail *api.RequestDetail) api.RequestDisplayState {
	if detail == nil {
		return ""
	}
	if state := api.RequestDisplayState(strings.TrimSpace(string(detail.DisplayState))); state != "" {
		return state
	}
	return api.RequestDisplayState(strings.TrimSpace(detail.State))
}

// RequestOutcome is the JSON document written for a submitted access request.
type RequestOutcome struct {
	AccessRequestID   string                  `json:"accessRequestId"`
	State             string                  `json:"state"`
	DisplayState      api.RequestDisplayState `json:"displayState"`
	Outcome           string                  `json:"outcome,omitempty"`
	ReasonCode        string                  `json:"reasonCode,omitempty"`
	Pending           bool                    `json:"pending"`
	AccountID         string                  `json:"accountId"`
	AccountName       string                  `json:"accountName"`
	PermissionSetARN  string                  `json:"permissionSetArn"`
	PermissionSetName string                  `json:"permissionSetName"`
	DurationSeconds   int                     `json:"durationSeconds"`
	Reason            string                  `json:"reason,omitempty"`
	Promotion         *api.RequestPromotion   `json:"promotion"`
	Guidance          string                  `json:"guidance,omitempty"`
	StatusCommand     string                  `json:"statusCommand,omitempty"`
	WatchCommand      string                  `json:"watchCommand,omitempty"`
}

func buildRequestOutcome(option api.RequestOption, input api.CreateRequestInput, accepted api.CreateRequestResponse, detail *api.RequestDetail) RequestOutcome {
	identity := identityFromDetail(detail).withFallback(identityFromOption(option))
	displayState := requestDisplayState(detail)
	if displayState == "" {
		displayState = api.DisplayStateChecking
	}
	state := accepted.State
	durationSeconds := input.DurationSeconds
	reason := input.Reason
	accessRequestID := accepted.AccessRequestID
	var outcome, reasonCode string
	var promotion *api.RequestPromotion
	if detail != nil {
		if detail.State != "" {
			state = detail.State
		}
		if detail.DurationSeconds > 0 {
			durationSeconds = detail.DurationSeconds
		}
		if detail.Reason != "" {
			reason = detail.Reason
		}
		if detail.AccessRequestID != "" {
			accessRequestID = detail.AccessRequestID
		}
		outcome = detail.Outcome
		reasonCode = detail.ReasonCode
		promotion = detail.Promotion
	}
	if outcome == "" && displayState.IsTerminal() {
		if displayState == api.DisplayStateGranted {
			outcome = api.RequestOutcomeApproved
		} else {
			outcome = string(displayState)
		}
	}
	pending := !displayState.IsTerminal()
	return RequestOutcome{
		AccessRequestID:   accessRequestID,
		State:             state,
		DisplayState:      displayState,
		Outcome:           outcome,
		ReasonCode:        reasonCode,
		Pending:           pending,
		AccountID:         identity.AccountID,
		AccountName:       identity.AccountName,
		PermissionSetARN:  identity.PermissionSetARN,
		PermissionSetName: identity.PermissionSetName,
		DurationSeconds:   durationSeconds,
		Reason:            reason,
		Promotion:         promotion,
	}
}

func renderRequestOutcome(inv *Invocation, option api.RequestOption, input api.CreateRequestInput, accepted api.CreateRequestResponse, detail *api.RequestDetail) error {
	outcome := buildRequestOutcome(option, input, accepted, detail)
	var exitCode int
	if outcome.Pending {
		outcome.Guidance = fmt.Sprintf("Access request %s is still pending. Run `jitguard status` or `jitguard watch %s` to follow the decision.", outcome.AccessRequestID, outcome.AccessRequestID)
		outcome.StatusCommand = "jitguard status"
		outcome.WatchCommand = "jitguard watch " + outcome.AccessRequestID
		exitCode = exitcode.Pending
	} else if outcome.DisplayState != api.DisplayStateGranted {
		exitCode = exitcode.Error
	}

	if inv.Output.IsJSON() {
		if err := inv.Output.WriteJSON(outcome); err != nil {
			return err
		}
		if exitCode != 0 {
			return &exitStatusError{code: exitCode}
		}
		return nil
	}

	switch outcome.DisplayState {
	case api.DisplayStateGranted:
		inv.Output.Human("Access request %s was granted.\n", outcome.AccessRequestID)
		inv.Output.Human("Account: %s (%s)\n", outcome.AccountName, outcome.AccountID)
		inv.Output.Human("Permission set: %s\n", outcome.PermissionSetName)
		if outcome.Promotion != nil {
			if outcome.Promotion.ExpiresAt != nil {
				inv.Output.Human("Promotion %s is %s; expires %s.\n", outcome.Promotion.PromotionID, outcome.Promotion.Status, outcome.Promotion.ExpiresAt.UTC().Format(time.RFC3339))
			} else {
				inv.Output.Human("Promotion %s is %s.\n", outcome.Promotion.PromotionID, outcome.Promotion.Status)
			}
		}
	case api.DisplayStateDenied, api.DisplayStateRejected, api.DisplayStateFailed, api.DisplayStateExpired:
		inv.Output.Human("Access request %s was %s.\n", outcome.AccessRequestID, outcome.DisplayState)
		if outcome.ReasonCode != "" {
			inv.Output.Human("Reason code: %s\n", outcome.ReasonCode)
		} else if detail != nil && detail.Cause != "" {
			inv.Output.Human("Reason: %s\n", detail.Cause)
		}
	default:
		inv.Output.Human("Access request %s is pending (state: %s).\n", outcome.AccessRequestID, outcome.DisplayState)
		inv.Output.Human("Account: %s (%s)\n", outcome.AccountName, outcome.AccountID)
		inv.Output.Human("Permission set: %s\n", outcome.PermissionSetName)
		inv.Output.Human("Check progress with: jitguard status\n")
		inv.Output.Human("Wait for the decision with: jitguard watch %s\n", outcome.AccessRequestID)
	}
	if exitCode != 0 {
		return &exitStatusError{code: exitCode}
	}
	return nil
}
