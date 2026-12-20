// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"net/http"
	"strings"

	admin "google.golang.org/api/admin/directory/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/provider/fwtypes"
	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

// Characters the Directory client sends unescaped in an org unit path, which
// Google may read differently. Paths containing them are looked up by listing.
const reservedPathChars = "+&?#%"

// withIDPrefix returns an org unit ID in the "id:XXXX" form Directory uses.
func withIDPrefix(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || strings.HasPrefix(id, "id:") {
		return id
	}
	return "id:" + id
}

func getOrgUnit(ctx context.Context, c *workspace.Client, key string) (*admin.OrgUnit, error) {
	var ou *admin.OrgUnit
	err := c.Call(ctx, workspace.OpOrgUnitGet, workspace.Idempotent, func(ctx context.Context) error {
		r, err := c.Directory.Orgunits.Get(c.CustomerID, key).Context(ctx).Do()
		ou = r
		return err
	})
	return ou, err
}

// getOrgUnitByPath finds an org unit by its path, including the root.
func getOrgUnitByPath(ctx context.Context, c *workspace.Client, p string) (*admin.OrgUnit, error) {
	p = fwtypes.NormalizeOrgUnitPath(p)
	if p == "/" || strings.ContainsAny(p, reservedPathChars) {
		all, err := listOrgUnits(ctx, c, "", "allIncludingParent")
		if err != nil {
			return nil, err
		}
		for _, ou := range all {
			if fwtypes.SameOrgUnitPath(ou.OrgUnitPath, p) {
				return ou, nil
			}
		}
		return nil, &workspace.Error{Op: workspace.OpOrgUnitGet, Kind: workspace.KindNotFound, Status: http.StatusNotFound,
			Message: "No organizational unit has the path " + p}
	}
	return getOrgUnit(ctx, c, strings.TrimPrefix(p, "/"))
}

func listOrgUnits(ctx context.Context, c *workspace.Client, parent, typ string) ([]*admin.OrgUnit, error) {
	var out []*admin.OrgUnit
	err := c.Call(ctx, workspace.OpOrgUnitList, workspace.Idempotent, func(ctx context.Context) error {
		call := c.Directory.Orgunits.List(c.CustomerID).Context(ctx)
		if typ != "" {
			call = call.Type(typ)
		}
		if parent != "" {
			call = call.OrgUnitPath(parent)
		}
		r, err := call.Do()
		if err != nil {
			return err
		}
		out = r.OrganizationUnits
		return nil
	})
	return out, err
}
