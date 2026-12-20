// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

// Package workspace wraps Google's Directory, Groups Settings and Cloud
// Identity clients with the provider's auth, retry and error handling.
package workspace

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	admin "google.golang.org/api/admin/directory/v1"
	"google.golang.org/api/chromepolicy/v1"
	"google.golang.org/api/cloudidentity/v1"
	"google.golang.org/api/groupssettings/v1"
	"google.golang.org/api/option"
)

// DefaultCustomerID addresses the caller's own customer.
const DefaultCustomerID = "my_customer"

// Client is a configured set of Google API clients.
type Client struct {
	Directory      *admin.Service
	GroupsSettings *groupssettings.Service
	CloudIdentity  *cloudidentity.Service
	ChromePolicy   *chromepolicy.Service

	// CustomerID is the configured customer, my_customer by default.
	CustomerID string
	// Mode describes the credential in effect, for messages.
	Mode string
	// Subject is the domain-wide delegation user, if any.
	Subject string
	// Warnings are configuration warnings to surface once.
	Warnings []string

	// NotFoundRecheck is the delay before a second read confirms a 404.
	NotFoundRecheck time.Duration

	ts             oauth2.TokenSource
	plainHTTP      *http.Client
	tokenInfoURL   string
	backoff        Backoff
	pollBackoff    Backoff
	convergeWindow time.Duration
	ouWrites       *spacer
	chromeWrites   *spacer

	memo sync.Map

	tiMu  sync.Mutex
	ti    *TokenInfo
	tiErr error
	tiKey string
	tiAt  time.Time
}

type settings struct {
	endpoint            string
	backoff             Backoff
	pollBackoff         Backoff
	notFoundRecheck     time.Duration
	ouWriteInterval     time.Duration
	chromeWriteInterval time.Duration
	convergeWindow      time.Duration
}

// Option changes how New builds the client.
type Option func(*settings)

// WithTestEndpoint sends every API and tokeninfo call to baseURL. It exists
// for tests against a fake API; the provider never sets it from
// configuration or the environment.
func WithTestEndpoint(baseURL string) Option {
	return func(s *settings) { s.endpoint = strings.TrimSuffix(baseURL, "/") }
}

// WithFastTiming shortens every wait, for tests.
func WithFastTiming() Option {
	return func(s *settings) {
		s.backoff = Backoff{Base: time.Millisecond, Max: 5 * time.Millisecond}
		s.pollBackoff = Backoff{Base: time.Millisecond, Max: 20 * time.Millisecond}
		s.notFoundRecheck = time.Millisecond
		s.ouWriteInterval = time.Millisecond
		s.chromeWriteInterval = time.Millisecond
		s.convergeWindow = 300 * time.Millisecond
	}
}

// New builds a client from cfg.
func New(ctx context.Context, cfg Config, opts ...Option) (*Client, error) {
	s := settings{
		backoff:             DefaultBackoff,
		pollBackoff:         Backoff{Base: 500 * time.Millisecond, Max: 10 * time.Second},
		notFoundRecheck:     2 * time.Second,
		ouWriteInterval:     time.Second,
		chromeWriteInterval: 2 * time.Second,
		convergeWindow:      DefaultConvergeWindow,
	}
	for _, o := range opts {
		o(&s)
	}

	cred, err := resolveCredential(ctx, cfg)
	if err != nil {
		return nil, err
	}

	base := http.DefaultTransport
	hc := &http.Client{Transport: logTransport{next: headerTransport{
		quotaProject: cred.quotaProject,
		next:         &oauth2.Transport{Source: cred.ts, Base: base},
	}}}

	dirOpts := []option.ClientOption{option.WithHTTPClient(hc)}
	gsOpts := []option.ClientOption{option.WithHTTPClient(hc)}
	ciOpts := []option.ClientOption{option.WithHTTPClient(hc)}
	cpOpts := []option.ClientOption{option.WithHTTPClient(hc)}
	tokenInfoURL := defaultTokenInfoURL
	if s.endpoint != "" {
		dirOpts = append(dirOpts, option.WithEndpoint(s.endpoint+"/"))
		gsOpts = append(gsOpts, option.WithEndpoint(s.endpoint+"/groups/v1/groups/"))
		ciOpts = append(ciOpts, option.WithEndpoint(s.endpoint+"/"))
		cpOpts = append(cpOpts, option.WithEndpoint(s.endpoint+"/"))
		tokenInfoURL = s.endpoint + "/tokeninfo"
	}

	dir, err := admin.NewService(ctx, dirOpts...)
	if err != nil {
		return nil, err
	}
	gs, err := groupssettings.NewService(ctx, gsOpts...)
	if err != nil {
		return nil, err
	}
	ci, err := cloudidentity.NewService(ctx, ciOpts...)
	if err != nil {
		return nil, err
	}
	cp, err := chromepolicy.NewService(ctx, cpOpts...)
	if err != nil {
		return nil, err
	}
	if cfg.UserAgent != "" {
		cp.UserAgent = cfg.UserAgent
		dir.UserAgent = cfg.UserAgent
		gs.UserAgent = cfg.UserAgent
		ci.UserAgent = cfg.UserAgent
	}

	customer := cfg.CustomerID
	if customer == "" {
		customer = DefaultCustomerID
	}
	return &Client{
		Directory:       dir,
		GroupsSettings:  gs,
		CloudIdentity:   ci,
		ChromePolicy:    cp,
		CustomerID:      customer,
		Mode:            cred.mode,
		Subject:         cred.subject,
		Warnings:        cred.warnings,
		NotFoundRecheck: s.notFoundRecheck,
		ts:              cred.ts,
		plainHTTP:       &http.Client{Transport: base},
		tokenInfoURL:    tokenInfoURL,
		backoff:         s.backoff,
		pollBackoff:     s.pollBackoff,
		convergeWindow:  s.convergeWindow,
		ouWrites:        &spacer{interval: s.ouWriteInterval},
		chromeWrites:    &spacer{interval: s.chromeWriteInterval},
	}, nil
}

// WaitChromeWrite blocks until a Chrome Policy write is allowed. Google
// allows 30 writes a minute per customer.
func (c *Client) WaitChromeWrite(ctx context.Context) error {
	return c.chromeWrites.wait(ctx)
}

// WaitOrgUnitWrite blocks until an org unit write is allowed. Google allows
// one org unit create or update a second per customer.
func (c *Client) WaitOrgUnitWrite(ctx context.Context) error {
	return c.ouWrites.wait(ctx)
}

// spacer lets one caller through per interval.
type spacer struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

func (s *spacer) wait(ctx context.Context) error {
	s.mu.Lock()
	now := time.Now()
	at := s.next
	if at.Before(now) {
		at = now
	}
	s.next = at.Add(s.interval)
	s.mu.Unlock()
	return sleep(ctx, time.Until(at))
}

type memoEntry struct {
	once sync.Once
	v    any
	err  error
}

// Memo runs fn once per key for the client's lifetime and caches the result,
// for reference data such as the privilege list.
func (c *Client) Memo(key string, fn func() (any, error)) (any, error) {
	e, _ := c.memo.LoadOrStore(key, &memoEntry{})
	m := e.(*memoEntry)
	m.once.Do(func() { m.v, m.err = fn() })
	if m.err != nil {
		// Don't keep a failure for the rest of the run.
		c.memo.CompareAndDelete(key, e)
	}
	return m.v, m.err
}
