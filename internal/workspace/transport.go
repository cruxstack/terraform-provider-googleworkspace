// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package workspace

import (
	"net/http"
	"net/url"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// logTransport logs request metadata only: never headers or bodies. It sits
// outside the auth transport, so the Authorization header doesn't exist yet
// when it runs.
type logTransport struct {
	next http.RoundTripper
}

func (t logTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	resp, err := t.next.RoundTrip(req)
	fields := map[string]any{
		"http_method": req.Method,
		"host":        req.URL.Host,
		"path":        req.URL.Path,
		"duration_ms": time.Since(start).Milliseconds(),
	}
	if q := redactQuery(req.URL.Query()); q != "" {
		fields["query"] = q
	}
	if err != nil {
		fields["error"] = err.Error()
	} else {
		fields["status"] = resp.StatusCode
	}
	tflog.Debug(req.Context(), "Google API request", fields)
	return resp, err
}

var redactedParams = map[string]bool{"access_token": true, "key": true, "token": true}

func redactQuery(q url.Values) string {
	for k := range q {
		if redactedParams[k] {
			q.Set(k, "REDACTED")
		}
	}
	return q.Encode()
}

// headerTransport adds headers every request needs.
type headerTransport struct {
	next         http.RoundTripper
	quotaProject string
}

func (t headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.quotaProject == "" {
		return t.next.RoundTrip(req)
	}
	r := req.Clone(req.Context())
	r.Header.Set("X-Goog-User-Project", t.quotaProject)
	return t.next.RoundTrip(r)
}
