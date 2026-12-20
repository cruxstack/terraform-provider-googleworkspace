// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package workspace

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"
)

// googleError builds the error the generated clients return for a response.
func googleError(t *testing.T, status int, body string, header http.Header) error {
	t.Helper()
	if header == nil {
		header = http.Header{}
	}
	resp := &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}
	err := googleapi.CheckResponse(resp)
	if err == nil {
		t.Fatal("expected an error")
	}
	return err
}

func TestClassify(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		kind     Kind
		reason   string
		consumer string
	}{
		{"scope via ErrorInfo", 403, `{"error":{"code":403,"message":"Request had insufficient authentication scopes.","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"ACCESS_TOKEN_SCOPE_INSUFFICIENT","domain":"googleapis.com"}]}}`, KindScope, "ACCESS_TOKEN_SCOPE_INSUFFICIENT", ""},
		{"scope via legacy reason", 403, `{"error":{"code":403,"message":"Insufficient Permission","errors":[{"reason":"insufficientPermissions","message":"Insufficient Permission"}]}}`, KindScope, "insufficientPermissions", ""},
		{"service disabled", 403, `{"error":{"code":403,"message":"Cloud Identity API has not been used in project 123 before or it is disabled.","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"SERVICE_DISABLED","metadata":{"consumer":"projects/123"}}]}}`, KindServiceDisabled, "SERVICE_DISABLED", "projects/123"},
		{"service disabled legacy", 403, `{"error":{"code":403,"message":"Admin SDK API has not been used in project 987 before or it is disabled.","errors":[{"reason":"accessNotConfigured"}]}}`, KindServiceDisabled, "accessNotConfigured", "projects/987"},
		{"privilege", 403, `{"error":{"code":403,"message":"Not Authorized to access this resource/api","errors":[{"reason":"forbidden"}]}}`, KindForbidden, "forbidden", ""},
		{"user project denied", 403, `{"error":{"code":403,"message":"Caller does not have required permission to use project x.","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"USER_PROJECT_DENIED"}]}}`, KindUserProjectDenied, "USER_PROJECT_DENIED", ""},
		{"rate limit 403", 403, `{"error":{"code":403,"message":"Quota exceeded","errors":[{"reason":"userRateLimitExceeded"}]}}`, KindRateLimited, "userRateLimitExceeded", ""},
		{"rate limit 429", 429, `{"error":{"code":429,"message":"Too many requests"}}`, KindRateLimited, "", ""},
		{"unauthenticated", 401, `{"error":{"code":401,"message":"Login Required."}}`, KindUnauthenticated, "", ""},
		{"not found", 404, `{"error":{"code":404,"message":"Resource Not Found: groupKey","errors":[{"reason":"notFound"}]}}`, KindNotFound, "notFound", ""},
		{"duplicate", 409, `{"error":{"code":409,"message":"Entity already exists.","errors":[{"reason":"duplicate"}]}}`, KindConflict, "duplicate", ""},
		{"precondition", 412, `{"error":{"code":412,"message":"Precondition Failed","errors":[{"reason":"conditionNotMet"}]}}`, KindPrecondition, "conditionNotMet", ""},
		{"invalid", 400, `{"error":{"code":400,"message":"Invalid Input","errors":[{"reason":"invalid"}]}}`, KindInvalid, "invalid", ""},
		{"backend", 503, `{"error":{"code":503,"message":"Backend Error","errors":[{"reason":"backendError"}]}}`, KindServer, "backendError", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var e *Error
			if !errors.As(Classify(OpGroupGet, googleError(t, tc.status, tc.body, nil)), &e) {
				t.Fatal("not an *Error")
			}
			if e.Kind != tc.kind || e.Reason != tc.reason || e.Consumer != tc.consumer {
				t.Errorf("got kind %s reason %q consumer %q; want %s %q %q", e.Kind, e.Reason, e.Consumer, tc.kind, tc.reason, tc.consumer)
			}
		})
	}
	if Classify(OpGroupGet, nil) != nil {
		t.Error("nil should classify as nil")
	}
	if KindOf(Classify(OpGroupGet, context.DeadlineExceeded)) != KindTimeout {
		t.Error("deadline should be a timeout")
	}
	h := http.Header{"Retry-After": {"7"}}
	var e *Error
	errors.As(Classify(OpGroupGet, googleError(t, 429, `{"error":{"code":429}}`, h)), &e)
	if e.RetryAfter != 7*time.Second {
		t.Errorf("Retry-After = %s", e.RetryAfter)
	}
}

