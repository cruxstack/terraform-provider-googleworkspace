// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

const (
	defaultTimeout     = 5 * time.Minute
	defaultReadTimeout = 2 * time.Minute
	deleteSettleWindow = time.Minute
)

// clientFrom extracts the configured client from provider data.
func clientFrom(data any, diags *diag.Diagnostics) *workspace.Client {
	if data == nil {
		return nil
	}
	c, ok := data.(*workspace.Client)
	if !ok {
		diags.AddError("Unexpected provider data", fmt.Sprintf("Expected *workspace.Client, got %T. This is a provider bug.", data))
		return nil
	}
	return c
}

// requireClient reports a missing client, which happens when the provider
// configuration couldn't be resolved.
func requireClient(c *workspace.Client, diags *diag.Diagnostics) bool {
	if c == nil {
		diags.AddError("Provider not configured", "The googleworkspace provider has no credentials. Check the provider "+
			"configuration and the errors reported for it.")
		return false
	}
	return true
}

// confirmGone re-reads once after a short delay before treating a 404 as
// final, because Google returns the occasional spurious 404.
func confirmGone(ctx context.Context, c *workspace.Client, read func(context.Context) error) (bool, error) {
	err := read(ctx)
	if err == nil || !workspace.IsNotFound(err) {
		return false, err
	}
	t := time.NewTimer(c.NotFoundRecheck)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-t.C:
	}
	err = read(ctx)
	if workspace.IsNotFound(err) {
		return true, nil
	}
	return false, err
}

// waitGone polls until read returns 404, for at most deleteSettleWindow.
// It reports whether the object disappeared.
func waitGone(ctx context.Context, c *workspace.Client, read func(context.Context) error) bool {
	ctx, cancel := context.WithTimeout(ctx, deleteSettleWindow)
	defer cancel()
	err := c.Poll(ctx, func(ctx context.Context) (bool, error) {
		err := read(ctx)
		if workspace.IsNotFound(err) {
			return true, nil
		}
		return false, err
	}, nil)
	return err == nil
}

func removedWarning(diags *diag.Diagnostics, what string) {
	diags.AddWarning(what+" no longer exists",
		"Google returns 404 for it, so it was removed from the Terraform state. The next apply creates it again if it's "+
			"still in the configuration.")
}

func notConvergedWarning(diags *diag.Diagnostics, what string) {
	diags.AddWarning(what+" was saved, but Google hasn't caught up",
		"The write succeeded, but reads didn't reflect it before the timeout. The state holds what was written; the "+
			"next refresh corrects any difference.")
}

func importHint(resourceType, id string) string {
	return fmt.Sprintf("To manage the existing object, import it:\n\nimport {\n  to = %s.<name>\n  id = %q\n}", resourceType, id)
}

// caseInsensitiveChange requires replacement only when a value changes in a
// way Google sees: case differences in names and emails don't count.
func caseInsensitiveChange(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
	resp.RequiresReplace = !strings.EqualFold(req.StateValue.ValueString(), req.PlanValue.ValueString())
}
