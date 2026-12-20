// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package workspace

import (
	"context"
	"errors"
	"math/rand/v2"
	"strings"
	"time"
)

// Class tells the retry policy whether a call is safe to repeat.
type Class int

const (
	// Idempotent calls (GET, PATCH, DELETE) are retried on rate limits,
	// server errors and network errors.
	Idempotent Class = iota
	// Insert calls are retried the same way, but a server or network error
	// marks the call ambiguous: a later 409 may mean an earlier attempt
	// succeeded, and the caller must reconcile.
	Insert
)

// Backoff is exponential with full jitter.
type Backoff struct {
	Base time.Duration
	Max  time.Duration
}

// DefaultBackoff follows Google's guidance of 2^n seconds plus jitter.
var DefaultBackoff = Backoff{Base: time.Second, Max: 30 * time.Second}

func (b Backoff) delay(attempt int) time.Duration {
	if attempt > 20 {
		attempt = 20
	}
	d := b.Base << attempt
	if d <= 0 || d > b.Max {
		d = b.Max
	}
	return time.Duration(rand.Float64() * float64(d))
}

// DefaultCallTimeout bounds calls whose context carries no deadline.
const DefaultCallTimeout = 5 * time.Minute

// ErrNotConverged is returned by Poll when the deadline passes before the
// check succeeds.
var ErrNotConverged = errors.New("google did not return the expected result before the deadline")

// Call runs fn with the retry policy for class, until it succeeds, fails
// with an error that isn't retried, or ctx ends.
func (c *Client) Call(ctx context.Context, op Op, class Class, fn func(context.Context) error) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, DefaultCallTimeout)
		defer cancel()
	}
	ambiguous := false
	for attempt := 0; ; attempt++ {
		err := fn(ctx)
		if err == nil {
			return nil
		}
		var e *Error
		errors.As(Classify(op, err), &e)
		// Some APIs answer a duplicate with 400 rather than 409 (org units).
		if class == Insert && ambiguous && (e.Kind == KindConflict || e.Kind == KindTimeout || e.Kind == KindInvalid) {
			e.Ambiguous = true
			return e
		}
		if !retryable(e.Kind) {
			return e
		}
		if class == Insert && (e.Kind == KindServer || e.Kind == KindNetwork) {
			ambiguous = true
		}
		wait := c.backoff.delay(attempt)
		if e.RetryAfter > wait {
			wait = e.RetryAfter
		}
		if sleep(ctx, wait) != nil {
			e.Ambiguous = class == Insert && ambiguous
			return e
		}
	}
}

func retryable(k Kind) bool {
	switch k {
	case KindRateLimited, KindServer, KindNetwork:
		return true
	}
	return false
}

// Poll calls check until it reports done. Errors that transient accepts
// count as "not yet"; any other error is returned. When ctx ends first, the
// result wraps ErrNotConverged and the last error seen.
func (c *Client) Poll(ctx context.Context, check func(context.Context) (bool, error), transient func(error) bool) error {
	var last error
	for attempt := 0; ; attempt++ {
		done, err := check(ctx)
		switch {
		case err == nil && done:
			return nil
		case err != nil && KindOf(err) == KindTimeout:
			return errors.Join(ErrNotConverged, last)
		case err != nil && (transient == nil || !transient(err)):
			return err
		}
		if err != nil {
			last = err
		}
		if sleep(ctx, c.pollBackoff.delay(attempt)) != nil {
			return errors.Join(ErrNotConverged, last)
		}
	}
}

// writeLagAuthWindow bounds how long 401 and 403 answers are tolerated right
// after a write. Google documents the lag as seconds to minutes.
var writeLagAuthWindow = 3 * time.Minute

// WriteLag returns a transient filter for reads of an object right after a
// write: Google answers 404, 401 "Login Required" or 403 "Not Authorized"
// (Cloud Identity: "or it may not exist") for a while. 404 is tolerated until
// the deadline; 401 and 403 for writeLagAuthWindow from the first one, so
// real credential problems still surface.
func WriteLag() func(error) bool {
	var firstAuth time.Time
	return func(err error) bool {
		var e *Error
		if !errors.As(err, &e) {
			return false
		}
		switch e.Kind {
		case KindNotFound:
			return true
		case KindUnauthenticated, KindForbidden:
			msg := strings.ToLower(e.Message)
			if e.Kind == KindForbidden && !strings.Contains(msg, "not authorized") && !strings.Contains(msg, "may not exist") {
				return false
			}
			if firstAuth.IsZero() {
				firstAuth = time.Now()
			}
			return time.Since(firstAuth) < writeLagAuthWindow
		}
		return false
	}
}

// DefaultConvergeWindow bounds one read-after-write wait, so a slow phase
// leaves time in the operation for the phases after it.
const DefaultConvergeWindow = 2 * time.Minute

// PollConverge is Poll bounded by the client's converge window.
func (c *Client) PollConverge(ctx context.Context, check func(context.Context) (bool, error), transient func(error) bool) error {
	return c.PollWithin(ctx, c.convergeWindow, check, transient)
}

// ConvergeWindow is the client's read-after-write window.
func (c *Client) ConvergeWindow() time.Duration { return c.convergeWindow }

// PollWithin is Poll with its own deadline of at most window.
func (c *Client) PollWithin(ctx context.Context, window time.Duration, check func(context.Context) (bool, error), transient func(error) bool) error {
	ctx, cancel := context.WithTimeout(ctx, window)
	defer cancel()
	return c.Poll(ctx, check, transient)
}

// NotFoundOnly treats only 404 as transient.
func NotFoundOnly(err error) bool { return IsNotFound(err) }

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
