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
	"github.com/JITGuard/jitguard-cli/internal/tui"
)

const (
	maxRequestSubmitAttempts = 4
	defaultSubmitRetryDelay  = time.Second
	maxObserveAttempts       = 4
	observeInterval          = 500 * time.Millisecond
)

// WizardRunFunc runs the interactive request wizard; tests inject a deterministic driver.
type WizardRunFunc func(ctx context.Context, options []api.RequestOption, prefill tui.Prefill) (tui.Selection, error)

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
		Flags: func(fs *flag.FlagSet) {
			fs.String("reason", "", "optional reason for the request")
		},
		Run: runRequest,
	}
}

type parsedRequestArgs struct {
	Positionals []string
	Reason      string
	ReasonSet   bool
	Help        bool
}

func parseRequestArgs(args []string, globals *GlobalOptions) (parsedRequestArgs, error) {
	var parsed parsedRequestArgs
	flagsDone := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if flagsDone || arg == "-" || !strings.HasPrefix(arg, "-") || looksLikeNegativeNumber(arg) {
			parsed.Positionals = append(parsed.Positionals, arg)
			continue
		}
		if arg == "--" {
			flagsDone = true
			continue
		}
		nameValue := strings.TrimLeft(arg, "-")
		name, value, hasValue := strings.Cut(nameValue, "=")
		switch name {
		case "h", "help":
			parsed.Help = true
		case "json":
			if hasValue {
				boolean, err := parseBoolFlag(value)
				if err != nil {
					return parsed, fmt.Errorf("invalid boolean value %q for -json", value)
				}
				globals.JSON = boolean
			} else {
				globals.JSON = true
			}
		case "endpoint":
			if !hasValue {
				if i+1 >= len(args) {
					return parsed, fmt.Errorf("flag needs an argument: -%s", name)
				}
				i++
				value = args[i]
			}
			globals.Endpoint = value
		case "reason":
			if !hasValue {
				if i+1 >= len(args) {
					return parsed, fmt.Errorf("flag needs an argument: -%s", name)
				}
				i++
				value = args[i]
			}
			parsed.Reason = value
			parsed.ReasonSet = true
		default:
			return parsed, fmt.Errorf("flag provided but not defined: -%s", name)
		}
	}
	if parsed.Help {
		globals.Help = true
	}
	return parsed, nil
}

func looksLikeNegativeNumber(arg string) bool {
	if len(arg) < 2 || arg[0] != '-' {
		return false
	}
	c := arg[1]
	return (c >= '0' && c <= '9') || (c == '.' && len(arg) > 2 && arg[2] >= '0' && arg[2] <= '9')
}

func parseBoolFlag(value string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "t", "true":
		return true, nil
	case "0", "f", "false":
		return false, nil
	default:
		return false, fmt.Errorf("invalid boolean value %q", value)
	}
}

