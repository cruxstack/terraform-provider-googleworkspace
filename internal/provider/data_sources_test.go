// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace/fake"
)

func TestAccDataSources(t *testing.T) {
	env := newTestEnv(t)
	p := env.Prefix
	email := env.email("ds")
	alias := env.email("dsalias")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: env.config(`
resource "googleworkspace_org_unit" "parent" {
  name                 = %[1]q
  parent_org_unit_path = "/"
}
resource "googleworkspace_org_unit" "child" {
  name                 = "child"
  parent_org_unit_path = googleworkspace_org_unit.parent.org_unit_path
}
resource "googleworkspace_group" "g" {
  email   = %[2]q
  name    = "DS group"
  aliases = [%[3]q]
}

data "googleworkspace_customer" "c" {}

data "googleworkspace_org_unit" "root" {
  org_unit_path = "/"
}
data "googleworkspace_org_unit" "by_id" {
  org_unit_id = googleworkspace_org_unit.child.org_unit_id
}
data "googleworkspace_org_units" "all" {
  parent_org_unit_path = googleworkspace_org_unit.parent.org_unit_path
  type                 = "all_including_parent"
  depends_on           = [googleworkspace_org_unit.child]
}
data "googleworkspace_group" "by_alias" {
  email                  = one(googleworkspace_group.g.aliases)
  include_security_label = true
}
data "googleworkspace_groups" "mine" {
  query      = "email:%[1]s*"
  depends_on = [googleworkspace_group.g]
}
data "googleworkspace_domain" "primary" {
  domain_name = data.googleworkspace_customer.c.customer_domain
}
data "googleworkspace_privileges" "all" {}
data "googleworkspace_roles" "all" {}
data "googleworkspace_role_assignments" "help_desk" {
  role_id = "1003"
}
`, p, email, alias),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("data.googleworkspace_org_unit.root", tfjsonpath.New("org_unit_path"), knownvalue.StringExact("/")),
					statecheck.ExpectKnownValue("data.googleworkspace_org_unit.by_id", tfjsonpath.New("org_unit_path"), knownvalue.StringExact("/"+p+"/child")),
					statecheck.ExpectKnownValue("data.googleworkspace_org_units.all", tfjsonpath.New("org_units"), knownvalue.ListSizeExact(2)),
					statecheck.ExpectKnownValue("data.googleworkspace_group.by_alias", tfjsonpath.New("email"), knownvalue.StringExact(email)),
					statecheck.ExpectKnownValue("data.googleworkspace_group.by_alias", tfjsonpath.New("security_group"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue("data.googleworkspace_groups.mine", tfjsonpath.New("groups"), knownvalue.ListSizeExact(1)),
					statecheck.ExpectKnownValue("data.googleworkspace_domain.primary", tfjsonpath.New("is_primary"), knownvalue.Bool(true)),
				},
			},
		},
	})
}

func TestAccDataSources_fakeOnly(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("checks the fake's seeded roles")
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: env.config(`
data "googleworkspace_customer" "c" {}
data "googleworkspace_privileges" "all" {}
data "googleworkspace_roles" "all" {}
data "googleworkspace_role_assignments" "help_desk" {
  role_id = "1003"
}
data "googleworkspace_role_assignments" "admin" {
  user_key = %q
}
`, fake.AdminEmail),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("data.googleworkspace_customer.c", tfjsonpath.New("id"), knownvalue.StringExact(fake.CustomerID)),
					statecheck.ExpectKnownValue("data.googleworkspace_privileges.all", tfjsonpath.New("items"), knownvalue.ListSizeExact(5)),
					statecheck.ExpectKnownValue("data.googleworkspace_roles.all", tfjsonpath.New("roles"), knownvalue.ListSizeExact(3)),
					// Two assignments, found across pages that are empty after filtering.
					statecheck.ExpectKnownValue("data.googleworkspace_role_assignments.help_desk", tfjsonpath.New("role_assignments"), knownvalue.ListSizeExact(2)),
					statecheck.ExpectKnownValue("data.googleworkspace_role_assignments.admin", tfjsonpath.New("role_assignments"), knownvalue.ListSizeExact(2)),
				},
			},
		},
	})
}

func TestAccDataSources_notFound(t *testing.T) {
	env := newTestEnv(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config:      env.config(`data "googleworkspace_group" "x" { email = "%s-missing@%s" }`, env.Prefix, env.Domain),
				ExpectError: regexp.MustCompile(`Group ".*" not found`),
			},
			{
				Config:      env.config(`data "googleworkspace_org_unit" "x" { org_unit_path = "/%s-missing" }`, env.Prefix),
				ExpectError: regexp.MustCompile(`Org unit ".*" not found`),
			},
		},
	})
}
