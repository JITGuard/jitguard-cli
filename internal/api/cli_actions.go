package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ActionAcceptedResponse is the accepted state returned by CLI action endpoints.
type ActionAcceptedResponse struct {
	State string `json:"state"`
}

// ExtendPromotion requests an extension of an active Promotion owned by the caller.
func (c *Client) ExtendPromotion(ctx context.Context, promotionID string, extraDurationSeconds int, idempotencyKey string) (*ActionAcceptedResponse, error) {
	promotionID = strings.TrimSpace(promotionID)
	if promotionID == "" {
		return nil, errors.New("promotion id is required")
	}
	if extraDurationSeconds <= 0 {
		return nil, errors.New("extra duration must be a positive number of seconds")
	}
	var response ActionAcceptedResponse
	body := extendPromotionRequest{ExtraDurationSeconds: extraDurationSeconds}
	path := "/promotions/" + url.PathEscape(promotionID) + "/extend"
	if err := c.doIdempotentAction(ctx, path, body, &response, idempotencyKey); err != nil {
		return nil, err
	}
	if err := validateActionAccepted(&response); err != nil {
		return nil, err
	}
	return &response, nil
}

// EndPromotion requests early termination of an active Promotion owned by the caller.
func (c *Client) EndPromotion(ctx context.Context, promotionID string, idempotencyKey string) (*ActionAcceptedResponse, error) {
	promotionID = strings.TrimSpace(promotionID)
	if promotionID == "" {
		return nil, errors.New("promotion id is required")
	}
	var response ActionAcceptedResponse
	path := "/promotions/" + url.PathEscape(promotionID) + "/end"
	if err := c.doIdempotentAction(ctx, path, nil, &response, idempotencyKey); err != nil {
		return nil, err
	}
	if err := validateActionAccepted(&response); err != nil {
		return nil, err
	}
	return &response, nil
}

type extendPromotionRequest struct {
	ExtraDurationSeconds int `json:"extraDurationSeconds"`
}

func (c *Client) doIdempotentAction(ctx context.Context, path string, body, out any, idempotencyKey string) error {
	key := strings.TrimSpace(idempotencyKey)
	if key == "" {
		return errors.New("idempotency key is required")
	}
	if len(key) > 256 {
		return errors.New("idempotency key must be at most 256 characters")
	}
	if c.tokens == nil {
		return ErrNotLoggedIn
	}
	return c.do(ctx, http.MethodPost, path, body, out, requestOptions{
		authenticated:  true,
		idempotencyKey: key,
	})
}

func validateActionAccepted(response *ActionAcceptedResponse) error {
	if response == nil || response.State != "accepted" {
		state := ""
		if response != nil {
			state = response.State
		}
		return fmt.Errorf("invalid action response: unexpected state %q", state)
	}
	return nil
}

// ActivePromotion is one of the caller's active Promotions, used by pickers.
type ActivePromotion struct {
	PromotionID string
	AccountPermissionSet
	ExpiresAt string
}

// RequestPromotion is the Promotion summary attached to a request list item.
type RequestPromotion struct {
	PromotionID string `json:"promotionId"`
	Status      string `json:"status"`
	StartedAt   string `json:"startedAt"`
	ExpiresAt   string `json:"expiresAt,omitempty"`
	EndedAt     string `json:"endedAt,omitempty"`
}

// RequestSummary is one CLI request list item from GET /requests.
type RequestSummary struct {
	AccessRequestID string `json:"accessRequestId"`
	RequesterEmail  string `json:"requesterEmail"`
	PromotedEmail   string `json:"promotedEmail"`
	AccountPermissionSet
	RequestedAt     string            `json:"requestedAt"`
	DurationSeconds int               `json:"durationSeconds"`
	Reason          string            `json:"reason"`
	State           string            `json:"state"`
	Outcome         string            `json:"outcome,omitempty"`
	ReasonCode      string            `json:"reasonCode,omitempty"`
	DisplayState    string            `json:"displayState"`
	Promotion       *RequestPromotion `json:"promotion"`
}

// RequestsPage is one page of CLI requests from GET /requests.
type RequestsPage struct {
	Items      []RequestSummary `json:"items"`
	NextCursor *string          `json:"nextCursor"`
}

// ListActivePromotions paginates the caller's active Promotions for pickers.
func (c *Client) ListActivePromotions(ctx context.Context) ([]ActivePromotion, error) {
	promotions := make([]ActivePromotion, 0)
	seenCursors := make(map[string]bool)
	cursor := ""
	for page := 0; page < 100; page++ {
		query := url.Values{}
		query.Set("status", "active")
		query.Set("limit", "100")
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		var response RequestsPage
		if err := c.Do(ctx, http.MethodGet, "/requests?"+query.Encode(), nil, &response); err != nil {
			return nil, err
		}
		for _, item := range response.Items {
			if item.Promotion == nil {
				continue
			}
			if item.Promotion.PromotionID == "" || item.Promotion.Status != "active" {
				continue
			}
			promotions = append(promotions, ActivePromotion{
				PromotionID:          item.Promotion.PromotionID,
				AccountPermissionSet: item.AccountPermissionSet,
				ExpiresAt:            item.Promotion.ExpiresAt,
			})
		}
		if response.NextCursor == nil || strings.TrimSpace(*response.NextCursor) == "" {
			return promotions, nil
		}
		next := strings.TrimSpace(*response.NextCursor)
		if seenCursors[next] {
			return nil, errors.New("invalid request list response: repeated pagination cursor")
		}
		seenCursors[next] = true
		cursor = next
	}
	return nil, errors.New("invalid request list response: too many pages")
}