func defaultWizardRunner(d Deps) WizardRunFunc {
	return func(ctx context.Context, options []api.RequestOption, prefill tui.Prefill) (tui.Selection, error) {
		tuiOptions := make([]tui.Option, 0, len(options))
		for _, option := range options {
			tuiOptions = append(tuiOptions, tui.Option{
				AccountID:          option.AccountID,
				AccountName:        option.AccountName,
				PermissionSetARN:   option.PermissionSetARN,
				PermissionSetName:  option.PermissionSetName,
				MaxDurationSeconds: option.MaxDurationSeconds,
				ReasonRequired:     option.ReasonRequired,
			})
		}
		model := tui.New(tuiOptions, prefill)
		program := tea.NewProgram(model,
			tea.WithInput(d.Stdin),
			tea.WithOutput(d.Stdout),
			tea.WithContext(ctx),
			tea.WithAltScreen(),
		)
		final, err := program.Run()
		if err != nil {
			if ctx.Err() != nil {
				return tui.Selection{}, ctx.Err()
			}
			return tui.Selection{}, err
		}
		if finalModel, ok := final.(*tui.Model); ok {
			model = finalModel
		}
		if model.Cancelled() {
			return tui.Selection{}, context.Canceled
		}
		if selection, ok := model.Done(); ok {
			return selection, nil
		}
		return tui.Selection{}, errors.New("request wizard ended without submitting")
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

	var prefill tui.Prefill
	if inv.ReasonSet {
		prefill.Reason = inv.Reason
	}

	var account accountChoice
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
		return submitRequest(ctx, inv, client, option, durationSeconds, inv.Reason)
	}

	if len(args) == 1 {
		hasOption := false
		for _, candidate := range options {
			if candidate.AccountID == account.ID {
				hasOption = true
				break
			}
		}
		if !hasOption {
			return fmt.Errorf("account %q (%s) has no eligible permission sets to request", account.Name, account.ID)
		}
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
	return submitRequest(ctx, inv, client, selected, selection.DurationSeconds, selection.Reason)
}

func findRequestOption(options []api.RequestOption, accountID, permissionSetARN string) (api.RequestOption, bool) {
	for _, option := range options {
		if option.AccountID == accountID && option.PermissionSetARN == permissionSetARN {
			return option, true
		}
	}
	return api.RequestOption{}, false
}

func newIdempotencyKey() (string, error) {
	random := make([]byte, 16)
	if _, err := cryptorand.Read(random); err != nil {
		return "", fmt.Errorf("generate idempotency key: %w", err)
	}
	return "cli-request-" + hex.EncodeToString(random), nil
}

func submitRequest(ctx context.Context, inv *Invocation, client *api.Client, option api.RequestOption, durationSeconds int, reason string) error {
	reason = strings.TrimSpace(reason)
	if len([]rune(reason)) > 500 {
		return &UsageError{Message: "reason must be 500 characters or fewer"}
	}
	input := api.CreateRequestInput{
		AccountID:        option.AccountID,
		PermissionSetARN: option.PermissionSetARN,
		DurationSeconds:  durationSeconds,
		Reason:           reason,
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return fmt.Errorf("encode request body: %w", err)
	}
	idempotencyKey, err := newIdempotencyKey()
	if err != nil {
		return err
	}

	var accepted *api.CreateRequestResponse
	for attempt := 1; attempt <= maxRequestSubmitAttempts; attempt++ {
		response, submitErr := client.SubmitRequest(ctx, idempotencyKey, payload)
		if submitErr == nil {
			accepted = response
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var upgradeErr *api.VersionUnsupportedError
		if errors.As(submitErr, &upgradeErr) {
			return submitErr
		}
		var apiErr *api.APIError
		if errors.As(submitErr, &apiErr) {
			mapped := mapSubmitAPIError(apiErr, option)
			if mapped != nil {
				return mapped
			}
			if isRetryableSubmitError(apiErr) && attempt < maxRequestSubmitAttempts {
				if err := inv.App.deps.Sleep(ctx, retryDelayFor(apiErr)); err != nil {
					return err
				}
				continue
			}
			if attempt >= maxRequestSubmitAttempts && isRetryableSubmitError(apiErr) {
				return exhaustedSubmitError(apiErr, attempt)
			}
			return apiErr
		}
		var networkErr *api.NetworkError
		if errors.As(submitErr, &networkErr) {
			if attempt < maxRequestSubmitAttempts {
				if err := inv.App.deps.Sleep(ctx, defaultSubmitRetryDelay); err != nil {
					return err
				}
				continue
			}
			return fmt.Errorf("could not submit the access request after %d attempts: %w", attempt, networkErr)
		}
		if errors.Is(submitErr, context.Canceled) || errors.Is(submitErr, context.DeadlineExceeded) {
			return submitErr
		}
		return submitErr
	}
	if accepted == nil {
		return errors.New("could not submit the access request")
	}

	detail, err := observeRequest(ctx, inv, client, accepted.AccessRequestID)
	if err != nil {
		return fmt.Errorf("access request %s was submitted but its state could not be read: %w", accepted.AccessRequestID, err)
	}
	return renderRequestOutcome(inv, option, accepted, detail, durationSeconds)
}

func mapSubmitAPIError(apiErr *api.APIError, option api.RequestOption) error {
	switch apiErr.ErrorCode() {
	case "idempotency_conflict":
		return errors.New("internal error (client bug, idempotency_conflict): the Idempotency-Key was already used with a different request body; no request was submitted")
	case "duration_exceeded":
		if apiErr.Problem.MaxDurationSeconds > 0 {
			return fmt.Errorf("duration exceeds the maximum of %s: %s",
				duration.Format(apiErr.Problem.MaxDurationSeconds), apiErr.DetailText())
		}
		return fmt.Errorf("duration exceeds the maximum: %s", apiErr.DetailText())
	case "pair_not_eligible":
		return fmt.Errorf("account %q and permission set %q are not eligible to request: %s",
			option.AccountName, option.PermissionSetName, apiErr.DetailText())
	case "pair_already_active":
		return fmt.Errorf("account %q and permission set %q are already active: %s",
			option.AccountName, option.PermissionSetName, apiErr.DetailText())
	case "invalid_request":
		return fmt.Errorf("invalid request: %s", apiErr.DetailText())
	default:
		return nil
	}
}

func isRetryableSubmitError(apiErr *api.APIError) bool {
	if apiErr.ErrorCode() == "idempotency_in_progress" {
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
	case apiErr.ErrorCode() == "idempotency_in_progress":
		return fmt.Errorf("the access request is still being processed after %d attempts; retry shortly: %s", attempts, apiErr.DetailText())
	default:
		return fmt.Errorf("could not submit the access request after %d attempts: %s", attempts, apiErr.DetailText())
	}
}

func observeRequest(ctx context.Context, inv *Invocation, client *api.Client, accessRequestID string) (*api.RequestDetail, error) {
	var lastDetail *api.RequestDetail
	for attempt := 1; attempt <= maxObserveAttempts; attempt++ {
		detail, err := client.GetRequest(ctx, accessRequestID, 0)
		if err == nil {
			lastDetail = detail
			if isTerminalDisplayState(requestDisplayState(detail)) {
				return detail, nil
			}
		} else {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if !shouldRetryObservation(err) {
				if lastDetail != nil {
					break
				}
				return nil, err
			}
			if attempt == maxObserveAttempts && lastDetail == nil {
				return nil, err
			}
		}
		if attempt < maxObserveAttempts {
			delay := observeInterval
			var apiErr *api.APIError
			if err != nil && errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusTooManyRequests && apiErr.RetryAfter > delay {
				delay = apiErr.RetryAfter
			}
			if sleepErr := inv.App.deps.Sleep(ctx, delay); sleepErr != nil {
				return nil, sleepErr
			}
		}
	}
	if lastDetail == nil {
		return nil, errors.New("no access request state was returned")
	}
	return lastDetail, nil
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
		if apiErr.StatusCode == http.StatusTooManyRequests || apiErr.StatusCode == http.StatusRequestTimeout {
			return true
		}
		return apiErr.StatusCode >= 500
	}
	var networkErr *api.NetworkError
	return errors.As(err, &networkErr)
}

func requestDisplayState(detail *api.RequestDetail) string {
	if detail == nil {
		return ""
	}
	if strings.TrimSpace(detail.DisplayState) != "" {
		return detail.DisplayState
	}
	return detail.State
}

func isTerminalDisplayState(state string) bool {
	switch state {
	case "granted", "denied", "rejected", "failed", "expired":
		return true
	default:
		return false
	}
}

type requestOutcomeOutput struct {
	AccessRequestID   string                `json:"accessRequestId"`
	State             string                `json:"state"`
	DisplayState      string                `json:"displayState"`
	Outcome           string                `json:"outcome,omitempty"`
	ReasonCode        string                `json:"reasonCode,omitempty"`
	Pending           bool                  `json:"pending"`
	AccountID         string                `json:"accountId"`
	AccountName       string                `json:"accountName"`
	PermissionSetARN  string                `json:"permissionSetArn"`
	PermissionSetName string                `json:"permissionSetName"`
	DurationSeconds   int                   `json:"durationSeconds"`
	Reason            string                `json:"reason,omitempty"`
	Promotion         *api.RequestPromotion `json:"promotion"`
	Guidance          string                `json:"guidance,omitempty"`
	StatusCommand     string                `json:"statusCommand,omitempty"`
	WatchCommand      string                `json:"watchCommand,omitempty"`
}

func renderRequestOutcome(inv *Invocation, option api.RequestOption, accepted *api.CreateRequestResponse, detail *api.RequestDetail, fallbackDurationSeconds int) error {
	displayState := requestDisplayState(detail)
	if displayState == "" && accepted != nil {
		displayState = accepted.State
	}
	state := detail.State
	if state == "" {
		state = displayState
	}
	if state == "" && accepted != nil {
		state = accepted.State
	}
	accountID := detail.AccountID
	if accountID == "" {
		accountID = option.AccountID
	}
	accountName := detail.AccountName
	if accountName == "" {
		accountName = option.AccountName
	}
	psARN := detail.PermissionSetARN
	if psARN == "" {
		psARN = option.PermissionSetARN
	}
	psName := detail.PermissionSetName
	if psName == "" {
		psName = option.PermissionSetName
	}
	durationSeconds := detail.DurationSeconds
	if durationSeconds <= 0 {
		durationSeconds = fallbackDurationSeconds
	}
	accessRequestID := detail.AccessRequestID
	if accessRequestID == "" && accepted != nil {
		accessRequestID = accepted.AccessRequestID
	}
	outcome := detail.Outcome
	if outcome == "" && isTerminalDisplayState(displayState) {
		if displayState == "granted" {
			outcome = "approved"
		} else {
			outcome = displayState
		}
	}
	pending := !isTerminalDisplayState(displayState)
	output := requestOutcomeOutput{
		AccessRequestID:   accessRequestID,
		State:             state,
		DisplayState:      displayState,
		Outcome:           outcome,
		ReasonCode:        detail.ReasonCode,
		Pending:           pending,
		AccountID:         accountID,
		AccountName:       accountName,
		PermissionSetARN:  psARN,
		PermissionSetName: psName,
		DurationSeconds:   durationSeconds,
		Reason:            detail.Reason,
		Promotion:         detail.Promotion,
	}
	var exitCode int
	if pending {
		output.Guidance = fmt.Sprintf("Access request %s is still pending. Run `jitguard status` or `jitguard watch %s` to follow the decision.", accessRequestID, accessRequestID)
		output.StatusCommand = "jitguard status"
		output.WatchCommand = "jitguard watch " + accessRequestID
		exitCode = exitcode.Pending
	} else if displayState != "granted" {
		exitCode = exitcode.Error
	}

	if inv.Output.IsJSON() {
		if err := inv.Output.WriteJSON(output); err != nil {
			return err
		}
		if exitCode != 0 {
			return &exitStatusError{code: exitCode}
		}
		return nil
	}

	switch displayState {
	case "granted":
		inv.Output.Human("Access request %s was granted.\n", accessRequestID)
		inv.Output.Human("Account: %s (%s)\n", accountName, accountID)
		inv.Output.Human("Permission set: %s\n", psName)
		if detail.Promotion != nil {
			if detail.Promotion.ExpiresAt != nil {
				inv.Output.Human("Promotion %s is %s; expires %s.\n", detail.Promotion.PromotionID, detail.Promotion.Status, detail.Promotion.ExpiresAt.UTC().Format(time.RFC3339))
			} else {
				inv.Output.Human("Promotion %s is %s.\n", detail.Promotion.PromotionID, detail.Promotion.Status)
			}
		}
	case "denied", "rejected", "failed", "expired":
		inv.Output.Human("Access request %s was %s.\n", accessRequestID, displayState)
		if detail.ReasonCode != "" {
			inv.Output.Human("Reason code: %s\n", detail.ReasonCode)
		} else if detail.Cause != "" {
			inv.Output.Human("Reason: %s\n", detail.Cause)
		}
	default:
		inv.Output.Human("Access request %s is pending (state: %s).\n", accessRequestID, displayState)
		inv.Output.Human("Account: %s (%s)\n", accountName, accountID)
		inv.Output.Human("Permission set: %s\n", psName)
		inv.Output.Human("Check progress with: jitguard status\n")
		inv.Output.Human("Wait for the decision with: jitguard watch %s\n", accessRequestID)
	}
	if exitCode != 0 {
		return &exitStatusError{code: exitCode}
	}
	return nil
}