func testClient() *Client {
	fast := Backoff{Base: time.Microsecond, Max: time.Millisecond}
	return &Client{backoff: fast, pollBackoff: fast}
}

func TestCallRetries(t *testing.T) {
	c := testClient()
	ctx := context.Background()
	calls := 0
	err := c.Call(ctx, OpGroupGet, Idempotent, func(context.Context) error {
		calls++
		if calls < 3 {
			return googleError(t, 503, `{"error":{"code":503,"message":"Backend Error"}}`, nil)
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("err %v after %d calls", err, calls)
	}

	calls = 0
	err = c.Call(ctx, OpGroupGet, Idempotent, func(context.Context) error {
		calls++
		return googleError(t, 404, `{"error":{"code":404,"message":"nope"}}`, nil)
	})
	if !IsNotFound(err) || calls != 1 {
		t.Fatalf("404 must not be retried: err %v, %d calls", err, calls)
	}

	calls = 0
	err = c.Call(ctx, OpGroupGet, Idempotent, func(context.Context) error {
		calls++
		return googleError(t, 401, `{"error":{"code":401,"message":"Login Required."}}`, nil)
	})
	if KindOf(err) != KindUnauthenticated || calls != 1 {
		t.Fatalf("401 must not be retried: err %v, %d calls", err, calls)
	}
}

func TestCallInsertAmbiguity(t *testing.T) {
	c := testClient()
	calls := 0
	err := c.Call(context.Background(), OpGroupInsert, Insert, func(context.Context) error {
		calls++
		if calls == 1 {
			return googleError(t, 503, `{"error":{"code":503,"message":"Backend Error"}}`, nil)
		}
		return googleError(t, 409, `{"error":{"code":409,"message":"Entity already exists."}}`, nil)
	})
	var e *Error
	if !errors.As(err, &e) || !e.Ambiguous || e.Kind != KindConflict {
		t.Fatalf("want an ambiguous conflict, got %v", err)
	}

	err = c.Call(context.Background(), OpGroupInsert, Insert, func(context.Context) error {
		return googleError(t, 409, `{"error":{"code":409,"message":"Entity already exists."}}`, nil)
	})
	if !errors.As(err, &e) || e.Ambiguous {
		t.Fatalf("a first-attempt 409 is a real conflict, got %v", err)
	}
}

func TestCallStopsAtDeadline(t *testing.T) {
	c := &Client{backoff: Backoff{Base: 50 * time.Millisecond, Max: 50 * time.Millisecond}}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := c.Call(ctx, OpGroupGet, Idempotent, func(context.Context) error {
		return googleError(t, 429, `{"error":{"code":429}}`, nil)
	})
	if KindOf(err) != KindRateLimited {
		t.Fatalf("want the last API error, got %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("retry ignored the deadline")
	}
}

func TestPollAndWriteLag(t *testing.T) {
	c := testClient()
	ctx := context.Background()
	notFound := Classify(OpGroupGet, googleError(t, 404, `{"error":{"code":404}}`, nil))
	n := 0
	err := c.Poll(ctx, func(context.Context) (bool, error) {
		n++
		if n < 4 {
			return false, notFound
		}
		return true, nil
	}, WriteLag())
	if err != nil || n != 4 {
		t.Fatalf("err %v after %d checks", err, n)
	}

	defer func(w time.Duration) { writeLagAuthWindow = w }(writeLagAuthWindow)
	writeLagAuthWindow = 30 * time.Millisecond
	lag := WriteLag()
	login := Classify(OpGroupGet, googleError(t, 401, `{"error":{"code":401,"message":"Login Required."}}`, nil))
	for i := range 10 {
		if !lag(login) {
			t.Fatalf("401 #%d inside the window should be tolerated", i+1)
		}
	}
	time.Sleep(40 * time.Millisecond)
	if lag(login) {
		t.Fatal("a 401 after the window should surface")
	}
	forbidden := Classify(OpGroupGet, googleError(t, 403, `{"error":{"code":403,"message":"Requires admin role"}}`, nil))
	if WriteLag()(forbidden) {
		t.Fatal("an unrelated 403 must surface")
	}
	ciMissing := Classify(OpCIGroupLookup, googleError(t, 403, `{"error":{"code":403,"message":"Error(2028): Permission denied for resource groups/x (or it may not exist)."}}`, nil))
	if !WriteLag()(ciMissing) {
		t.Fatal("Cloud Identity's 'may not exist' should be tolerated")
	}

	ctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	err = c.Poll(ctx, func(context.Context) (bool, error) { return false, nil }, nil)
	if !errors.Is(err, ErrNotConverged) {
		t.Fatalf("want ErrNotConverged, got %v", err)
	}
}

func TestBackoffBounds(t *testing.T) {
	b := Backoff{Base: time.Second, Max: 30 * time.Second}
	for attempt := range 40 {
		if d := b.delay(attempt); d < 0 || d > 30*time.Second {
			t.Fatalf("attempt %d: delay %s out of bounds", attempt, d)
		}
	}
}

func TestRedactQuery(t *testing.T) {
	got := redactQuery(url.Values{"access_token": {"secret"}, "type": {"all"}})
	if strings.Contains(got, "secret") || !strings.Contains(got, "type=all") {
		t.Fatalf("redactQuery = %q", got)
	}
}

func TestOpsTable(t *testing.T) {
	seen := map[string]bool{}
	for _, op := range AllOps() {
		if op.Method == "" || op.Action == "" || op.Privilege == "" || len(op.Scopes) == 0 {
			t.Errorf("incomplete op %+v", op)
		}
		if seen[op.Method] {
			t.Errorf("duplicate op %s", op.Method)
		}
		seen[op.Method] = true
		for _, s := range op.Scopes {
			if !strings.HasPrefix(s, scopePrefix) {
				t.Errorf("%s: scope %q lacks the URL prefix", op.Method, s)
			}
		}
	}
}

func serviceAccountKey(t *testing.T) string {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	b, _ := json.Marshal(map[string]string{
		"type": "service_account", "client_email": "tf@project.iam.gserviceaccount.com", "private_key": string(pemKey),
		"private_key_id": "1", "token_uri": "https://oauth2.googleapis.com/token", "project_id": "project", "quota_project_id": "billing-proj",
	})
	return string(b)
}

func TestResolveCredential(t *testing.T) {
	ctx := context.Background()
	key := serviceAccountKey(t)
	user := `{"type":"authorized_user","client_id":"x","client_secret":"y","refresh_token":"z"}`

	cases := []struct {
		name    string
		cfg     Config
		wantErr string
		check   func(t *testing.T, c *credential)
	}{
		{name: "token and credentials conflict", cfg: Config{AccessToken: "t", AccessTokenFrom: "a", Credentials: key, CredentialsFrom: "b"}, wantErr: "both set"},
		{name: "token alone", cfg: Config{AccessToken: "t", AccessTokenFrom: "env"}, check: func(t *testing.T, c *credential) {
			tok, err := c.ts.Token()
			if err != nil || tok.AccessToken != "t" {
				t.Errorf("token %v err %v", tok, err)
			}
		}},
		{name: "token ignores scopes", cfg: Config{AccessToken: "t", Scopes: []string{"x"}}, check: func(t *testing.T, c *credential) {
			if len(c.warnings) != 1 {
				t.Errorf("want one warning, got %v", c.warnings)
			}
		}},
		{name: "token with subject needs impersonation", cfg: Config{AccessToken: "t", ImpersonatedUserEmail: "a@example.com"}, wantErr: "impersonate_service_account"},
		{name: "user credentials can't delegate", cfg: Config{Credentials: user, CredentialsFrom: "env", ImpersonatedUserEmail: "a@example.com"}, wantErr: "needs a service account identity"},
		{name: "unsupported type", cfg: Config{Credentials: `{"type":"gdch_service_account"}`, CredentialsFrom: "env"}, wantErr: "supported types"},
		{name: "not json", cfg: Config{Credentials: "{not json", CredentialsFrom: "env"}, wantErr: "not valid JSON"},
		{name: "missing file", cfg: Config{Credentials: "/nonexistent/key.json", CredentialsFrom: "env"}, wantErr: "neither JSON nor the path of an existing file"},
		{name: "key with subject", cfg: Config{Credentials: key, CredentialsFrom: "env", ImpersonatedUserEmail: "admin@example.com"}, check: func(t *testing.T, c *credential) {
			if c.subject != "admin@example.com" || c.quotaProject != "billing-proj" {
				t.Errorf("subject %q quota %q", c.subject, c.quotaProject)
			}
		}},
		{name: "explicit quota project wins", cfg: Config{Credentials: key, CredentialsFrom: "env", QuotaProject: "mine"}, check: func(t *testing.T, c *credential) {
			if c.quotaProject != "mine" {
				t.Errorf("quota %q", c.quotaProject)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := resolveCredential(ctx, tc.cfg)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
				}
				if strings.Contains(err.Error(), "PRIVATE KEY") {
					t.Fatal("the error leaks the key")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.check != nil {
				tc.check(t, c)
			}
		})
	}
}

func TestTokenExchangeFailureIsNotRetried(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"unauthorized_client","error_description":"Client is unauthorized to retrieve access tokens using this method"}`))
	}))
	defer srv.Close()
	cfg := &oauth2.Config{Endpoint: oauth2.Endpoint{TokenURL: srv.URL}}
	ts := cfg.TokenSource(context.Background(), &oauth2.Token{RefreshToken: "r"})
	hc := &http.Client{Transport: &oauth2.Transport{Source: ts}}

	c := testClient()
	calls := 0
	err := c.Call(context.Background(), OpGroupInsert, Insert, func(ctx context.Context) error {
		calls++
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
		resp, err := hc.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		return err
	})
	var e *Error
	if !errors.As(err, &e) || e.Kind != KindTokenExchange || calls != 1 || e.Ambiguous {
		t.Fatalf("want one non-retried, unambiguous token exchange failure; got %v after %d calls", err, calls)
	}
	if e.Reason != "unauthorized_client" {
		t.Errorf("reason %q", e.Reason)
	}
}

func TestCredentialsNeverEchoed(t *testing.T) {
	ctx := context.Background()
	key := serviceAccountKey(t)
	for name, v := range map[string]string{
		"base64":   base64.StdEncoding.EncodeToString([]byte(key)),
		"bom json": "\ufeff" + key,
		"garbage":  "not-a-path-and-not-json-" + strings.Repeat("x", 300),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := resolveCredential(ctx, Config{Credentials: v, CredentialsFrom: "env"})
			if name == "bom json" {
				if err != nil {
					t.Fatalf("JSON with a BOM should load: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("want an error")
			}
			if strings.Contains(err.Error(), v[:20]) || strings.Contains(err.Error(), "PRIVATE KEY") {
				t.Fatalf("the error echoes the credentials: %v", err)
			}
		})
	}
}
