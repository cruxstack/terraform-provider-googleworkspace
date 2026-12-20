// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const defaultTokenInfoURL = "https://oauth2.googleapis.com/tokeninfo"

// TokenInfo is what Google's tokeninfo endpoint reports about the token the
// provider is using.
type TokenInfo struct {
	Valid  bool
	Email  string
	Scopes []string
	Expiry time.Time
}

// HasScope reports whether the token carries scope.
func (t *TokenInfo) HasScope(scope string) bool {
	for _, s := range t.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// Allows reports whether the token carries any scope op accepts.
func (t *TokenInfo) Allows(op Op) bool {
	for _, s := range op.Scopes {
		if t.HasScope(s) {
			return true
		}
	}
	return false
}

type tokenInfoResponse struct {
	Scope     string `json:"scope"`
	Email     string `json:"email"`
	Exp       string `json:"exp"`
	ExpiresIn string `json:"expires_in"`
	Error     string `json:"error"`
}

// TokenInfo asks Google about the current token. The result is cached per
// token for a few minutes. The token is sent only to Google, in a form body.
func (c *Client) TokenInfo(ctx context.Context) (*TokenInfo, error) {
	tok, err := c.ts.Token()
	if err != nil {
		return nil, fmt.Errorf("getting a token: %w", err)
	}
	c.tiMu.Lock()
	defer c.tiMu.Unlock()
	if c.tiKey == tok.AccessToken && time.Since(c.tiAt) < 5*time.Minute {
		return c.ti, c.tiErr
	}
	c.ti, c.tiErr = c.fetchTokenInfo(ctx, tok.AccessToken)
	c.tiKey, c.tiAt = tok.AccessToken, time.Now()
	return c.ti, c.tiErr
}

func (c *Client) fetchTokenInfo(ctx context.Context, token string) (*TokenInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	body := url.Values{"access_token": {token}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenInfoURL, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.plainHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling tokeninfo: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return nil, err
	}
	var r tokenInfoResponse
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("tokeninfo returned HTTP %d", resp.StatusCode)
	}
	if resp.StatusCode == http.StatusBadRequest || r.Error != "" {
		return &TokenInfo{Valid: false}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tokeninfo returned HTTP %d", resp.StatusCode)
	}
	ti := &TokenInfo{Valid: true, Email: r.Email, Scopes: strings.Fields(r.Scope)}
	if exp, err := strconv.ParseInt(r.Exp, 10, 64); err == nil {
		ti.Expiry = time.Unix(exp, 0)
	} else if in, err := strconv.Atoi(r.ExpiresIn); err == nil {
		ti.Expiry = time.Now().Add(time.Duration(in) * time.Second)
	}
	return ti, nil
}

// MissingScopes returns the operations the token can't perform, judged by
// its scopes. It returns nil when tokeninfo can't be reached, so callers
// fall back to the API's own errors.
func (c *Client) MissingScopes(ctx context.Context, ops ...Op) []Op {
	ti, err := c.TokenInfo(ctx)
	if err != nil || ti == nil || !ti.Valid {
		return nil
	}
	var missing []Op
	for _, op := range ops {
		if !ti.Allows(op) {
			missing = append(missing, op)
		}
	}
	return missing
}
