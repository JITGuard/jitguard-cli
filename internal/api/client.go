// Package api is the shared HTTP client for the versioned public CLI API.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultOrigin is the production JITGuard web/API origin.
	DefaultOrigin = "https://app.jitguard.com"
	// BasePath is the public versioned CLI API prefix served by CloudFront.
	BasePath = "/api/v1/cli"
	// DefaultVersion is used when no build-time version is set.
	DefaultVersion = "0.1.0"
	// UserAgentPrefix identifies the CLI in User-Agent headers.
	UserAgentPrefix = "jitguard-cli/"
	// HeaderCLIVersion is the dedicated client version request header.
	HeaderCLIVersion = "X-JitGuard-CLI-Version"
	// HeaderLatestVersion is the server's latest advertised CLI version.
	HeaderLatestVersion = "X-JitGuard-CLI-Latest-Version"
	// HeaderMinimumVersion is the server's minimum supported CLI version.
	HeaderMinimumVersion = "X-JitGuard-CLI-Minimum-Version"

	maxResponseBytes = 4 << 20
)

// ErrNotLoggedIn is returned when an authenticated request has no stored session credentials.
var ErrNotLoggedIn = errors.New("not logged in; run `jitguard login` first")

// ErrSessionExpired is returned when the stored CLI session can no longer be refreshed.
var ErrSessionExpired = errors.New("your JITGuard session has expired or was revoked; run `jitguard login` again")

// ErrorCode is the stable machine error code from an RFC 7807 problem body.
type ErrorCode string

const (
	ErrorCodeInvalidGrant          ErrorCode = "invalid_grant"
	ErrorCodeInvalidRequest        ErrorCode = "invalid_request"
	ErrorCodeAccessDenied          ErrorCode = "access_denied"
	ErrorCodeAuthorizationPending  ErrorCode = "authorization_pending"
	ErrorCodeSlowDown              ErrorCode = "slow_down"
	ErrorCodeExpiredToken          ErrorCode = "expired_token"
	ErrorCodeCLIVersionUnsupported ErrorCode = "cli_version_unsupported"
	ErrorCodePublishFailed         ErrorCode = "publish_failed"
	ErrorCodePromotionNotFound     ErrorCode = "promotion_not_found"
	ErrorCodeNotOwner              ErrorCode = "not_owner"
	ErrorCodePromotionNotActive    ErrorCode = "promotion_not_active"
	ErrorCodeDurationExceeded      ErrorCode = "duration_exceeded"
	ErrorCodeIdempotencyConflict   ErrorCode = "idempotency_conflict"
	ErrorCodeIdempotencyInProgress ErrorCode = "idempotency_in_progress"
	ErrorCodeApprovalNotFound      ErrorCode = "approval_not_found"
	ErrorCodeNotApprover           ErrorCode = "not_approver"
	ErrorCodeApprovalNotPending    ErrorCode = "approval_not_pending"
	ErrorCodeRateLimited           ErrorCode = "rate_limited"
	ErrorCodeNotFound              ErrorCode = "not_found"
	ErrorCodePairNotEligible       ErrorCode = "pair_not_eligible"
	ErrorCodePairAlreadyActive     ErrorCode = "pair_already_active"
)

// TokenSource supplies the bearer token for authenticated requests and can refresh it after a 401 or 403.
type TokenSource interface {
	AccessToken(ctx context.Context) (string, error)
	Refresh(ctx context.Context) error
}

// Options configures a Client.
type Options struct {
	// Endpoint is the API origin or a URL already ending in /api/v1/cli.
	Endpoint string
	// Version is the CLI version sent and compared against server headers.
	Version string
	// HTTPClient overrides the default HTTP client (used by tests).
	HTTPClient *http.Client
	// Stderr receives version warnings; nil discards them.
	Stderr io.Writer
	// Tokens supplies credentials for authenticated requests.
	Tokens TokenSource
}

// Client is a small JSON HTTP client for /api/v1/cli.
type Client struct {
	baseURL  string
	version  string
	http     *http.Client
	stderr   io.Writer
	tokens   TokenSource
	warnOnce sync.Once
}

// BuildBaseURL turns an endpoint origin into the versioned CLI base URL.
func BuildBaseURL(endpoint string) (string, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		endpoint = DefaultOrigin
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("invalid endpoint %q: %w", endpoint, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("invalid endpoint %q: scheme must be http or https", endpoint)
	}
	if parsed.Host == "" {
		return "", fmt.Errorf("invalid endpoint %q: host is required", endpoint)
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return "", fmt.Errorf("invalid endpoint %q: use a plain origin or the CLI base URL", endpoint)
	}
	path := strings.TrimRight(parsed.Path, "/")
	if path == "" {
		path = BasePath
	} else if !strings.HasSuffix(path, BasePath) {
		path += BasePath
	}
	parsed.Path = path
	parsed.RawPath = ""
	return strings.TrimRight(parsed.String(), "/"), nil
}

