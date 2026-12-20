// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"
)

// Kind classifies an API failure by what the user has to do about it.
type Kind int

const (
	KindOther Kind = iota
	KindNotFound
	KindConflict
	KindUnauthenticated
	KindScope
	KindServiceDisabled
	KindUserProjectDenied
	KindForbidden
	KindRateLimited
	KindInvalid
	KindPrecondition
	KindServer
	KindNetwork
	KindTimeout
	KindTokenExchange
)

func (k Kind) String() string {
	return [...]string{
		"other", "not found", "conflict", "unauthenticated", "missing scope",
		"service disabled", "user project denied", "forbidden", "rate limited",
		"invalid", "precondition failed", "server error", "network error", "timeout",
		"token exchange failed",
	}[k]
}

// Error is a classified failure of one operation.
type Error struct {
	Op       Op
	Kind     Kind
	Status   int
	Reason   string
	Message  string
	Consumer string
	// RetryAfter is the server's requested delay, when it sent one.
	RetryAfter time.Duration
	// Ambiguous is set when an insert failed in a way that may have created
	// the object.
	Ambiguous bool
	Err       error
}

func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString(e.Op.Method)
	if e.Status != 0 {
		fmt.Fprintf(&b, ": HTTP %d", e.Status)
	}
	if e.Reason != "" {
		fmt.Fprintf(&b, " (%s)", e.Reason)
	}
	if e.Message != "" {
		b.WriteString(": ")
		b.WriteString(e.Message)
	} else if e.Err != nil {
		b.WriteString(": ")
		b.WriteString(e.Err.Error())
	}
	return b.String()
}

func (e *Error) Unwrap() error { return e.Err }

// KindOf returns the classification of err, or KindOther.
func KindOf(err error) Kind {
	var we *Error
	if errors.As(err, &we) {
		return we.Kind
	}
	return KindOther
}

// IsNotFound reports whether err is a 404.
func IsNotFound(err error) bool { return KindOf(err) == KindNotFound }

// IsConflict reports whether err is a 409.
func IsConflict(err error) bool { return KindOf(err) == KindConflict }

var projectNumber = regexp.MustCompile(`project[s]?[ /]([0-9]+)`)

// Classify wraps err from op in an *Error. It returns nil for nil and passes
// an existing *Error through.
func Classify(op Op, err error) error {
	if err == nil {
		return nil
	}
	var we *Error
	if errors.As(err, &we) {
		return err
	}
	e := &Error{Op: op, Err: err}

	var ge *googleapi.Error
	var re *oauth2.RetrieveError
	switch {
	case errors.As(err, &re):
		e.Kind = KindTokenExchange
		e.Status = re.Response.StatusCode
		e.Reason = re.ErrorCode
		e.Message = strings.TrimSpace(re.ErrorCode + " " + re.ErrorDescription)
	case isTokenSourceError(err):
		e.Kind = KindTokenExchange
		e.Message = err.Error()
	case errors.As(err, &ge):
		e.Status = ge.Code
		e.Message = strings.TrimSpace(ge.Message)
		reasons, info := errorReasons(ge)
		if len(reasons) > 0 {
			e.Reason = reasons[0]
		}
		e.Consumer = info["consumer"]
		e.RetryAfter = retryAfter(ge.Header)
		e.Kind = kindFor(ge.Code, reasons, e.Message)
		if e.Kind == KindServiceDisabled && e.Consumer == "" {
			if m := projectNumber.FindStringSubmatch(e.Message); m != nil {
				e.Consumer = "projects/" + m[1]
			}
		}
	case errors.Is(err, context.DeadlineExceeded):
		e.Kind = KindTimeout
	case errors.Is(err, context.Canceled):
		e.Kind = KindOther
	case isNetwork(err):
		e.Kind = KindNetwork
	}
	return e
}

func kindFor(code int, reasons []string, msg string) Kind {
	has := func(rs ...string) bool {
		for _, r := range reasons {
			for _, want := range rs {
				if strings.EqualFold(r, want) {
					return true
				}
			}
		}
		return false
	}
	lower := strings.ToLower(msg)
	switch {
	case code == http.StatusUnauthorized:
		return KindUnauthenticated
	case code == http.StatusTooManyRequests,
		has("rateLimitExceeded", "userRateLimitExceeded", "quotaExceeded", "RATE_LIMIT_EXCEEDED", "RESOURCE_EXHAUSTED"):
		return KindRateLimited
	case has("ACCESS_TOKEN_SCOPE_INSUFFICIENT", "insufficientPermissions"),
		strings.Contains(lower, "insufficient authentication scopes"):
		return KindScope
	case has("SERVICE_DISABLED", "accessNotConfigured"),
		strings.Contains(lower, "has not been used in project"):
		return KindServiceDisabled
	case has("USER_PROJECT_DENIED"):
		return KindUserProjectDenied
	case code == http.StatusForbidden:
		return KindForbidden
	case code == http.StatusNotFound:
		return KindNotFound
	case code == http.StatusConflict:
		return KindConflict
	case code == http.StatusPreconditionFailed:
		return KindPrecondition
	case code == http.StatusBadRequest:
		return KindInvalid
	case code >= 500:
		return KindServer
	}
	return KindOther
}

// errorReasons collects reasons from structured ErrorInfo details first and
// the legacy errors[] array second, plus the ErrorInfo metadata.
func errorReasons(ge *googleapi.Error) ([]string, map[string]string) {
	var reasons []string
	meta := map[string]string{}
	for _, d := range ge.Details {
		m, ok := d.(map[string]any)
		if !ok {
			continue
		}
		if t, _ := m["@type"].(string); !strings.HasSuffix(t, "google.rpc.ErrorInfo") {
			continue
		}
		if r, _ := m["reason"].(string); r != "" {
			reasons = append(reasons, r)
		}
		if md, ok := m["metadata"].(map[string]any); ok {
			for k, v := range md {
				if s, ok := v.(string); ok {
					meta[k] = s
				}
			}
		}
	}
	for _, item := range ge.Errors {
		if item.Reason != "" {
			reasons = append(reasons, item.Reason)
		}
	}
	return reasons, meta
}

func retryAfter(h http.Header) time.Duration {
	v := h.Get("Retry-After")
	if v == "" {
		return 0
	}
	if s, err := strconv.Atoi(v); err == nil && s >= 0 {
		return time.Duration(s) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		return time.Until(t)
	}
	return 0
}

// isNetwork reports transient transport failures only. *url.Error also
// satisfies net.Error, so a bare net.Error match would catch token and TLS
// failures too.
func isNetwork(err error) bool {
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EPIPE) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	return strings.Contains(err.Error(), "connection reset by peer")
}

// isTokenSourceError recognises failures to mint a token that don't surface
// as *oauth2.RetrieveError, such as impersonation.
func isTokenSourceError(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "oauth2: cannot fetch token") || strings.Contains(msg, "impersonate:")
}
