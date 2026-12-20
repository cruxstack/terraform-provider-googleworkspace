// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/impersonate"
	"google.golang.org/api/option"
)

// Config is the provider configuration after environment variables have
// been applied. The *From fields name where a value came from, for messages.
type Config struct {
	AccessToken               string
	AccessTokenFrom           string
	Credentials               string
	CredentialsFrom           string
	ImpersonateServiceAccount string
	Delegates                 []string
	ImpersonatedUserEmail     string
	Scopes                    []string
	CustomerID                string
	QuotaProject              string
	UserAgent                 string
}

// credential is the token source the provider will use, with what it acts as.
type credential struct {
	ts           oauth2.TokenSource
	quotaProject string
	mode         string
	subject      string
	warnings     []string
}

// credentialsFile is the part of a Google credentials JSON file the provider
// inspects before handing it to the oauth2 library.
type credentialsFile struct {
	Type           string `json:"type"`
	QuotaProjectID string `json:"quota_project_id"`
}

var supportedCredentialTypes = map[string]google.CredentialsType{
	"service_account":              google.ServiceAccount,
	"authorized_user":              google.AuthorizedUser,
	"external_account":             google.ExternalAccount,
	"impersonated_service_account": google.ImpersonatedServiceAccount,
}

// resolveCredential applies the precedence in the design: one base
// credential, then optional impersonation, then optional domain-wide
// delegation, then the quota project.
func resolveCredential(ctx context.Context, cfg Config) (*credential, error) {
	if cfg.AccessToken != "" && cfg.Credentials != "" {
		return nil, fmt.Errorf("access_token (from %s) and credentials (from %s) are both set; set only one", cfg.AccessTokenFrom, cfg.CredentialsFrom)
	}
	scopes := cfg.Scopes
	if len(scopes) == 0 {
		scopes = DefaultScopes
	}
	impersonating := cfg.ImpersonateServiceAccount != ""
	subject := cfg.ImpersonatedUserEmail

	c := &credential{quotaProject: cfg.QuotaProject, subject: subject}
	var base oauth2.TokenSource
	var fileType string

	switch {
	case cfg.AccessToken != "":
		base = oauth2.StaticTokenSource(&oauth2.Token{AccessToken: cfg.AccessToken, TokenType: "Bearer"})
		c.mode = "access token from " + cfg.AccessTokenFrom
		if len(cfg.Scopes) > 0 && !impersonating {
			c.warnings = append(c.warnings, "oauth_scopes is ignored: an access_token carries the scopes it was minted with.")
		}
		if subject != "" && !impersonating {
			return nil, errors.New("impersonated_user_email needs a service account identity: with access_token, also set impersonate_service_account to use domain-wide delegation")
		}
	default:
		var raw []byte
		if cfg.Credentials != "" {
			b, err := readCredentials(cfg.Credentials)
			if err != nil {
				return nil, fmt.Errorf("credentials (from %s): %w", cfg.CredentialsFrom, err)
			}
			raw = b
			c.mode = "credentials from " + cfg.CredentialsFrom
		}
		var f credentialsFile
		if raw != nil {
			if err := json.Unmarshal(raw, &f); err != nil {
				return nil, fmt.Errorf("credentials (from %s) is not valid JSON", cfg.CredentialsFrom)
			}
		}
		directSubject := ""
		if subject != "" && !impersonating {
			directSubject = subject
		}
		params := google.CredentialsParams{Scopes: scopes, Subject: directSubject}
		var creds *google.Credentials
		var err error
		if raw != nil {
			t, ok := supportedCredentialTypes[f.Type]
			if !ok {
				return nil, fmt.Errorf("credentials (from %s) has type %q; supported types are service_account, authorized_user, external_account and impersonated_service_account", cfg.CredentialsFrom, f.Type)
			}
			creds, err = google.CredentialsFromJSONWithTypeAndParams(ctx, raw, t, params)
			if err != nil {
				return nil, fmt.Errorf("credentials (from %s) could not be loaded (type %s)", cfg.CredentialsFrom, f.Type)
			}
		} else {
			creds, err = google.FindDefaultCredentialsWithParams(ctx, params)
			if err != nil {
				return nil, fmt.Errorf("no credentials configured: set access_token or GOOGLE_OAUTH_ACCESS_TOKEN, credentials, or application default credentials (%v)", err)
			}
			c.mode = "application default credentials"
			if len(creds.JSON) > 0 {
				_ = json.Unmarshal(creds.JSON, &f)
			} else {
				f.Type = "metadata"
			}
		}
		fileType = f.Type
		if directSubject != "" && fileType != "service_account" {
			return nil, fmt.Errorf("impersonated_user_email needs a service account identity, but the %s are of type %q; set impersonate_service_account to delegate through it, or use a service account key", c.mode, fileType)
		}
		if fileType == "authorized_user" && len(cfg.Scopes) > 0 && !impersonating {
			c.warnings = append(c.warnings, "oauth_scopes has no effect on user credentials: their scopes are the ones granted at login.")
		}
		if c.quotaProject == "" {
			c.quotaProject = f.QuotaProjectID
		}
		base = creds.TokenSource
	}

	if impersonating {
		ts, err := impersonate.CredentialsTokenSource(ctx, impersonate.CredentialsConfig{
			TargetPrincipal: cfg.ImpersonateServiceAccount,
			Scopes:          scopes,
			Delegates:       cfg.Delegates,
			Subject:         subject,
		}, option.WithTokenSource(base))
		if err != nil {
			return nil, fmt.Errorf("impersonating %s: %w", cfg.ImpersonateServiceAccount, err)
		}
		c.ts = ts
		c.mode += ", impersonating " + cfg.ImpersonateServiceAccount
	} else {
		c.ts = oauth2.ReuseTokenSource(nil, base)
	}
	if subject != "" {
		c.mode += ", acting as " + subject
	}
	return c, nil
}

// readCredentials accepts the JSON itself or a path to it. Errors never
// include the value, which may be a secret in another encoding.
func readCredentials(v string) ([]byte, error) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "\ufeff")
	if strings.HasPrefix(v, "{") {
		return []byte(v), nil
	}
	if len(v) > 4096 || strings.ContainsAny(v, "\n\r") {
		return nil, errors.New("it is neither JSON nor a file path")
	}
	b, err := os.ReadFile(v)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, errors.New("it is neither JSON nor the path of an existing file")
	case errors.Is(err, fs.ErrPermission):
		return nil, errors.New("the credentials file can't be read: permission denied")
	case err != nil:
		return nil, errors.New("it is neither JSON nor a readable file path")
	}
	return bytes.TrimPrefix(b, []byte("\ufeff")), nil
}
