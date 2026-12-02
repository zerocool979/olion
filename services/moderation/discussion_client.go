package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zerocool979/olion/pkg/httpx"
)

var (
	// ErrContentNotFound maps Discussion's 404.
	ErrContentNotFound = errors.New("moderation: content not found")
	// ErrUpstream maps timeouts, transport failures and 5xx responses.
	ErrUpstream = errors.New("moderation: discussion upstream unavailable")
)

// DiscussionClient calls the two internal Discussion endpoints.
type DiscussionClient struct {
	baseURL string
	key     string
	client  *http.Client
}

// NewDiscussionClient creates the internal REST client.
func NewDiscussionClient(baseURL, key string, timeout time.Duration) *DiscussionClient {
	return &DiscussionClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		key:     key,
		client:  &http.Client{Timeout: timeout},
	}
}

type envelope struct {
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (c *DiscussionClient) do(ctx context.Context, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUpstream, err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Internal-Key", c.key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	cctx := httpx.FromContext(ctx)
	if cctx.RequestID != "" {
		req.Header.Set(httpx.HeaderRequestID, cctx.RequestID)
	}
	if cctx.Traceparent != "" {
		req.Header.Set(httpx.HeaderTraceparent, cctx.Traceparent)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUpstream, err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUpstream, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return ErrContentNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var env envelope
		_ = json.Unmarshal(payload, &env)
		if env.Error != nil {
			return fmt.Errorf("%w: %s %s", ErrUpstream, env.Error.Code, env.Error.Message)
		}
		return fmt.Errorf("%w: status %d", ErrUpstream, resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	var env envelope
	if err := json.Unmarshal(payload, &env); err != nil {
		return fmt.Errorf("%w: respons tidak valid", ErrUpstream)
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return fmt.Errorf("%w: data tidak valid", ErrUpstream)
	}
	return nil
}

// Snapshot fetches content existence and an excerpt.
func (c *DiscussionClient) Snapshot(ctx context.Context, targetType, targetID string) (*ContentSnapshot, error) {
	var out ContentSnapshot
	path := "/internal/v1/content/" + url.PathEscape(strings.ToUpper(targetType)) + "/" + url.PathEscape(targetID)
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SetVisibility applies hide/unhide with an action idempotency key.
func (c *DiscussionClient) SetVisibility(ctx context.Context, targetType, targetID string, hidden bool, actionID string) error {
	path := "/internal/v1/content/" + url.PathEscape(strings.ToUpper(targetType)) + "/" + url.PathEscape(targetID) + "/visibility"
	return c.do(ctx, http.MethodPut, path, map[string]any{"hidden": hidden, "action_id": actionID}, nil)
}
