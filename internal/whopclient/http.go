package whopclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// APIError represents a non-2xx error returned by the Whop REST API.
type APIError struct {
	StatusCode int
	Type       string
	Message    string
	RequestID  string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("whop api %d (%s): %s", e.StatusCode, e.Type, e.Message)
	}
	return fmt.Sprintf("whop api status %d", e.StatusCode)
}

// Config configures an HTTPClient targeting Whop's sandbox or production API.
type Config struct {
	APIKey         string
	AccountID      string // required by /payouts on Whop v1
	BaseURL        string
	APIVersionDate string
	HTTPClient     *http.Client
	PageSize       int
	MaxRetries     int
	BaseBackoff    time.Duration
}

// HTTPClient implements Client against the live Whop REST API.
type HTTPClient struct {
	apiKey         string
	accountID      string
	baseURL        string
	apiVersionDate string
	httpClient     *http.Client
	pageSize       int
	maxRetries     int
	baseBackoff    time.Duration
}

// NewHTTPClient constructs an HTTPClient with sensible defaults for Whop Sandbox.
func NewHTTPClient(cfg Config) (*HTTPClient, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, errors.New("whopclient: api key is required")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultSandboxBaseURL
	}
	ver := strings.TrimSpace(cfg.APIVersionDate)
	if ver == "" {
		ver = DefaultAPIVersionDate
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	pageSize := cfg.PageSize
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 50
	}
	retries := cfg.MaxRetries
	if retries <= 0 {
		retries = 3
	}
	backoff := cfg.BaseBackoff
	if backoff <= 0 {
		backoff = 200 * time.Millisecond
	}
	return &HTTPClient{
		apiKey:         cfg.APIKey,
		accountID:      strings.TrimSpace(cfg.AccountID),
		baseURL:        baseURL,
		apiVersionDate: ver,
		httpClient:     hc,
		pageSize:       pageSize,
		maxRetries:     retries,
		baseBackoff:    backoff,
	}, nil
}

func (c *HTTPClient) getJSON(ctx context.Context, path string, query url.Values, dst any) error {
	fullURL := c.baseURL + path
	if len(query) > 0 {
		fullURL += "?" + query.Encode()
	}

	var lastErr error
	for attempt := 0; attempt <= c.maxRetries; attempt++ {
		if attempt > 0 {
			wait := c.baseBackoff * time.Duration(1<<(attempt-1))
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
		if err != nil {
			return fmt.Errorf("whopclient: build request %s: %w", path, err)
		}
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
		req.Header.Set("Api-Version-Date", c.apiVersionDate)
		req.Header.Set("Accept", "application/json")

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("whopclient: request %s: %w", path, err)
			continue
		}

		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("whopclient: read body %s: %w", path, readErr)
			continue
		}

		if resp.StatusCode == http.StatusTooManyRequests ||
			resp.StatusCode == http.StatusBadGateway ||
			resp.StatusCode == http.StatusServiceUnavailable ||
			resp.StatusCode == http.StatusGatewayTimeout {
			lastErr = parseAPIError(resp.StatusCode, resp.Header.Get("X-Request-Id"), body)
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return parseAPIError(resp.StatusCode, resp.Header.Get("X-Request-Id"), body)
		}

		if err := json.Unmarshal(body, dst); err != nil {
			return fmt.Errorf("whopclient: decode %s: %w", path, err)
		}
		return nil
	}
	return lastErr
}

func parseAPIError(status int, reqID string, body []byte) *APIError {
	var payload struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &payload)
	return &APIError{
		StatusCode: status,
		Type:       payload.Error.Type,
		Message:    payload.Error.Message,
		RequestID:  reqID,
	}
}

func (c *HTTPClient) listPages(
	ctx context.Context,
	path string,
	extra url.Values,
	handlePage func(rawData json.RawMessage) error,
) error {
	cursor := ""
	for page := 0; page < 200; page++ {
		q := url.Values{}
		for k, vs := range extra {
			for _, v := range vs {
				q.Add(k, v)
			}
		}
		q.Set("first", strconv.Itoa(c.pageSize))
		if cursor != "" {
			q.Set("after", cursor)
		}

		var env struct {
			Data     json.RawMessage `json:"data"`
			PageInfo PageInfo        `json:"page_info"`
		}
		if err := c.getJSON(ctx, path, q, &env); err != nil {
			return err
		}
		if err := handlePage(env.Data); err != nil {
			return err
		}
		if !env.PageInfo.HasNextPage || env.PageInfo.EndCursor == nil || *env.PageInfo.EndCursor == "" {
			break
		}
		cursor = *env.PageInfo.EndCursor
	}
	return nil
}