// NewClient validates options and builds a Client.
func NewClient(opts Options) (*Client, error) {
	baseURL, err := BuildBaseURL(opts.Endpoint)
	if err != nil {
		return nil, err
	}
	version := strings.TrimSpace(opts.Version)
	if version == "" {
		version = DefaultVersion
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = io.Discard
	}
	return &Client{
		baseURL: baseURL,
		version: version,
		http:    httpClient,
		stderr:  stderr,
		tokens:  opts.Tokens,
	}, nil
}

// Version reports the CLI version the client advertises.
func (c *Client) Version() string { return c.version }

// BaseURL reports the resolved versioned CLI base URL.
func (c *Client) BaseURL() string { return c.baseURL }

// SetTokenSource attaches the credential source for authenticated requests.
func (c *Client) SetTokenSource(source TokenSource) {
	c.tokens = source
}

// Do sends an authenticated request, refreshes once on 401 or 403, and decodes JSON into out.
func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	if c.tokens == nil {
		return ErrNotLoggedIn
	}
	return c.do(ctx, method, path, body, out, requestOptions{authenticated: true})
}

// DeviceAuthorizationRequest is the body of POST /auth/device.
type DeviceAuthorizationRequest struct {
	DeviceLabel string `json:"deviceLabel"`
	Platform    string `json:"platform"`
	CLIVersion  string `json:"cliVersion"`
}

// DeviceAuthorizationResponse is the pending enrolment returned by /auth/device.
type DeviceAuthorizationResponse struct {
	DeviceCode          string    `json:"deviceCode"`
	UserCode            string    `json:"userCode"`
	Phrase              string    `json:"phrase"`
	ExpiresInSeconds    int       `json:"expiresInSeconds"`
	PollIntervalSeconds int       `json:"pollIntervalSeconds"`
	ExpiresAt           time.Time `json:"expiresAt"`
}

// TokenResponse is the CLI session credentials returned by POST /auth/token.
type TokenResponse struct {
	AccessToken          string    `json:"accessToken"`
	RefreshToken         string    `json:"refreshToken"`
	TokenType            string    `json:"tokenType"`
	AccessTokenExpiresAt time.Time `json:"accessTokenExpiresAt"`
	ExpiresInSeconds     int       `json:"expiresInSeconds"`
	SessionID            string    `json:"sessionId"`
}

// StartDeviceAuthorization starts a pending CLI enrolment.
func (c *Client) StartDeviceAuthorization(ctx context.Context, request DeviceAuthorizationRequest) (*DeviceAuthorizationResponse, error) {
	var response DeviceAuthorizationResponse
	if err := c.do(ctx, http.MethodPost, "/auth/device", request, &response, requestOptions{}); err != nil {
		return nil, err
	}
	switch {
	case response.DeviceCode == "":
		return nil, errors.New("invalid device authorization response: missing deviceCode")
	case response.UserCode == "":
		return nil, errors.New("invalid device authorization response: missing userCode")
	case response.Phrase == "":
		return nil, errors.New("invalid device authorization response: missing phrase")
	case response.ExpiresInSeconds <= 0:
		return nil, errors.New("invalid device authorization response: missing expiresInSeconds")
	case response.PollIntervalSeconds <= 0:
		return nil, errors.New("invalid device authorization response: missing pollIntervalSeconds")
	case response.ExpiresAt.IsZero():
		return nil, errors.New("invalid device authorization response: missing expiresAt")
	}
	return &response, nil
}

// PollDeviceToken polls /auth/token with the device-code grant; pending and failure states are *APIError.
func (c *Client) PollDeviceToken(ctx context.Context, deviceCode string) (*TokenResponse, error) {
	var response TokenResponse
	if err := c.do(ctx, http.MethodPost, "/auth/token", deviceCodeGrant{
		GrantType:  "device_code",
		DeviceCode: deviceCode,
	}, &response, requestOptions{}); err != nil {
		return nil, err
	}
	if err := validateTokenResponse(&response); err != nil {
		return nil, err
	}
	return &response, nil
}

