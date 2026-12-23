package ado

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	adoResourceID   = "499b84ac-1321-427f-aa17-267ca6975798" // Azure DevOps, for access tokens
	restVersion     = "7.1"
	tokenMargin     = 5 * time.Minute  // a token is renewed this long before it expires
	maxRetryWait    = 30 * time.Second // the longest Retry-After that is waited for
	maxFallbackRuns = 6                // az processes that stand in for REST reads at the same time
)

// errUnavailable marks a read that REST could not answer for a reason az may not share (no usable sign-in, unknown
// host, no connection), so it is worth asking az instead. An answer from the server, even an error, is final.
var errUnavailable = errors.New("REST is not available")

// request is a read that changes nothing on the server, described once for REST and once for az.
type request struct {
	org   string        // organization URL; empty for the client's own
	path  []string      // URL segments after the organization; nil when only az can answer
	query neturl.Values // api-version is added when missing
	body  []byte        // sent as a POST when set (previews and searches), else the request is a GET
	az    func(ctx context.Context, out any) error
}

// list decodes both list shapes: REST wraps the items in {"value": [...]}, az commands print the bare array.
type list[T any] []T

func (l *list[T]) UnmarshalJSON(raw []byte) error {
	if bytes.HasPrefix(raw, []byte("{")) {
		var wrapped struct {
			Value []T `json:"value"`
		}
		err := json.Unmarshal(raw, &wrapped)
		*l = wrapped.Value
		return err
	}
	return json.Unmarshal(raw, (*[]T)(l))
}

// restClient sends reads straight to Azure DevOps with a token from `az account get-access-token`. The token is
// kept in memory only, and is sent to Azure DevOps hosts only.
type restClient struct {
	run  Runner
	http *http.Client
	now  func() time.Time

	lock    chan struct{} // held while the fields below are used; a channel, so that waiting can be cancelled
	token   string
	expires time.Time
	off     bool // sign-in does not work: every read goes to az
}

func newRESTClient(run Runner) *restClient {
	return &restClient{
		run: run,
		http: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse // a redirect leads to the sign-in page, never to data
		}},
		now:  time.Now,
		lock: make(chan struct{}, 1),
	}
}

// EnableREST makes the client read over HTTPS and use az only for changes, for sign-in and when REST is unavailable.
func (c *Client) EnableREST() { c.rest = newRESTClient(c.run) }

// read answers a request over REST, or through az when REST is off or unavailable.
func (c *Client) read(ctx context.Context, out any, r request) error {
	if c.rest != nil && r.complete() {
		if r.org == "" {
			r.org = c.organization(ctx)
		}
		err := c.rest.do(ctx, r, out)
		if !errors.Is(err, errUnavailable) {
			return err
		}
	}
	select {
	case c.fallbacks <- struct{}{}:
		defer func() { <-c.fallbacks }()
	case <-ctx.Done():
		return ctx.Err()
	}
	return r.az(ctx, out)
}

// azCommand is the az side of a request: one command whose output is decoded.
func (c *Client) azCommand(args ...string) func(ctx context.Context, out any) error {
	return func(ctx context.Context, out any) error { return c.getJSON(ctx, out, args...) }
}

// trustedOrg reports whether the token may be sent to an organization URL.
func trustedOrg(org string) bool {
	u, err := neturl.Parse(org)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "dev.azure.com" || strings.HasSuffix(host, ".visualstudio.com")
}

// complete reports whether REST can express the read: every part of the address must be known.
func (r request) complete() bool { return len(r.path) > 0 && !slices.Contains(r.path, "") }

func (r request) url() string {
	var b strings.Builder
	b.WriteString(strings.TrimRight(r.org, "/"))
	for _, segment := range r.path {
		b.WriteString("/" + neturl.PathEscape(segment))
	}
	query := neturl.Values{"api-version": {restVersion}}
	for k, v := range r.query {
		query[k] = v
	}
	return b.String() + "?" + query.Encode()
}

func (r *restClient) do(ctx context.Context, req request, out any) error {
	if !trustedOrg(req.org) {
		return errUnavailable
	}
	resp, err := r.signedIn(ctx, req.url(), req.body)
	if err != nil {
		return err
	}
	if resp.status == http.StatusNoContent {
		return nil // there is nothing yet, e.g. no timeline for a queued build
	}
	if resp.status != http.StatusOK {
		return resp.failure(req)
	}
	if err := json.Unmarshal(resp.body, out); err != nil {
		return fmt.Errorf("%s: decoding answer: %w", req.name(), err)
	}
	return nil
}

