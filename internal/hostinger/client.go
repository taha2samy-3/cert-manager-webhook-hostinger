package hostinger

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
	"time"
)

// DefaultBaseURL is the production endpoint of the Hostinger public API.
const DefaultBaseURL = "https://developers.hostinger.com"

const (
	// defaultTimeout bounds one HTTP request. It is well below the solver's
	// time budget, so a hung connection leaves time for a retry.
	defaultTimeout = 15 * time.Second
	maxRetries     = 3
	// maxRetryAfter caps how long we honour a Retry-After header so a single
	// challenge cannot block a webhook worker indefinitely.
	maxRetryAfter = 60 * time.Second
)

// retryBaseDelay is the first pause of the exponential backoff used when the
// answer has no Retry-After header.
var retryBaseDelay = time.Second

// RecordSet mirrors DNS.V1.Zone.RecordResource / the items of
// DNS.V1.Zone.UpdateRequest.zone in the Hostinger OpenAPI spec.
type RecordSet struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	TTL     int      `json:"ttl,omitempty"`
	Records []Record `json:"records"`
}

// Record mirrors DNS.V1.Zone.NameRecordResource.
type Record struct {
	Content    string `json:"content"`
	IsDisabled bool   `json:"is_disabled,omitempty"`
}

type updateRequest struct {
	Overwrite bool        `json:"overwrite"`
	Zone      []RecordSet `json:"zone"`
}

// AddRecordRequest mirrors DNS.V1.Zone.Record.StoreRequest in the Hostinger
// OpenAPI spec.
type AddRecordRequest struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Content string `json:"content"`
	TTL     int    `json:"ttl,omitempty"`
}

// DeleteFilter mirrors the items of DNS.V1.Zone.DestroyRequest.filters.
// When Content is set, only the single matching record value is deleted;
// when empty, every record with this name and type is deleted.
type DeleteFilter struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Content string `json:"content,omitempty"`
}

type deleteRequest struct {
	Filters []DeleteFilter `json:"filters"`
}

// APIError is returned for any non-2xx response from the Hostinger API.
type APIError struct {
	StatusCode int
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("hostinger API returned %d: %s", e.StatusCode, e.Body)
}

// IsNotFound reports whether err is a 404 from the Hostinger API.
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}

// IsNotOwned reports whether err is the 403 the zone endpoints return for a
// domain that is not in the account of the API token:
// {"message":"[DNS:4002] Customer does not own example.com domain", ...}.
func IsNotOwned(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden &&
		strings.Contains(apiErr.Body, "[DNS:4002]")
}

// IsConflict reports whether err is the 422 [DNS:4008] the API returns when
// a value is not valid or conflicts with another one, for example when an
// append sends a value the record set already has.
func IsConflict(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnprocessableEntity &&
		strings.Contains(apiErr.Body, "[DNS:4008]")
}

// IsDisabledConflict reports whether err is the 409 Conflict the API returns
// when deleting a single record value while another value of the same name
// and type is disabled in hPanel.
func IsDisabledConflict(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusConflict
}

// Client is a minimal client for the Hostinger DNS zone API.
type Client struct {
	baseURL    string
	token      string
	userAgent  string
	httpClient *http.Client
}

// NewClient returns a Client authenticating with the given bearer token.
func NewClient(baseURL, token, userAgent string) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		token:      token,
		userAgent:  userAgent,
		httpClient: &http.Client{Timeout: defaultTimeout},
	}
}

// GetRecords returns every record set in the zone of domain.
func (c *Client) GetRecords(ctx context.Context, domain string) ([]RecordSet, error) {
	var sets []RecordSet
	if err := c.do(ctx, http.MethodGet, zonePath(domain), nil, &sets); err != nil {
		return nil, err
	}
	return sets, nil
}

// AddRecord adds a single record value to the zone without overwriting
// other values on the same name and type.
func (c *Client) AddRecord(ctx context.Context, domain string, rec AddRecordRequest) error {
	return c.do(ctx, http.MethodPost, zonePath(domain)+"/records", rec, nil)
}

// UpdateRecords creates or updates record sets. With overwrite=false new
// records are appended to existing sets of the same name and type; with
// overwrite=true matching sets are replaced.
//
// Deprecated: Hostinger deprecated PUT /api/dns/v1/zones/{domain} in favour
// of POST/PATCH /api/dns/v1/zones/{domain}/records.
func (c *Client) UpdateRecords(ctx context.Context, domain string, overwrite bool, sets []RecordSet) error {
	return c.do(ctx, http.MethodPut, zonePath(domain), updateRequest{Overwrite: overwrite, Zone: sets}, nil)
}

// DeleteRecords removes record sets (or single values when Filter.Content is
// set) matching the filters.
func (c *Client) DeleteRecords(ctx context.Context, domain string, filters []DeleteFilter) error {
	return c.do(ctx, http.MethodDelete, zonePath(domain), deleteRequest{Filters: filters}, nil)
}

func zonePath(domain string) string {
	return "/api/dns/v1/zones/" + url.PathEscape(domain)
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return fmt.Errorf("encoding request: %w", err)
		}
	}

	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("Accept", "application/json")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if c.userAgent != "" {
			req.Header.Set("User-Agent", c.userAgent)
		}

		// A network error, a rate limit (429) or a server error (5xx) is
		// retried with a pause, as long as the pause fits in the time left
		// before ctx's deadline. Every request is safe to repeat: a GET or
		// DELETE trivially, a PUT with overwrite=true replaces the same data
		// again, and a repeated append (overwrite=false) of a value that was
		// saved after all is refused with 422 [DNS:4008] without changes.
		resp, err := c.httpClient.Do(req)
		if err != nil {
			err = fmt.Errorf("%s %s: %w", method, path, err)
			if ctx.Err() == nil && attempt < maxRetries && pause(ctx, retryAfter("", attempt)) {
				continue
			}
			return err
		}
		respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if err != nil {
			err = fmt.Errorf("reading response of %s %s: %w", method, path, err)
			if ctx.Err() == nil && attempt < maxRetries && pause(ctx, retryAfter("", attempt)) {
				continue
			}
			return err
		}

		if retryable(resp.StatusCode) && attempt < maxRetries &&
			pause(ctx, retryAfter(resp.Header.Get("Retry-After"), attempt)) {
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			return &APIError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(respBody))}
		}
		if out != nil && len(respBody) > 0 {
			if err := json.Unmarshal(respBody, out); err != nil {
				return fmt.Errorf("decoding response of %s %s: %w", method, path, err)
			}
		}
		return nil
	}
}

// retryable reports whether an answer with this status may succeed when the
// request is sent again: the rate limit (429) and server errors (5xx).
func retryable(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
}

// retryAfter parses a Retry-After header (seconds form, as documented by
// Hostinger) and falls back to exponential backoff when it is absent.
func retryAfter(header string, attempt int) time.Duration {
	d := time.Duration(1<<attempt) * retryBaseDelay
	if secs, err := strconv.Atoi(strings.TrimSpace(header)); err == nil && secs >= 0 {
		d = time.Duration(secs) * time.Second
	}
	return min(d, maxRetryAfter)
}

// pause waits d before a retry. It returns false without waiting when d
// does not fit in the time left before ctx's deadline, so the caller can
// return the error it has instead of failing later with a timeout.
func pause(ctx context.Context, d time.Duration) bool {
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < d {
		return false
	}
	return sleep(ctx, d) == nil
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
