package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/JITGuard/jitguard-cli/internal/api"
)

const (
	// maxCodeReissues bounds how many times an expired user code is silently
	// replaced before login gives up (initial code + 3 reissues = 4 attempts).
	maxCodeReissues = 3
	// maxConsecutiveNetworkErrors allows two retries (three attempts total)
	// before a transport failure ends login.
	maxConsecutiveNetworkErrors = 2
	// slowDownIncrement is added to the poll interval after slow_down.
	slowDownIncrement = 5 * time.Second
	// maxRateLimitRetries bounds consecutive HTTP 429 responses.
	maxRateLimitRetries = 5
	unknownDeviceLabel  = "unknown-device"
)

func loginCommand() *Command {
	return &Command{
		Name:    "login",
		Summary: "Enrol this device and store CLI session credentials",
		Usage:   "jitguard login [--endpoint URL] [--json]",
		Description: "Starts a CLI enrolment, prints a code and phrase to confirm in Slack\n" +
			"with /jit enroll <code>, then polls until approval and stores the CLI\n" +
			"session credentials in the OS keychain (or a user-only file fallback).\n" +
			"Tokens are never accepted as flags and never printed.",
		Run: runLogin,
	}
}

func runLogin(ctx context.Context, inv *Invocation) error {
	if len(inv.Args) != 0 {
		return &UsageError{Message: "login does not accept positional arguments"}
	}
	client, err := inv.NewClient()
	if err != nil {
		return err
	}
	request := api.DeviceAuthorizationRequest{
		DeviceLabel: deviceLabel(inv),
		Platform:    inv.App.deps.Platform,
		CLIVersion:  inv.App.deps.Version,
	}

	authorization, err := client.StartDeviceAuthorization(ctx, request)
	if err != nil {
		return wrapLoginFailure("could not start login", err)
	}
	if err := printAuthorization(inv.Output, authorization, 0); err != nil {
		return err
	}

	interval := time.Duration(authorization.PollIntervalSeconds) * time.Second
	reissues := 0
	networkErrors := 0
	rateLimitRetries := 0

	reissueCode := func() error {
		if reissues >= maxCodeReissues {
			return fmt.Errorf("login code expired after %d attempts without approval; run `jitguard login` again", reissues+1)
		}
		next, err := client.StartDeviceAuthorization(ctx, request)
		if err != nil {
			return wrapLoginFailure("could not issue a new login code", err)
		}
		reissues++
		if err := printAuthorization(inv.Output, next, reissues); err != nil {
			return err
		}
		authorization = next
		interval = time.Duration(next.PollIntervalSeconds) * time.Second
		rateLimitRetries = 0
		return nil
	}

	for {
		if err := inv.App.deps.Sleep(ctx, interval); err != nil {
			return err
		}
		if !inv.App.deps.Now().Before(authorization.ExpiresAt) {
			if err := reissueCode(); err != nil {
				return err
			}
			continue
		}

		token, err := client.PollDeviceToken(ctx, authorization.DeviceCode)
		if err == nil {
			store, storeErr := inv.App.OpenStore(inv.Output)
			if storeErr != nil {
				return fmt.Errorf("login succeeded but credentials could not be stored: %w", storeErr)
			}
			if saveErr := store.Save(ctx, api.CredentialsFromToken(token)); saveErr != nil {
				return fmt.Errorf("login succeeded but credentials could not be stored: %w", saveErr)
			}
			return printLoginSuccess(inv.Output, token)
		}

		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		var upgradeErr *api.VersionUnsupportedError
		if errors.As(err, &upgradeErr) {
			return err
		}

		var networkErr *api.NetworkError
		if errors.As(err, &networkErr) {
			networkErrors++
			if networkErrors > maxConsecutiveNetworkErrors {
				return fmt.Errorf("login failed after %d network attempts: %w", networkErrors, networkErr)
			}
			continue
		}

		var apiErr *api.APIError
		if !errors.As(err, &apiErr) {
			return fmt.Errorf("login failed: %w", err)
		}
		networkErrors = 0

		if apiErr.StatusCode == http.StatusTooManyRequests {
			rateLimitRetries++
			if rateLimitRetries > maxRateLimitRetries {
				return fmt.Errorf("login is being rate limited; try again shortly: %w", apiErr)
			}
			if apiErr.RetryAfter > interval {
				interval = apiErr.RetryAfter
			}
			continue
		}

		switch apiErr.ErrorCode() {
		case "authorization_pending":
			rateLimitRetries = 0
			continue
		case "slow_down":
			rateLimitRetries = 0
			interval += slowDownIncrement
			continue
		case "expired_token":
			rateLimitRetries = 0
			if err := reissueCode(); err != nil {
				return err
			}
			continue
		case "access_denied":
			return errors.New("login was denied in Slack; no credentials were saved")
		default:
			return fmt.Errorf("login failed: %w", apiErr)
		}
	}
}

func deviceLabel(inv *Invocation) string {
	hostname, err := inv.App.deps.Hostname()
	if err != nil {
		return unknownDeviceLabel
	}
	hostname = strings.TrimSpace(hostname)
	if hostname == "" {
		return unknownDeviceLabel
	}
	if len(hostname) > 128 {
		hostname = hostname[:128]
	}
	return hostname
}

func wrapLoginFailure(prefix string, err error) error {
	var upgradeErr *api.VersionUnsupportedError
	if errors.As(err, &upgradeErr) {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("%s: %w", prefix, err)
}

func printAuthorization(out *Output, authorization *api.DeviceAuthorizationResponse, reissueNumber int) error {
	if out.IsJSON() {
		event := "device_authorization"
		fields := map[string]any{
			"userCode":            authorization.UserCode,
			"phrase":              authorization.Phrase,
			"instruction":         "/jit enroll " + authorization.UserCode,
			"expiresAt":           authorization.ExpiresAt.UTC().Format(time.RFC3339),
			"expiresInSeconds":    authorization.ExpiresInSeconds,
			"pollIntervalSeconds": authorization.PollIntervalSeconds,
		}
		if reissueNumber > 0 {
			event = "device_authorization_reissued"
			fields["reason"] = "expired"
			fields["reissueNumber"] = reissueNumber
		}
		return out.Event(event, fields)
	}
	if reissueNumber > 0 {
		out.Human("The login code expired. A new code has been issued.\n\n")
	}
	expiry := time.Duration(authorization.ExpiresInSeconds) * time.Second
	out.Human(
		"To sign in, run this command in Slack:\n\n    /jit enroll %s\n\nConfirm the request shows this phrase: %s\n\nWaiting for approval (code expires in %s)...\n",
		authorization.UserCode,
		authorization.Phrase,
		expiry,
	)
	return nil
}

func printLoginSuccess(out *Output, token *api.TokenResponse) error {
	if out.IsJSON() {
		return out.Event("logged_in", map[string]any{
			"sessionId":            token.SessionID,
			"tokenType":            token.TokenType,
			"accessTokenExpiresAt": token.AccessTokenExpiresAt.UTC().Format(time.RFC3339),
			"expiresInSeconds":     token.ExpiresInSeconds,
		})
	}
	out.Human("Logged in. CLI session %s is ready; credentials saved.\n", token.SessionID)
	return nil
}
