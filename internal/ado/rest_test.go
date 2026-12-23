package ado

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testOrg     = "https://dev.azure.com/o"
	secretToken = "s3cret"
)

type answer struct {
	status int
	body   string
	header map[string]string
	err    error
	hook   func()
}

// fakeServer answers HTTP requests by a substring of "METHOD url"; several answers for a key are used in turn.
type fakeServer struct {
	mu      sync.Mutex
	answers map[string][]answer
	calls   []string
	tokens  []string
	bodies  []string
}

type failingBody struct{}

func (failingBody) Read([]byte) (int, error) { return 0, errors.New("connection reset") }
func (failingBody) Close() error             { return nil }

func (s *fakeServer) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	call := r.Method + " " + r.URL.String()
	body, _ := io.ReadAll(r.Body)
	s.calls = append(s.calls, call)
	s.tokens = append(s.tokens, r.Header.Get("Authorization"))
	s.bodies = append(s.bodies, string(body))
	for key, list := range s.answers {
		if !strings.Contains(call, key) {
			continue
		}
		a := list[0]
		if len(list) > 1 {
			s.answers[key] = list[1:]
		}
		if a.hook != nil {
			a.hook()
		}
		if a.err != nil {
			return nil, a.err
		}
		resp := &http.Response{StatusCode: a.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(a.body)), Request: r}
		if a.body == "<broken>" {
			resp.Body = failingBody{}
		}
		for k, v := range a.header {
			resp.Header.Set(k, v)
		}
		return resp, nil
	}
	return nil, errors.New("unexpected request: " + call)
}

func ok(body string) []answer { return []answer{{status: http.StatusOK, body: body}} }

// tokenRunner is a fakeRunner whose token command returns token1, token2, ...
type tokenRunner struct {
	fakeRunner
	issued   int
	lifetime time.Duration
}

func (r *tokenRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	if len(args) > 1 && args[1] == "get-access-token" {
		r.issued++
		return fmt.Appendf(nil, `{"accessToken":"%s%d","expires_on":%d}`, secretToken, r.issued, time.Now().Add(r.lifetime).Unix()), nil
	}
	return r.fakeRunner.Run(ctx, args...)
}

// restSetup returns a client that reads from the given answers, and falls back to the given az output.
func restSetup(answers map[string][]answer, az map[string]string) (*Client, *fakeServer, *tokenRunner) {
	runner := &tokenRunner{fakeRunner: fakeRunner{responses: az}, lifetime: time.Hour}
	server := &fakeServer{answers: answers}
	c := NewClient(runner, testOrg, "Demo")
	c.EnableREST()
	c.rest.http.Transport = server
	return c, server, runner
}

func restPR() PR {
	pr := PR{ID: 9, MergeStatus: "conflicts", Repository: Repository{ID: "r1"}}
	pr.Repository.Project.ID, pr.Repository.Project.Name = "pid", "Demo"
	return pr
}

func wrap(items string) string { return `{"count":1,"value":` + items + `}` }

func TestDetailsAreTheSameOverRESTAndAz(t *testing.T) {
	c, server, runner := restSetup(map[string][]answer{
		"/policy/evaluations": ok(wrap(policiesJSON)), "/threads": ok(threadsJSON), "/conflicts": ok(conflictsJSON),
	}, nil)
	got := c.Details(context.Background(), restPR())
	az := &fakeRunner{responses: map[string]string{"policy list": policiesJSON, "pullRequestThreads": threadsJSON, "pullRequestConflicts": conflictsJSON}}
	want := NewClient(az, testOrg, "Demo").Details(context.Background(), restPR())
	if got.Err != nil || len(got.Policies) != 2 || !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	if runner.issued != 1 || len(runner.calls) != 0 {
		t.Fatalf("one token and no other az call expected: %d %v", runner.issued, runner.calls)
	}
	all := strings.Join(server.calls, "\n")
	for _, w := range []string{
		"GET https://dev.azure.com/o/pid/_apis/policy/evaluations?api-version=7.1-preview.1&artifactId=vstfs%3A%2F%2F%2FCodeReview%2FCodeReviewId%2Fpid%2F9",
		"GET https://dev.azure.com/o/Demo/_apis/git/repositories/r1/pullRequests/9/threads?api-version=7.1",
		"GET https://dev.azure.com/o/Demo/_apis/git/repositories/r1/pullRequests/9/conflicts?api-version=7.1",
	} {
		if !strings.Contains(all, w) {
			t.Errorf("missing %s in\n%s", w, all)
		}
	}
	if server.tokens[0] != "Bearer "+secretToken+"1" {
		t.Fatalf("authorization = %q", server.tokens[0])
	}
}

func TestPoliciesWithoutAProjectIDUseAz(t *testing.T) {
	c, server, _ := restSetup(nil, map[string]string{"policy list --id 9": policiesJSON})
	if ps, err := c.Policies(context.Background(), PR{ID: 9}); err != nil || len(ps) != 2 || len(server.calls) != 0 {
		t.Fatalf("%v %v %v", ps, err, server.calls)
	}
}