// signedIn sends a request, once more with a new token when the first one is refused.
func (r *restClient) signedIn(ctx context.Context, url string, body []byte) (response, error) {
	refused := ""
	for range 2 {
		token, err := r.accessToken(ctx, refused)
		if err != nil {
			return response{}, err
		}
		resp, err := r.sendPatiently(ctx, url, token, body)
		if err != nil || !resp.signInRefused() {
			return resp, err
		}
		refused = token
	}
	return response{}, r.disable(ctx)
}

// sendPatiently sends a request, once more after the wait the server asks for when it is throttling.
func (r *restClient) sendPatiently(ctx context.Context, url, token string, body []byte) (response, error) {
	resp, err := r.send(ctx, url, token, body)
	if err != nil || !resp.throttled() {
		return resp, err
	}
	select {
	case <-time.After(resp.retryAfter):
	case <-ctx.Done():
		return response{}, ctx.Err()
	}
	return r.send(ctx, url, token, body)
}

func (r *restClient) send(ctx context.Context, url, token string, body []byte) (response, error) {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return response{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.http.Do(req)
	if err != nil {
		return response{}, unavailable(ctx, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return response{}, unavailable(ctx, err)
	}
	seconds, _ := strconv.Atoi(resp.Header.Get("Retry-After")) // absent or a date: 0, not retried
	return response{status: resp.StatusCode, body: raw, retryAfter: time.Duration(seconds) * time.Second}, nil
}

// unavailable wraps a connection error, unless the caller gave up: then az must not be started either.
func unavailable(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%w: %w", errUnavailable, err)
}

func (r *restClient) acquire(ctx context.Context) error {
	select {
	case r.lock <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *restClient) release() { <-r.lock }

// accessToken returns the cached token, or a new one when it is about to expire or is the one the server refused.
// Concurrent callers wait for a single az call.
func (r *restClient) accessToken(ctx context.Context, refused string) (string, error) {
	if err := r.acquire(ctx); err != nil {
		return "", err
	}
	defer r.release()
	if r.off {
		return "", errUnavailable
	}
	if r.token != "" && r.token != refused && r.now().Add(tokenMargin).Before(r.expires) {
		return r.token, nil
	}
	raw, err := r.run.Run(ctx, "account", "get-access-token", "--resource", adoResourceID)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	var answer struct {
		AccessToken string `json:"accessToken"`
		ExpiresOn   int64  `json:"expires_on"`
	}
	// the decoding error is dropped on purpose: it could quote the token
	if err != nil || json.Unmarshal(raw, &answer) != nil || answer.AccessToken == "" {
		r.off = true
		return "", errUnavailable
	}
	r.token, r.expires = answer.AccessToken, time.Unix(answer.ExpiresOn, 0)
	return r.token, nil
}

// disable sends every later read to az: the organization does not accept the token (e.g. a PAT-only login).
func (r *restClient) disable(ctx context.Context) error {
	if err := r.acquire(ctx); err != nil {
		return err
	}
	defer r.release()
	r.off, r.token = true, ""
	return errUnavailable
}

type response struct {
	status     int
	body       []byte
	retryAfter time.Duration
}

// signInRefused reports whether the server did not accept the token: it answers with 401, or with its sign-in page.
func (r response) signInRefused() bool {
	switch r.status {
	case http.StatusUnauthorized, http.StatusFound, http.StatusNonAuthoritativeInfo:
		return true
	}
	return false
}

func (r response) throttled() bool {
	return (r.status == http.StatusTooManyRequests || r.status == http.StatusServiceUnavailable) &&
		r.retryAfter > 0 && r.retryAfter <= maxRetryWait
}

func (r response) failure(req request) error {
	var answer struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(r.body, &answer) != nil || answer.Message == "" {
		answer.Message = http.StatusText(r.status)
	}
	return fmt.Errorf("%s: %s (HTTP %d)", req.name(), answer.Message, r.status)
}

// name identifies a request in errors, e.g. "git/repositories/<id>/pullRequests/7/threads".
func (r request) name() string {
	_, resource, _ := strings.Cut(strings.Join(r.path, "/"), "_apis/")
	return resource
}
