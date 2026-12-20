// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"net/http"
	"regexp"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace/fake"
)

// A parent ID written without the "id:" prefix is the same ID.
func TestAccOrgUnit_parentIDWithoutPrefix(t *testing.T) {
	env := newTestEnv(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{{
			Config: env.config(`
resource "googleworkspace_org_unit" "parent" {
  name                 = %q
  parent_org_unit_path = "/"
}
resource "googleworkspace_org_unit" "child" {
  name               = "child"
  parent_org_unit_id = trimprefix(googleworkspace_org_unit.parent.org_unit_id, "id:")
}
`, env.Prefix),
			ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
		}},
	})
}

// Renaming a parent while changing a child that refers to it by ID.
func TestAccOrgUnit_ancestorRenameWithChildChange(t *testing.T) {
	env := newTestEnv(t)
	cfg := func(parent, desc string) string {
		return env.config(`
resource "googleworkspace_org_unit" "parent" {
  name                 = %q
  parent_org_unit_path = "/"
}
resource "googleworkspace_org_unit" "child" {
  name               = "child"
  parent_org_unit_id = googleworkspace_org_unit.parent.org_unit_id
  description        = %q
}
`, parent, desc)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{Config: cfg(env.Prefix, "one")},
			{
				Config: cfg(env.Prefix+"-renamed", "two"),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("googleworkspace_org_unit.child", tfjsonpath.New("org_unit_path"),
						knownvalue.StringExact("/"+env.Prefix+"-renamed/child")),
				},
			},
		},
	})
}

// An insert that committed but answered 503 is reconciled, not orphaned.
func TestAccOrgUnit_ambiguousInsert(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("injects failures into the fake")
	}
	var n atomic.Int32
	env.Fake.SetInject(func(method string, _ *http.Request) *fake.Failure {
		if method == "orgunits.insert" && n.Add(1) == 1 {
			return &fake.Failure{Status: 503, Reason: "backendError", Message: "Backend Error", Commit: true}
		}
		return nil
	})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{{
			Config: env.config(`
resource "googleworkspace_org_unit" "parent" {
  name                 = %q
  parent_org_unit_path = "/"
}
`, env.Prefix),
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("googleworkspace_org_unit.parent", tfjsonpath.New("org_unit_path"), knownvalue.StringExact("/"+env.Prefix)),
			},
		}},
	})
	if got := n.Load(); got < 2 {
		t.Fatalf("expected a retried insert, got %d inserts", got)
	}
}

// When reads lag past the wait, the apply saves what was written and warns.
func TestAccStaleReadsSaveWhatWasWritten(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("uses the fake's stale reads")
	}
	email := env.email("stale")
	cfg := func(desc, join string) string {
		return env.config(`
resource "googleworkspace_org_unit" "ou" {
  name                 = %[1]q
  parent_org_unit_path = "/"
  description          = %[2]q
}
resource "googleworkspace_group" "g" {
  email       = %[3]q
  description = %[2]q
}
resource "googleworkspace_group_settings" "s" {
  email        = googleworkspace_group.g.email
  who_can_join = %[4]q
}
resource "googleworkspace_schema" "s" {
  schema_name = %[5]q
  fields {
    field_name   = "a"
    field_type   = "STRING"
    display_name = %[2]q
  }
}
`, env.Prefix, desc, email, join, "s_"+env.Prefix[len(accPrefix):])
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{Config: cfg("one", "INVITED_CAN_JOIN")},
			{
				PreConfig:          func() { env.Fake.SetStaleReads(100000) },
				Config:             cfg("two", "ALL_IN_DOMAIN_CAN_JOIN"),
				ExpectNonEmptyPlan: true, // refreshes still read the stale copies
			},
			{
				PreConfig: func() { env.Fake.SetStaleReads(0) },
				Config:    cfg("two", "ALL_IN_DOMAIN_CAN_JOIN"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
			},
		},
	})
}

// who_can_post_message against archive_only carried over from state.
func TestAccGroupSettings_postWhileArchiveOnlyInState(t *testing.T) {
	env := newTestEnv(t)
	email := env.email("arch")
	cfg := func(settings string) string {
		return env.config(`
resource "googleworkspace_group" "test" {
  email = %q
}
resource "googleworkspace_group_settings" "test" {
  email = googleworkspace_group.test.email
  %s
}
`, email, settings)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{Config: cfg(`archive_only = true`)},
			{
				Config:      cfg(`who_can_post_message = "ALL_MEMBERS_CAN_POST"`),
				ExpectError: regexp.MustCompile(`Archive-only groups can't accept posts`),
			},
			{Config: cfg("archive_only = false\n  who_can_post_message = \"ALL_MEMBERS_CAN_POST\"")},
		},
	})
}

// group_settings.id follows an email that is unknown until apply.
func TestAccGroupSettings_unknownEmail(t *testing.T) {
	env := newTestEnv(t)
	cfg := func(suffix string) string {
		return env.config(`
resource "terraform_data" "suffix" {
  input = %q
}
resource "googleworkspace_group" "test" {
  email = "%s-${terraform_data.suffix.output}@%s"
}
resource "googleworkspace_group_settings" "test" {
  email        = googleworkspace_group.test.email
  who_can_join = "INVITED_CAN_JOIN"
}
`, suffix, env.Prefix, env.Domain)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		ExternalProviders:        map[string]resource.ExternalProvider{},
		Steps: []resource.TestStep{
			{Config: cfg("a")},
			{Config: cfg("b")},
		},
	})
}

func TestAccGroup_emptyNameRejected(t *testing.T) {
	env := newTestEnv(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{{
			Config: env.config(`
resource "googleworkspace_group" "test" {
  email = %q
  name  = ""
}
`, env.email("noname")),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`(?s)name.*at least 1`),
		}},
	})
}

// A group renamed while Google adds the old address late, with
// security_group = false asserted after the rename.
func TestAccGroup_lateRenameAliasAndLabelLag(t *testing.T) {
	env := newTestEnv(t, func(q *fake.Quirks) {
		q.RenameKeepsAlias, q.RenameAliasLag, q.CloudIdentityLag = true, 3, 3
	})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{Config: env.config(`resource "googleworkspace_group" "test" {
  email   = %q
  aliases = []
}`, env.email("late"))},
			{Config: env.config(`resource "googleworkspace_group" "test" {
  email          = %q
  aliases        = []
  security_group = false
}`, env.email("late2"))},
		},
	})
}