// RefreshToken exchanges a refresh token for rotated session credentials.
func (c *Client) RefreshToken(ctx context.Context, refreshToken string) (*TokenResponse, error) {
	var response TokenResponse
	if err := c.do(ctx, http.MethodPost, "/auth/token", refreshTokenGrant{
		GrantType:    "refresh_token",
		RefreshToken: refreshToken,
	}, &response, requestOptions{}); err != nil {
		return nil, err
	}
	if err := validateTokenResponse(&response); err != nil {
		return nil, err
	}
	return &response, nil
}

func validateTokenResponse(response *TokenResponse) error {
	switch {
	case response.AccessToken == "":
		return errors.New("invalid token response: missing accessToken")
	case response.RefreshToken == "":
		return errors.New("invalid token response: missing refreshToken")
	case response.TokenType != "Bearer":
		return fmt.Errorf("invalid token response: unsupported tokenType %q", response.TokenType)
	case response.AccessTokenExpiresAt.IsZero():
		return errors.New("invalid token response: missing accessTokenExpiresAt")
	case response.SessionID == "":
		return errors.New("invalid token response: missing sessionId")
	}
	return nil
}

type deviceCodeGrant struct {
	GrantType  string `json:"grantType"`
	DeviceCode string `json:"deviceCode"`
}

type refreshTokenGrant struct {
	GrantType    string `json:"grantType"`
	RefreshToken string `json:"refreshToken"`
}

type requestOptions struct {
	authenticated  bool
	retried        bool
	idempotencyKey string
}

func (c *Client) do(ctx context.Context, method, path string, body, out any, opts requestOptions) error {
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode request body: %w", err)
		}
	}
	return c.doPayload(ctx, method, path, payload, out, opts)
}

func (c *Client) doPayload(ctx context.Context, method, path string, payload []byte, out any, opts requestOptions) error {
	if !strings.HasPrefix(path, "/") {
		return fmt.Errorf("invalid API path %q: must start with /", path)
	}
	requestURL := c.baseURL + path

	var bodyReader io.Reader
	if payload != nil {
		bodyReader = bytes.NewReader(payload)
	}
	request, err := http.NewRequestWithContext(ctx, method, requestURL, bodyReader)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	request.Header.Set("User-Agent", UserAgentPrefix+c.version)
	request.Header.Set(HeaderCLIVersion, c.version)
	request.Header.Set("Accept", "application/json")
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if opts.authenticated {
		if c.tokens == nil {
			return ErrNotLoggedIn
		}
		token, err := c.tokens.AccessToken(ctx)
		if err != nil {
			return err
		}
		request.Header.Set("Authorization", "Bearer "+token)
	}
	if opts.idempotencyKey != "" {
		request.Header.Set("Idempotency-Key", opts.idempotencyKey)
	}

	response, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &NetworkError{Method: method, URL: requestURL, Err: err}
	}
	defer response.Body.Close()

	responseBody, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &NetworkError{Method: method, URL: requestURL, Err: fmt.Errorf("read response: %w", err)}
	}

	c.warnIfNewer(response.Header)
	if response.StatusCode == http.StatusUpgradeRequired {
		problem := parseProblem(responseBody)
		return &VersionUnsupportedError{
			ClientVersion:  c.version,
			MinimumVersion: strings.TrimSpace(response.Header.Get(HeaderMinimumVersion)),
			LatestVersion:  strings.TrimSpace(response.Header.Get(HeaderLatestVersion)),
			Detail:         problem.Detail,
		}
	}

	authRejected := response.StatusCode == http.StatusUnauthorized
	if response.StatusCode == http.StatusForbidden {
		authRejected = !isDomainForbiddenErrorCode(parseProblem(responseBody).Error)
	}
	if authRejected && opts.authenticated && !opts.retried && c.tokens != nil {
		if err := c.tokens.Refresh(ctx); err != nil {
			return sessionEndingError(err)
		}
		opts.retried = true
		return c.doPayload(ctx, method, path, payload, out, opts)
	}

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		apiErr := &APIError{
			StatusCode: response.StatusCode,
			Problem:    parseProblem(responseBody),
			RetryAfter: parseRetryAfter(response.Header.Get("Retry-After")),
		}
		if response.StatusCode == http.StatusUnauthorized && opts.authenticated {
			return fmt.Errorf("%w: %s", ErrSessionExpired, apiErr.DetailText())
		}
		return apiErr
	}

	if out != nil {
		if len(responseBody) == 0 {
			return fmt.Errorf("decode response from %s %s: empty body", method, path)
		}
		if err := json.Unmarshal(responseBody, out); err != nil {
			return fmt.Errorf("decode response from %s %s: %w", method, path, err)
		}
	}
	return nil
}

