// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

// addAPIError appends one diagnostic for a failed API call. summary names
// what failed, such as `Creating org unit "/eng" failed`.
func addAPIError(ctx context.Context, diags *diag.Diagnostics, c *workspace.Client, summary string, err error) {
	diags.AddError(summary, explain(ctx, c, err))
}

// explain turns an API error into an actionable detail.
func explain(ctx context.Context, c *workspace.Client, err error) string {
	var e *workspace.Error
	if !errors.As(err, &e) {
		if errors.Is(err, workspace.ErrNotConverged) {
			return "Google didn't return the expected result before the operation's timeout. Raise the resource's " +
				"timeouts, or run plan again: the change may already have been applied.\n\n" + err.Error()
		}
		return err.Error()
	}
	var b strings.Builder
	op := e.Op
	switch e.Kind {
	case workspace.KindScope:
		fmt.Fprintf(&b, "To %s, the token needs one of these OAuth scopes: %s.", op.Action, strings.Join(op.ShortScopes(), ", "))
		if ti := tokenInfo(ctx, c); ti != nil && len(ti.Scopes) > 0 {
			fmt.Fprintf(&b, " The token has: %s.", strings.Join(shortScopes(ti.Scopes), ", "))
		}
		b.WriteString("\n\n" + scopeRemedy(c))
	case workspace.KindServiceDisabled:
		project := strings.TrimPrefix(e.Consumer, "projects/")
		if project == "" {
			project = "the OAuth client's project"
		}
		fmt.Fprintf(&b, "The %s (%s) isn't enabled in project %s. Enable it at "+
			"https://console.cloud.google.com/apis/library/%s?project=%s and wait a few minutes.\n\n"+
			"Calls made with a user token are billed to the project of the OAuth client that minted it, unless "+
			"quota_project is set.", op.API.Title(), op.API.Service(), project, op.API.Service(), project)
	case workspace.KindUserProjectDenied:
		b.WriteString("The caller can't use the quota project. It needs serviceusage.services.use on that project " +
			"(for example the Service Usage Consumer role), or remove quota_project.")
	case workspace.KindForbidden:
		who := "The caller"
		if ti := tokenInfo(ctx, c); ti != nil && ti.Email != "" {
			who = ti.Email
		}
		fmt.Fprintf(&b, "%s isn't allowed to %s. The admin role needs the Admin console privilege: %s.", who, op.Action, op.Privilege)
		if c != nil && c.Subject != "" {
			fmt.Fprintf(&b, " With domain-wide delegation the privilege must belong to %s.", c.Subject)
		}
	case workspace.KindUnauthenticated:
		b.WriteString("Google rejected the credentials.")
		if ti := tokenInfo(ctx, c); ti != nil {
			switch {
			case !ti.Valid:
				b.WriteString(" Google reports the token as invalid or expired.")
			case !ti.Expiry.IsZero() && time.Until(ti.Expiry) < time.Minute:
				fmt.Fprintf(&b, " The token expires at %s.", ti.Expiry.UTC().Format(time.RFC3339))
			}
		}
		b.WriteString(" An access_token is used as is and never refreshed; tokens last one hour. Start the run with a " +
			"fresh token, or use a mode that refreshes (credentials, impersonation or application default credentials).")
	case workspace.KindTokenExchange:
		b.WriteString("Getting an access token from Google failed, so no API call was made.")
		if c != nil && c.Subject != "" {
			fmt.Fprintf(&b, " With domain-wide delegation, every scope in oauth_scopes must be granted to the service "+
				"account's client ID in the Admin console (Security > Access and data control > API controls), and %s "+
				"must be an active user.", c.Subject)
		}
		if c != nil && strings.Contains(c.Mode, "impersonating") {
			b.WriteString(" Impersonation needs roles/iam.serviceAccountTokenCreator on the service account for the base " +
				"credential, and the IAM Service Account Credentials API enabled.")
		}
		if e.Message != "" {
			fmt.Fprintf(&b, "\n\nGoogle said: %s", e.Message)
		}
		return b.String()
	case workspace.KindRateLimited:
		b.WriteString("Google kept rate-limiting this request until the operation's timeout. Lower -parallelism, or " +
			"raise the resource's timeouts.")
	case workspace.KindTimeout:
		b.WriteString("The operation timed out. Raise the resource's timeouts and run apply again.")
	}
	if b.Len() > 0 {
		b.WriteString("\n\n")
	}
	b.WriteString(googleSaid(e))
	return b.String()
}

func googleSaid(e *workspace.Error) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Google API method %s", e.Op.Method)
	if e.Status != 0 {
		fmt.Fprintf(&b, " returned HTTP %d", e.Status)
	} else {
		b.WriteString(" failed")
	}
	if e.Reason != "" {
		fmt.Fprintf(&b, " (%s)", e.Reason)
	}
	if e.Message != "" {
		fmt.Fprintf(&b, ": %s", e.Message)
	} else if e.Err != nil && e.Status == 0 {
		fmt.Fprintf(&b, ": %s", e.Err)
	}
	return b.String()
}

func scopeRemedy(c *workspace.Client) string {
	switch {
	case c == nil:
		return ""
	case strings.HasPrefix(c.Mode, "access token"):
		return "Mint the access token with the missing scope; the provider uses the token's scopes as they are."
	case c.Subject != "":
		return "Add the scope to oauth_scopes and to the domain-wide delegation grant for the service account's client ID " +
			"in the Admin console (Security > Access and data control > API controls)."
	default:
		return "Add the scope to oauth_scopes. User credentials from gcloud need it at login: " +
			"gcloud auth application-default login --scopes=..."
	}
}

func tokenInfo(ctx context.Context, c *workspace.Client) *workspace.TokenInfo {
	if c == nil {
		return nil
	}
	ti, err := c.TokenInfo(ctx)
	if err != nil {
		return nil
	}
	return ti
}

func shortScopes(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = workspace.ShortScope(s)
	}
	return out
}

// checkScopes fails the plan when the token can't perform ops. It does
// nothing when tokeninfo can't be reached.
func checkScopes(ctx context.Context, diags *diag.Diagnostics, c *workspace.Client, what string, ops ...workspace.Op) {
	if c == nil {
		return
	}
	for _, op := range c.MissingScopes(ctx, ops...) {
		diags.AddError("Missing OAuth scope",
			fmt.Sprintf("To %s, %s needs one of these OAuth scopes, which the token doesn't have: %s.\n\n%s",
				op.Action, what, strings.Join(op.ShortScopes(), ", "), scopeRemedy(c)))
	}
}
