// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"strings"
	"time"

	admin "google.golang.org/api/admin/directory/v1"
	"google.golang.org/api/cloudidentity/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

// Labels Cloud Identity puts on groups.
const (
	labelSecurity        = "cloudidentity.googleapis.com/groups.security"
	labelDiscussionForum = "cloudidentity.googleapis.com/groups.discussion_forum"
)

func getGroup(ctx context.Context, c *workspace.Client, key string) (*admin.Group, error) {
	var g *admin.Group
	err := c.Call(ctx, workspace.OpGroupGet, workspace.Idempotent, func(ctx context.Context) error {
		r, err := c.Directory.Groups.Get(key).Context(ctx).Do()
		g = r
		return err
	})
	return g, err
}

// ciGroupName finds the Cloud Identity resource name of a group by email.
func ciGroupName(ctx context.Context, c *workspace.Client, email string) (string, error) {
	var name string
	err := c.Call(ctx, workspace.OpCIGroupLookup, workspace.Idempotent, func(ctx context.Context) error {
		r, err := c.CloudIdentity.Groups.Lookup().GroupKeyId(email).Context(ctx).Do()
		if err != nil {
			return err
		}
		name = r.Name
		return nil
	})
	return name, err
}

func ciGroup(ctx context.Context, c *workspace.Client, name string) (*cloudidentity.Group, error) {
	var g *cloudidentity.Group
	err := c.Call(ctx, workspace.OpCIGroupGet, workspace.Idempotent, func(ctx context.Context) error {
		r, err := c.CloudIdentity.Groups.Get(name).Context(ctx).Do()
		g = r
		return err
	})
	return g, err
}

// hasSecurityLabel reports whether a group carries the security label.
func hasSecurityLabel(ctx context.Context, c *workspace.Client, email string) (bool, error) {
	name, err := ciGroupName(ctx, c, email)
	if err != nil {
		return false, err
	}
	g, err := ciGroup(ctx, c, name)
	if err != nil {
		return false, err
	}
	_, ok := g.Labels[labelSecurity]
	return ok, nil
}

// addSecurityLabel adds the label, keeping every existing label: Cloud
// Identity replaces the whole map, and dropping groups.locked would unlock
// the group. It waits until reads show the label.
func addSecurityLabel(ctx context.Context, c *workspace.Client, email string) error {
	var name string
	err := c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		n, err := ciGroupName(ctx, c, email)
		name = n
		return err == nil, err
	}, workspace.WriteLag())
	if err != nil {
		return err
	}
	g, err := ciGroup(ctx, c, name)
	if err != nil {
		return err
	}
	if _, ok := g.Labels[labelSecurity]; ok {
		return nil
	}
	labels := map[string]string{labelDiscussionForum: ""}
	for k, v := range g.Labels {
		labels[k] = v
	}
	labels[labelSecurity] = ""
	err = c.Call(ctx, workspace.OpCIGroupPatch, workspace.Idempotent, func(ctx context.Context) error {
		op, err := c.CloudIdentity.Groups.Patch(name, &cloudidentity.Group{Labels: labels}).UpdateMask("labels").Context(ctx).Do()
		if err != nil {
			return err
		}
		if op.Error != nil {
			return &workspace.Error{Op: workspace.OpCIGroupPatch, Kind: workspace.KindInvalid, Message: op.Error.Message}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		g, err := ciGroup(ctx, c, name)
		if err != nil {
			return false, err
		}
		_, ok := g.Labels[labelSecurity]
		return ok, nil
	}, workspace.WriteLag())
}

func insertGroupAlias(ctx context.Context, c *workspace.Client, groupID, alias string) error {
	return c.Call(ctx, workspace.OpGroupAliasInsert, workspace.Insert, func(ctx context.Context) error {
		_, err := c.Directory.Groups.Aliases.Insert(groupID, &admin.Alias{Alias: alias}).Context(ctx).Do()
		return err
	})
}

func deleteGroupAlias(ctx context.Context, c *workspace.Client, groupID, alias string) error {
	err := c.Call(ctx, workspace.OpGroupAliasDelete, workspace.Idempotent, func(ctx context.Context) error {
		return c.Directory.Groups.Aliases.Delete(groupID, alias).Context(ctx).Do()
	})
	if workspace.IsNotFound(err) {
		return nil
	}
	return err
}