func threadsOver(t *testing.T, ctx context.Context, answers []answer) (*Client, *fakeServer, *tokenRunner, []Thread, error) {
	t.Helper()
	c, server, runner := restSetup(map[string][]answer{"/threads": answers}, map[string]string{"pullRequestThreads": threadsJSON})
	ts, err := c.Threads(ctx, restPR())
	return c, server, runner, ts, err
}

func TestARefusedTokenIsRenewedOnce(t *testing.T) {
	_, server, runner, ts, err := threadsOver(t, context.Background(), []answer{{status: 401}, {status: 200, body: threadsJSON}})
	if err != nil || len(ts) != 3 || runner.issued != 2 || len(runner.calls) != 0 {
		t.Fatalf("%v %v issued=%d az=%v", ts, err, runner.issued, runner.calls)
	}
	if server.tokens[1] != "Bearer "+secretToken+"2" {
		t.Fatalf("the new token must be used: %v", server.tokens)
	}
}

func TestARefusedSignInSwitchesToAzForGood(t *testing.T) {
	for name, a := range map[string]answer{
		"401":      {status: 401},
		"203":      {status: 203, body: "<html>"},
		"redirect": {status: 302, header: map[string]string{"Location": "https://evil.example/signin"}},
	} {
		t.Run(name, func(t *testing.T) {
			c, server, runner, ts, err := threadsOver(t, context.Background(), []answer{a})
			if err != nil || len(ts) != 3 || len(server.calls) != 2 || len(runner.calls) != 1 {
				t.Fatalf("%v %v http=%v az=%v", ts, err, server.calls, runner.calls)
			}
			for _, call := range server.calls {
				if strings.Contains(call, "evil") {
					t.Fatalf("a redirect must not be followed: %v", server.calls)
				}
			}
			if _, err := c.Threads(context.Background(), restPR()); err != nil || len(server.calls) != 2 || runner.issued != 2 {
				t.Fatalf("later reads must go straight to az: %v %v", err, server.calls)
			}
		})
	}
}

func TestNoUsableTokenSwitchesToAz(t *testing.T) {
	for name, token := range map[string]string{"empty": `{}`, "no json": `nope ` + secretToken} {
		f := &fakeRunner{responses: map[string]string{"get-access-token": token, "pullRequestThreads": threadsJSON}}
		c := NewClient(f, testOrg, "Demo")
		c.EnableREST()
		for range 2 {
			if ts, err := c.Threads(context.Background(), restPR()); err != nil || len(ts) != 3 {
				t.Fatalf("%s: %v %v", name, ts, err)
			}
		}
		if len(f.calls) != 3 { // one token attempt, two reads
			t.Fatalf("%s: %v", name, f.calls)
		}
	}
	f := &fakeRunner{errs: map[string]error{"get-access-token": errors.New("run az login")}, responses: map[string]string{"pullRequestThreads": threadsJSON}}
	c := NewClient(f, testOrg, "Demo")
	c.EnableREST()
	if ts, err := c.Threads(context.Background(), restPR()); err != nil || len(ts) != 3 {
		t.Fatalf("%v %v", ts, err)
	}
}

func TestATokenAboutToExpireIsRenewed(t *testing.T) {
	c, _, runner := restSetup(map[string][]answer{"/threads": ok(threadsJSON)}, nil)
	runner.lifetime = tokenMargin - time.Minute
	for range 2 {
		if _, err := c.Threads(context.Background(), restPR()); err != nil {
			t.Fatal(err)
		}
	}
	if runner.issued != 2 {
		t.Fatalf("issued %d", runner.issued)
	}
}

func TestConnectionErrorsFallBackForThatReadOnly(t *testing.T) {
	for name, a := range map[string]answer{"no connection": {err: errors.New("dial tcp: refused")}, "cut off": {status: 200, body: "<broken>"}} {
		t.Run(name, func(t *testing.T) {
			c, server, runner, ts, err := threadsOver(t, context.Background(), []answer{a, {status: 200, body: threadsJSON}})
			if err != nil || len(ts) != 3 || len(runner.calls) != 1 {
				t.Fatalf("%v %v %v", ts, err, runner.calls)
			}
			if _, err := c.Threads(context.Background(), restPR()); err != nil || len(runner.calls) != 1 || len(server.calls) != 2 {
				t.Fatalf("the next read must use REST again: %v %v", err, runner.calls)
			}
		})
	}
}

