package mobilechat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	defaultTimeout = 10 * time.Second
	apiPrefix      = "/v1"
)

// APIError is a non-2xx response from the bridge. Message is already
// sanitized: short, single line, and with the bearer token removed.
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("mobilechat: HTTP %d: %s", e.StatusCode, e.Message)
}

// Unauthorized reports whether the bridge rejected the bearer token.
// Only HTTP 401 means the token itself is bad. A 403 comes from the bridge's
// peer check (for example the desktop node is temporarily unreachable or a
// Tailscale status lookup failed) and is transient: callers must keep polling
// and must not treat it as an invalid token.
func (e *APIError) Unauthorized() bool {
	return e.StatusCode == http.StatusUnauthorized
}

// Forbidden reports whether the bridge refused the request for a reason
// other than the bearer token, such as a temporarily unreachable peer node.
// It is safe to retry later.
func (e *APIError) Forbidden() bool {
	return e.StatusCode == http.StatusForbidden
}

// Option configures a Client.
type Option func(*clientConfig)

type clientConfig struct {
	timeout   time.Duration
	transport http.RoundTripper
}

// WithTimeout sets the per-request timeout.
func WithTimeout(d time.Duration) Option {
	return func(c *clientConfig) {
		if d > 0 {
			c.timeout = d
		}
	}
}

// WithTransport replaces the HTTP transport. It exists for tests that need
// to reach a local fake bridge; production code never injects one.
func WithTransport(rt http.RoundTripper) Option {
	return func(c *clientConfig) {
		if rt != nil {
			c.transport = rt
		}
	}
}

// Client is a small /v1 HTTP client for one bridge endpoint and one token.
// It never retries writes and never follows redirects.
type Client struct {
	endpoint Endpoint
	token    string
	http     *http.Client
}

// NewClient validates the endpoint and token and builds a client whose
// transport ignores proxy settings and refuses redirects.
func NewClient(endpoint Endpoint, token string, opts ...Option) (*Client, error) {
	if err := endpoint.Validate(); err != nil {
		return nil, err
	}
	if err := ValidateToken(token); err != nil {
		return nil, err
	}
	hc, err := newHTTPClient(token, opts)
	if err != nil {
		return nil, err
	}
	return &Client{endpoint: endpoint, token: token, http: hc}, nil
}