func isSessionEndingRefreshCode(code ErrorCode) bool {
	switch code {
	case ErrorCodeInvalidGrant, ErrorCodeExpiredToken, ErrorCodeAccessDenied:
		return true
	default:
		return false
	}
}

func isDomainForbiddenErrorCode(code ErrorCode) bool {
	switch code {
	case ErrorCodeNotOwner, ErrorCodeNotApprover:
		return true
	default:
		return false
	}
}

func sessionEndingError(err error) error {
	if errors.Is(err, ErrNotLoggedIn) || errors.Is(err, ErrSessionExpired) {
		return err
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest && isSessionEndingRefreshCode(apiErr.ErrorCode()) {
		return fmt.Errorf("%w: %s", ErrSessionExpired, apiErr.DetailText())
	}
	return err
}

func (c *Client) warnIfNewer(header http.Header) {
	latestHeader := strings.TrimSpace(header.Get(HeaderLatestVersion))
	if latestHeader == "" {
		return
	}
	current, currentOK := parseSemver(c.version)
	latest, latestOK := parseSemver(latestHeader)
	if !currentOK || !latestOK || compareSemver(latest, current) <= 0 {
		return
	}
	c.warnOnce.Do(func() {
		fmt.Fprintf(c.stderr, "Warning: a newer JITGuard CLI is available (you have %s, latest %s). Upgrade with your package manager.\n", c.version, latestHeader)
	})
}

func parseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	seconds, err := strconv.Atoi(value)
	if err != nil || seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

// Problem is the RFC 7807 problem body including its legacy error and message fields.
type Problem struct {
	Type                    string    `json:"type"`
	Title                   string    `json:"title"`
	Status                  int       `json:"status"`
	Detail                  string    `json:"detail"`
	Instance                string    `json:"instance"`
	RequestID               string    `json:"requestId"`
	Error                   ErrorCode `json:"error"`
	Message                 string    `json:"message"`
	Field                   string    `json:"field"`
	MaxDurationSeconds      int       `json:"maxDurationSeconds"`
	MaxExtraDurationSeconds int       `json:"maxExtraDurationSeconds"`
}

// APIError is a non-2xx response other than HTTP 426.
type APIError struct {
	StatusCode int
	Problem    Problem
	RetryAfter time.Duration
}

// ErrorCode returns the stable machine error code from the problem body.
func (e *APIError) ErrorCode() ErrorCode { return e.Problem.Error }

// DetailText returns the most specific human explanation available.
func (e *APIError) DetailText() string {
	for _, candidate := range []string{e.Problem.Detail, e.Problem.Message, e.Problem.Title} {
		if strings.TrimSpace(candidate) != "" {
			return strings.TrimSpace(candidate)
		}
	}
	if text := http.StatusText(e.StatusCode); text != "" {
		return text
	}
	return "request failed"
}

func (e *APIError) Error() string {
	message := e.DetailText()
	if e.Problem.RequestID != "" {
		message += " (request " + e.Problem.RequestID + ")"
	}
	return message
}

func parseProblem(body []byte) Problem {
	if len(body) == 0 {
		return Problem{}
	}
	var problem Problem
	if err := json.Unmarshal(body, &problem); err != nil {
		detail := strings.TrimSpace(string(body))
		if len(detail) > 300 {
			detail = detail[:300]
		}
		return Problem{Detail: detail}
	}
	return problem
}

// VersionUnsupportedError is returned for HTTP 426 when the CLI must be upgraded.
type VersionUnsupportedError struct {
	ClientVersion  string
	MinimumVersion string
	LatestVersion  string
	Detail         string
}

func (e *VersionUnsupportedError) Error() string {
	var message string
	if e.MinimumVersion != "" {
		message = fmt.Sprintf("JITGuard CLI %s is below the minimum supported version %s. Upgrade the CLI to continue.", e.ClientVersion, e.MinimumVersion)
	} else {
		message = fmt.Sprintf("JITGuard CLI %s is no longer supported. Upgrade the CLI to continue.", e.ClientVersion)
	}
	if e.LatestVersion != "" {
		message += fmt.Sprintf(" Latest version: %s.", e.LatestVersion)
	}
	return message
}

// NetworkError wraps a transport failure with a clear unreachable-server message.
type NetworkError struct {
	Method string
	URL    string
	Err    error
}

func (e *NetworkError) Error() string {
	return fmt.Sprintf("could not reach JITGuard at %s: %v", e.URL, e.Err)
}

func (e *NetworkError) Unwrap() error { return e.Err }