func TestServerErrorsAreFinalAndNeverShowTheToken(t *testing.T) {
	for name, tc := range map[string]struct {
		a    answer
		want string
	}{
		"message":    {answer{status: 404, body: `{"message":"TF401180: not found"}`}, "TF401180: not found (HTTP 404)"},
		"no message": {answer{status: 500, body: "oops"}, "Internal Server Error (HTTP 500)"},
		"bad json":   {answer{status: 200, body: "nope"}, "decoding answer"},
		"late 429":   {answer{status: 429, header: map[string]string{"Retry-After": "3600"}}, "Too Many Requests (HTTP 429)"},
		"plain 429":  {answer{status: 429}, "Too Many Requests (HTTP 429)"},
	} {
		t.Run(name, func(t *testing.T) {
			_, server, runner, _, err := threadsOver(t, context.Background(), []answer{tc.a})
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "git/repositories/r1/pullRequests/9/threads") {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if strings.Contains(err.Error(), secretToken) || len(runner.calls) != 0 || len(server.calls) != 1 {
				t.Fatalf("err=%v az=%v http=%v", err, runner.calls, server.calls)
			}
		})
	}
}

func TestThrottledReadsWaitAsLongAsTheServerAsks(t *testing.T) {
	slow := answer{status: 429, header: map[string]string{"Retry-After": "1"}}
	start := time.Now()
	_, server, _, ts, err := threadsOver(t, context.Background(), []answer{slow, {status: 200, body: threadsJSON}})
	if err != nil || len(ts) != 3 || len(server.calls) != 2 || time.Since(start) < time.Second {
		t.Fatalf("%v %v after %v", ts, err, time.Since(start))
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	slow = answer{status: 503, header: map[string]string{"Retry-After": "30"}, hook: func() { time.AfterFunc(20*time.Millisecond, cancel) }}
	if _, _, runner, _, err := threadsOver(t, ctx, []answer{slow}); !errors.Is(err, context.Canceled) || len(runner.calls) != 0 {
		t.Fatalf("waiting must be cancellable: %v", err)
	}
}

func TestACancelledReadNeverStartsAz(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	_, _, runner, _, err := threadsOver(t, ctx, []answer{{err: errors.New("aborted"), hook: cancel}})
	if !errors.Is(err, context.Canceled) || len(runner.calls) != 0 {
		t.Fatalf("%v %v", err, runner.calls)
	}
}

func TestWaitingForTheTokenOrAFallbackSlotIsCancellable(t *testing.T) {
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	c, _, runner := restSetup(nil, nil)
	c.rest.lock <- struct{}{} // another read is fetching the token
	if _, err := c.rest.accessToken(gone, ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := c.rest.disable(gone); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	c.rest = nil
	for range maxFallbackRuns {
		c.fallbacks <- struct{}{}
	}
	if _, err := c.Threads(gone, restPR()); !errors.Is(err, context.Canceled) || len(runner.calls) != 0 {
		t.Fatalf("%v %v", err, runner.calls)
	}
}

func TestACancelledTokenRequestDoesNotTurnRESTOff(t *testing.T) {
	c, _, runner := restSetup(map[string][]answer{"/threads": ok(threadsJSON)}, nil)
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	c.rest.run = &fakeRunner{errs: map[string]error{"get-access-token": errors.New("signal: killed")}}
	for c.rest.token == "" { // select picks at random between the free lock and the cancelled context
		_, err := c.rest.accessToken(gone, "")
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if len(c.rest.run.(*fakeRunner).calls) > 0 {
			break
		}
	}
	c.rest.run = runner
	if ts, err := c.Threads(context.Background(), restPR()); err != nil || len(ts) != 3 {
		t.Fatalf("%v %v", ts, err)
	}
}

func TestTheTokenIsOnlySentToAzureDevOps(t *testing.T) {
	for org, want := range map[string]bool{
		"https://dev.azure.com/o": true, "https://DEV.azure.com/o/": true, "https://o.visualstudio.com": true,
		"http://dev.azure.com/o": false, "https://dev.azure.com.evil.example/o": false, "https://evilvisualstudio.com": false,
		"https://u@dev.azure.com/o": false, "https://dev.azure.com:8443/o": false, "https://tfs.local/o": false, "": false, "://": false,
	} {
		if got := trustedOrg(org); got != want {
			t.Errorf("%q: %v, want %v", org, got, want)
		}
	}
	c, server, runner := restSetup(nil, map[string]string{"pullRequestThreads": threadsJSON})
	c.Org = "https://tfs.local/o"
	if _, err := c.Threads(context.Background(), restPR()); err != nil || runner.issued != 0 || len(server.calls) != 0 {
		t.Fatalf("%v issued=%d %v", err, runner.issued, server.calls)
	}
	if _, err := c.rest.send(context.Background(), "://", "t", nil); err == nil {
		t.Fatal("an invalid URL must be an error")
	}
}

func TestTheOrganizationDefaultsToTheAzOne(t *testing.T) {
	c, server, runner := restSetup(map[string][]answer{"/threads": ok(threadsJSON)},
		map[string]string{"devops configure": "[defaults]\norganization = https://dev.azure.com/cfg/\nproject = P\n"})
	c.Org = ""
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	c.configured(gone) // cancelled: must be read again
	for range 2 {
		if _, err := c.Threads(context.Background(), restPR()); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.HasPrefix(server.calls[0], "GET https://dev.azure.com/cfg/Demo/_apis/") || len(runner.calls) != 2 {
		t.Fatalf("%v %v", server.calls, runner.calls)
	}
}