// newHTTPClient builds the shared transport policy: no proxy, no redirects,
// bounded timeouts. bearer is attached by callers per request, not here.
func newHTTPClient(bearer string, opts []Option) (*http.Client, error) {
	_ = bearer
	cfg := clientConfig{timeout: defaultTimeout}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	rt := cfg.transport
	if rt == nil {
		rt = &http.Transport{
			// Explicitly no Proxy: never route the tunnel traffic through a
			// proxy picked up from the environment or system settings.
			Proxy: nil,
			DialContext: (&net.Dialer{
				Timeout:   5 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			ForceAttemptHTTP2:     false,
			MaxIdleConns:          8,
			MaxIdleConnsPerHost:   4,
			IdleConnTimeout:       60 * time.Second,
			ResponseHeaderTimeout: cfg.timeout,
			ExpectContinueTimeout: time.Second,
		}
	}
	hc := &http.Client{
		Transport: rt,
		Timeout:   cfg.timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// The contract forbids redirects; surface the 3xx as an error.
			return http.ErrUseLastResponse
		},
	}
	return hc, nil
}

// Endpoint returns the validated bridge endpoint.
func (c *Client) Endpoint() Endpoint { return c.endpoint }

// Groups calls GET /v1/groups.
func (c *Client) Groups(ctx context.Context) ([]Group, error) {
	var resp GroupsResponse
	if err := c.do(ctx, http.MethodGet, "/groups", nil, nil, &resp); err != nil {
		return nil, err
	}
	groups := make([]Group, 0, len(resp.Groups))
	for _, g := range resp.Groups {
		if err := ValidateGroupID(g.ID); err != nil {
			return nil, fmt.Errorf("mobilechat: GET /v1/groups: invalid group: %w", err)
		}
		members := make([]Member, 0, len(g.Members))
		for _, m := range g.Members {
			if m.Handle == "" {
				continue
			}
			members = append(members, m)
		}
		g.Members = members
		groups = append(groups, g)
	}
	return groups, nil
}

// DMs calls GET /v1/dms and validates every direct conversation.
func (c *Client) DMs(ctx context.Context) ([]DM, error) {
	var resp DMsResponse
	if err := c.do(ctx, http.MethodGet, "/dms", nil, nil, &resp); err != nil {
		return nil, err
	}
	out := make([]DM, 0, len(resp.DMs))
	for _, dm := range resp.DMs {
		if err := ValidateGroupID(dm.ID); err != nil {
			return nil, fmt.Errorf("mobilechat: GET /v1/dms: invalid conversation: %w", err)
		}
		if err := ValidateTopicID(dm.TopicID); err != nil {
			return nil, fmt.Errorf("mobilechat: GET /v1/dms: invalid topic: %w", err)
		}
		handle, err := ValidateContactHandle(dm.Peer.Handle)
		if err != nil {
			return nil, fmt.Errorf("mobilechat: GET /v1/dms: invalid peer: %w", err)
		}
		dm.Peer.Handle = handle
		if strings.TrimSpace(dm.Peer.Name) == "" {
			dm.Peer.Name = handle
		}
		if strings.TrimSpace(dm.Title) == "" {
			dm.Title = dm.Peer.Name
		}
		out = append(out, dm)
	}
	return out, nil
}

// Contacts calls GET /v1/contacts.
func (c *Client) Contacts(ctx context.Context) ([]Contact, error) {
	var resp ContactsResponse
	if err := c.do(ctx, http.MethodGet, "/contacts", nil, nil, &resp); err != nil {
		return nil, err
	}
	out := make([]Contact, 0, len(resp.Contacts))
	for _, contact := range resp.Contacts {
		handle, err := ValidateContactHandle(contact.Handle)
		if err != nil {
			continue
		}
		contact.Handle = handle
		if strings.TrimSpace(contact.Name) == "" {
			contact.Name = handle
		}
		out = append(out, contact)
	}
	return out, nil
}

// OpenDM calls POST /v1/dms. It never retries automatically.
func (c *Client) OpenDM(ctx context.Context, handle string) (DM, error) {
	clean, err := ValidateContactHandle(handle)
	if err != nil {
		return DM{}, err
	}
	var dm DM
	if err := c.do(ctx, http.MethodPost, "/dms", nil, OpenDMRequest{Handle: clean}, &dm); err != nil {
		return DM{}, err
	}
	if err := ValidateGroupID(dm.ID); err != nil {
		return DM{}, fmt.Errorf("mobilechat: POST /v1/dms: invalid conversation: %w", err)
	}
	if err := ValidateTopicID(dm.TopicID); err != nil {
		return DM{}, fmt.Errorf("mobilechat: POST /v1/dms: invalid topic: %w", err)
	}
	peer, err := ValidateContactHandle(dm.Peer.Handle)
	if err != nil {
		return DM{}, fmt.Errorf("mobilechat: POST /v1/dms: invalid peer: %w", err)
	}
	dm.Peer.Handle = peer
	if strings.TrimSpace(dm.Peer.Name) == "" {
		dm.Peer.Name = peer
	}
	if strings.TrimSpace(dm.Title) == "" {
		dm.Title = dm.Peer.Name
	}
	return dm, nil
}

// Topics calls GET /v1/topics?group_id=.
func (c *Client) Topics(ctx context.Context, groupID string) ([]Topic, error) {
	if err := ValidateGroupID(groupID); err != nil {
		return nil, err
	}
	q := url.Values{"group_id": {groupID}}
	var resp TopicsResponse
	if err := c.do(ctx, http.MethodGet, "/topics", q, nil, &resp); err != nil {
		return nil, err
	}
	topics := make([]Topic, 0, len(resp.Topics))
	for _, t := range resp.Topics {
		if err := ValidateTopicID(t.ID); err != nil {
			return nil, fmt.Errorf("mobilechat: GET /v1/topics: invalid topic: %w", err)
		}
		topics = append(topics, t)
	}
	return topics, nil
}

// CreateTopic calls POST /v1/topics. The caller must not retry automatically.
func (c *Client) CreateTopic(ctx context.Context, groupID, title string) (Topic, error) {
	if err := ValidateGroupID(groupID); err != nil {
		return Topic{}, err
	}
	cleanTitle, err := ValidateTopicTitle(title)
	if err != nil {
		return Topic{}, err
	}
	req := CreateTopicRequest{GroupID: groupID, Title: cleanTitle}
	var topic Topic
	if err := c.do(ctx, http.MethodPost, "/topics", nil, req, &topic); err != nil {
		return Topic{}, err
	}
	if err := ValidateTopicID(topic.ID); err != nil {
		return Topic{}, fmt.Errorf("mobilechat: POST /v1/topics: invalid topic: %w", err)
	}
	if topic.Title == "" {
		topic.Title = cleanTitle
	}
	return topic, nil
}

// Messages calls GET /v1/messages. before <= 0 omits the cursor and fetches
// the latest 50 messages in ascending ID order.
func (c *Client) Messages(ctx context.Context, groupID, topicID string, before int64) (MessagesResponse, error) {
	if err := ValidateGroupID(groupID); err != nil {
		return MessagesResponse{}, err
	}
	if err := ValidateTopicID(topicID); err != nil {
		return MessagesResponse{}, err
	}
	q := url.Values{"group_id": {groupID}, "topic_id": {topicID}}
	if before > 0 {
		q.Set("before", strconv.FormatInt(before, 10))
	}
	var resp MessagesResponse
	if err := c.do(ctx, http.MethodGet, "/messages", q, nil, &resp); err != nil {
		return MessagesResponse{}, err
	}
	messages := make([]Message, 0, len(resp.Messages))
	for _, m := range resp.Messages {
		if m.ID <= 0 {
			return MessagesResponse{}, errors.New("mobilechat: GET /v1/messages: message id must be positive")
		}
		if !ValidKind(m.Kind) {
			return MessagesResponse{}, fmt.Errorf("mobilechat: GET /v1/messages: unknown message kind %q", m.Kind)
		}
		if !ValidStatus(m.Status) {
			return MessagesResponse{}, fmt.Errorf("mobilechat: GET /v1/messages: unknown message status %q", m.Status)
		}
		messages = append(messages, m)
	}
	resp.Messages = messages
	return resp, nil
}

// SendMessage calls POST /v1/messages. It performs exactly one request on
// failure; retrying a write is the user's decision.
func (c *Client) SendMessage(ctx context.Context, groupID, topicID, text string) error {
	if err := ValidateGroupID(groupID); err != nil {
		return err
	}
	if err := ValidateTopicID(topicID); err != nil {
		return err
	}
	cleanText, err := ValidateMessageText(text)
	if err != nil {
		return err
	}
	req := SendMessageRequest{GroupID: groupID, TopicID: topicID, Text: cleanText}
	var resp OKResponse
	if err := c.do(ctx, http.MethodPost, "/messages", nil, req, &resp); err != nil {
		return err
	}
	if !resp.OK {
		return errors.New("mobilechat: POST /v1/messages: bridge did not confirm the message")
	}
	return nil
}

// do performs one request and decodes the JSON response. Error text never
// contains the bearer token.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any, out any) error {
	u := url.URL{Scheme: "http", Host: c.endpoint.addr, Path: apiPrefix + path}
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}
	var reqBody io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("mobilechat: encode %s %s: %w", method, apiPrefix+path, err)
		}
		reqBody = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), reqBody)
	if err != nil {
		return fmt.Errorf("mobilechat: build %s %s: %w", method, apiPrefix+path, err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("mobilechat: %s %s: %w", method, apiPrefix+path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return c.responseError(resp, method, path)
	}
	data, err := readLimited(resp.Body, MaxResponseBytes)
	if err != nil {
		return fmt.Errorf("mobilechat: %s %s: %w", method, apiPrefix+path, err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("mobilechat: %s %s: invalid JSON response", method, apiPrefix+path)
	}
	return nil
}

func (c *Client) responseError(resp *http.Response, method, path string) error {
	apiErr := &APIError{StatusCode: resp.StatusCode}
	// Never follow or inspect redirect targets; report a safe error.
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		apiErr.Message = "redirect rejected"
		return apiErr
	}
	data, err := readLimited(resp.Body, MaxErrorBodyBytes)
	if err == nil {
		var body ErrorResponse
		if json.Unmarshal(data, &body) == nil {
			apiErr.Message = c.sanitize(body.Error)
		}
	}
	if apiErr.Message == "" {
		apiErr.Message = fmt.Sprintf("request failed (HTTP %d)", resp.StatusCode)
	}
	return apiErr
}

// sanitize makes untrusted error text safe for display and guarantees the
// bearer token never appears in it.
func (c *Client) sanitize(s string) string {
	return sanitizeWithSecret(s, c.token)
}

func sanitizeWithSecret(s, secret string) string {
	if secret != "" {
		s = strings.ReplaceAll(s, secret, "***")
	}
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r == '\r' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > MaxDisplayErrorRune {
		runes := []rune(s)
		s = strings.TrimSpace(string(runes[:MaxDisplayErrorRune])) + "…"
	}
	return s
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, errors.New("response too large")
	}
	return data, nil
}