// reconcileAliases makes a group's editable aliases equal want, repeating
// until a read shows exactly want. Google adds a renamed group's old address
// as an alias, sometimes late; pass it as oldEmail and the reconcile watches
// for it for a short settle window, so it doesn't reappear on the next plan.
func reconcileAliases(ctx context.Context, c *workspace.Client, groupID string, want []string, oldEmail string) (*admin.Group, error) {
	var last *admin.Group
	inserted := map[string]bool{}
	wantSet := lowerSet(want)
	oldEmail = strings.ToLower(oldEmail)
	settleUntil := time.Now()
	if oldEmail != "" {
		settleUntil = settleUntil.Add(c.ConvergeWindow() / 4)
	}
	err := c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		g, err := getGroup(ctx, c, groupID)
		if err != nil {
			return false, err
		}
		last = g
		have := lowerSet(g.Aliases)
		nonEditable := lowerSet(g.NonEditableAliases)
		done := true
		for a := range have {
			if !wantSet[a] {
				done = false
				if err := deleteGroupAlias(ctx, c, groupID, a); err != nil {
					return false, err
				}
			}
		}
		for a := range wantSet {
			if have[a] || nonEditable[a] {
				continue
			}
			done = false
			if inserted[a] {
				continue
			}
			err := insertGroupAlias(ctx, c, groupID, a)
			if workspace.IsConflict(err) {
				// Google may have just added it itself (a renamed group's old
				// address); anything else holds the address elsewhere.
				if g2, gerr := getGroup(ctx, c, groupID); gerr == nil && lowerSet(g2.Aliases)[a] {
					err = nil
				} else if a != oldEmail {
					return false, &workspace.Error{Op: workspace.OpGroupAliasInsert, Kind: workspace.KindConflict, Status: 409,
						Message: "The address " + a + " is already in use by another user, group or alias."}
				} else {
					err = nil
				}
			}
			if err != nil {
				return false, err
			}
			inserted[a] = true
		}
		if done && oldEmail != "" && !wantSet[oldEmail] && !have[oldEmail] && time.Now().Before(settleUntil) {
			return false, nil
		}
		return done, nil
	}, workspace.WriteLag())
	return last, err
}

func lowerSet(in []string) map[string]bool {
	m := make(map[string]bool, len(in))
	for _, s := range in {
		m[strings.ToLower(strings.TrimSpace(s))] = true
	}
	return m
}

// groupAliases is the state value for aliases: the editable aliases, plus
// any wanted alias Google lists as non-editable (one outside the primary
// domain and its subdomains).
func groupAliases(g *admin.Group, wanted []string) []string {
	out := append([]string(nil), g.Aliases...)
	ne := lowerSet(g.NonEditableAliases)
	for _, a := range wanted {
		if ne[strings.ToLower(a)] && !lowerSet(out)[strings.ToLower(a)] {
			out = append(out, strings.ToLower(a))
		}
	}
	return out
}

// hasSecurityLabelAfterWrite is hasSecurityLabel for a group just created or
// renamed, which Cloud Identity may not know yet.
func hasSecurityLabelAfterWrite(ctx context.Context, c *workspace.Client, email string) (bool, error) {
	var labelled bool
	err := c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		l, err := hasSecurityLabel(ctx, c, email)
		labelled = l
		return err == nil, err
	}, workspace.WriteLag())
	return labelled, err
}

// sameGroupAtPlan decides at plan time whether a group written as want (an
// email or ID) is the group stateID already in state. A reference to a group
// renamed in the same apply doesn't resolve yet: when want is unknown to
// Google but the state's group still exists, it's treated as the same group
// and checked again at apply. Lookup errors other than 404 are returned.
func sameGroupAtPlan(ctx context.Context, c *workspace.Client, want, stateKey, stateID string) (bool, error) {
	if strings.EqualFold(want, stateKey) || want == stateID {
		return true, nil
	}
	if c == nil {
		return false, nil
	}
	g, err := getGroup(ctx, c, want)
	switch {
	case err == nil:
		return g.Id == stateID, nil
	case !workspace.IsNotFound(err):
		return false, err
	}
	if _, serr := getGroup(ctx, c, stateID); serr == nil {
		return true, nil // probably renamed in this apply; checked again at apply
	} else if !workspace.IsNotFound(serr) {
		return false, serr
	}
	return false, nil
}

// confirmSameGroup is the apply-time half of sameGroupAtPlan.
func confirmSameGroup(ctx context.Context, c *workspace.Client, want, stateID string) error {
	if want == stateID {
		return nil
	}
	g, err := getGroupAfterWrite(ctx, c, want)
	if err != nil {
		return err
	}
	if g.Id != stateID {
		return &workspace.Error{Op: workspace.OpGroupGet, Kind: workspace.KindInvalid,
			Message: want + " is a different group from the one in the state; run plan again, which replaces the resource."}
	}
	return nil
}
