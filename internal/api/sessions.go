package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// CliSession is one enrolled device's CLI session as returned by GET /sessions.
type CliSession struct {
	SessionID   string `json:"sessionId"`
	DeviceLabel string `json:"deviceLabel"`
	Platform    string `json:"platform"`
	CLIVersion  string `json:"cliVersion"`
	Status      string `json:"status"`
	CreatedAt   string `json:"createdAt"`
	LastUsedAt  string `json:"lastUsedAt"`
	Current     bool   `json:"current"`
	RevokedAt   string `json:"revokedAt,omitempty"`
}

// CliSessionsResponse is returned by GET /sessions.
type CliSessionsResponse struct {
	Sessions []CliSession `json:"sessions"`
}

// ListSessions lists the caller's own CLI sessions.
func (c *Client) ListSessions(ctx context.Context) (*CliSessionsResponse, error) {
	var response CliSessionsResponse
	if err := c.Do(ctx, http.MethodGet, "/sessions", nil, &response); err != nil {
		return nil, err
	}
	if response.Sessions == nil {
		response.Sessions = []CliSession{}
	}
	return &response, nil
}

// CliSessionRevokeResponse is returned by DELETE /sessions/{sessionId}.
type CliSessionRevokeResponse struct {
	OK        bool   `json:"ok"`
	SessionID string `json:"sessionId"`
	Status    string `json:"status"`
}

// RevokeSession revokes one of the caller's own CLI sessions.
func (c *Client) RevokeSession(ctx context.Context, sessionID string) (*CliSessionRevokeResponse, error) {
	if sessionID == "" {
		return nil, errors.New("session id is required")
	}
	var response CliSessionRevokeResponse
	if err := c.Do(ctx, http.MethodDelete, "/sessions/"+url.PathEscape(sessionID), nil, &response); err != nil {
		return nil, err
	}
	if !response.OK || response.Status != "revoked" || response.SessionID == "" {
		return nil, fmt.Errorf("invalid session revoke response for %s", sessionID)
	}
	return &response, nil
}
