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
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	admin "google.golang.org/api/admin/directory/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace/fake"
)

const (
	privSvc  = "00haapch16h1ysv"
	roleAddr = "googleworkspace_role.test"
	raAddr   = "googleworkspace_role_assignment.test"
)

func roleConfig(env *testEnv, name, desc string, privs ...string) string {
	blocks := ""
	for _, p := range privs {
		blocks += "\n  privileges {\n    service_id     = \"" + privSvc + "\"\n    privilege_name = \"" + p + "\"\n  }"
	}
	return env.config(`
resource "googleworkspace_role" "test" {
  name        = %q
  description = %q
%s
}
`, name, desc, blocks)
}

func TestAccRole_basic(t *testing.T) {
	env := newTestEnv(t)
	name := env.Prefix
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: roleConfig(env, name, "first", "GROUPS_RETRIEVE"),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(roleAddr, tfjsonpath.New("is_system_role"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue(roleAddr, tfjsonpath.New("privileges"), knownvalue.SetSizeExact(1)),
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				Config: roleConfig(env, name+"-renamed", "", "GROUPS_RETRIEVE", "GROUPS_UPDATE"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(roleAddr, plancheck.ResourceActionUpdate),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(roleAddr, tfjsonpath.New("privileges"), knownvalue.SetSizeExact(2)),
					statecheck.ExpectKnownValue(roleAddr, tfjsonpath.New("description"), knownvalue.StringExact("")),
				},
			},
			{
				ResourceName:            roleAddr,
				ImportState:             true,
				ImportStateIdFunc:       func(*terraform.State) (string, error) { return name + "-renamed", nil },
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"timeouts"},
			},
			{
				Config:      roleConfig(env, name+"-renamed", "", "GROUPS_RETRIEVE", "NO_SUCH_PRIVILEGE"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Unknown privilege`),
			},
		},
	})
}

func TestAccRole_systemRoleIsReadOnly(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("uses the fake's seeded system role")
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: env.config(`
import {
  to = googleworkspace_role.test
  id = "_GROUPS_ADMIN_ROLE"
}
resource "googleworkspace_role" "test" {
  name        = "_GROUPS_ADMIN_ROLE"
  description = "Groups Administrator"
  privileges {
    service_id     = %q
    privilege_name = "GROUPS_ALL"
  }
}
`, privSvc),
			},
			{
				Config: env.config(`
resource "googleworkspace_role" "test" {
  name        = "_GROUPS_ADMIN_ROLE"
  description = "changed"
  privileges {
    service_id     = %q
    privilege_name = "GROUPS_ALL"
  }
}
`, privSvc),
				ExpectError: regexp.MustCompile(`System roles can't be changed`),
			},
			{Config: env.config(`
removed {
  from = googleworkspace_role.test
  lifecycle {
    destroy = false
  }
}
`)},
		},
	})
}

func TestAccRoleAssignment_basic(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("assigns roles to the fake's seeded users")
	}
	ouName := env.Prefix
	cfg := func(assignee, ou string) string {
		return env.config(`
resource "googleworkspace_role" "test" {
  name = %q
  privileges {
    service_id     = %q
    privilege_name = "ORGANIZATION_UNITS_RETRIEVE"
  }
}
resource "googleworkspace_org_unit" "scope" {
  name                 = %q
  parent_org_unit_path = "/"
}
resource "googleworkspace_role_assignment" "test" {
  role_id     = googleworkspace_role.test.id
  assigned_to = %q
  scope_type  = "ORG_UNIT"
  org_unit_id = %s
}
`, env.Prefix, privSvc, ouName, assignee, ou)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: cfg("alice@"+fake.PrimaryDomain, "googleworkspace_org_unit.scope.org_unit_id"),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(raAddr, tfjsonpath.New("assignee_id"), knownvalue.StringExact("100000000000000000011")),
					statecheck.ExpectKnownValue(raAddr, tfjsonpath.New("assignee_type"), knownvalue.StringExact("user")),
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			// The same assignee written as an ID, and the org unit without its
			// prefix, are not changes Google sees.
			{
				Config: cfg("100000000000000000011", `trimprefix(googleworkspace_org_unit.scope.org_unit_id, "id:")`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(raAddr, plancheck.ResourceActionUpdate),
				}},
			},
			{
				Config: cfg("bob@"+fake.PrimaryDomain, "googleworkspace_org_unit.scope.org_unit_id"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(raAddr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
			},
			{
				ResourceName:            raAddr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"timeouts", "assigned_to"},
			},
		},
	})
}

func TestAccRoleAssignment_scopeValidation(t *testing.T) {
	env := newTestEnv(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{{
			Config: env.config(`
resource "googleworkspace_role_assignment" "test" {
  role_id     = "1003"
  assigned_to = "alice@example.com"
  scope_type  = "ORG_UNIT"
}
`),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`ORG_UNIT scope needs org_unit_id`),
		}},
	})
}

const memberAddr = "googleworkspace_group_member.test"

func TestAccGroupMember_basic(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("adds the fake's seeded users")
	}
	group := env.email("members")
	cfg := func(groupRef, role string) string {
		return env.config(`
resource "googleworkspace_group" "g" {
  email = %q
}
resource "googleworkspace_group_member" "test" {
  group_id = %s
  email    = "Alice@%s"
  role     = %q
}
`, group, groupRef, fake.PrimaryDomain, role)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: cfg("googleworkspace_group.g.email", "MEMBER"),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(memberAddr, tfjsonpath.New("type"), knownvalue.StringExact("USER")),
					statecheck.ExpectKnownValue(memberAddr, tfjsonpath.New("delivery_settings"), knownvalue.StringExact("ALL_MAIL")),
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				Config: cfg("googleworkspace_group.g.id", "MANAGER"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(memberAddr, plancheck.ResourceActionUpdate),
				}},
			},
			{
				ResourceName:            memberAddr,
				ImportState:             true,
				ImportStateIdFunc:       func(*terraform.State) (string, error) { return group + "/alice@" + fake.PrimaryDomain, nil },
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"timeouts", "group_id", "email"},
			},
		},
	})
}

const membersAddr = "googleworkspace_group_members.test"

func TestAccGroupMembers_authoritative(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("adds the fake's seeded users")
	}
	group := env.email("all")
	cfg := func(members string) string {
		return env.config(`
resource "googleworkspace_group" "g" {
  email = %q
}
resource "googleworkspace_group_members" "test" {
  group_id = googleworkspace_group.g.id
  %s
}
`, group, members)
	}
	alice := `members {
    email = "alice@` + fake.PrimaryDomain + `"
  }`
	bobOwner := `members {
    email = "bob@` + fake.PrimaryDomain + `"
    role  = "OWNER"
  }`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: cfg(alice + "\n  " + bobOwner),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(membersAddr, tfjsonpath.New("members"), knownvalue.SetSizeExact(2)),
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			// A member added in the console is removed again.
			{
				PreConfig: func() { env.Fake.AddMember(group, "external@example.net", "MEMBER") },
				Config:    cfg(alice + "\n  " + bobOwner),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(membersAddr, plancheck.ResourceActionUpdate),
				}},
			},
			{
				Config: cfg(alice),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(membersAddr, tfjsonpath.New("members"), knownvalue.SetSizeExact(1)),
				},
			},
			{
				ResourceName:            membersAddr,
				ImportState:             true,
				ImportStateIdFunc:       func(*terraform.State) (string, error) { return group, nil },
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"timeouts", "group_id"},
			},
		},
	})
}

// After an ambiguous insert, an existing role with the same name but other
// privileges is a conflict, not ours to adopt.
func TestAccRole_ambiguousInsertDoesNotHijack(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("injects failures into the fake")
	}
	name := env.Prefix
	if _, err := env.Client.Directory.Roles.Insert(env.Client.CustomerID, &admin.Role{RoleName: name,
		RolePrivileges: []*admin.RoleRolePrivileges{{ServiceId: privSvc, PrivilegeName: "GROUPS_UPDATE"}}}).Do(); err != nil {
		t.Fatal(err)
	}
	var n atomic.Int32
	env.Fake.SetInject(func(method string, _ *http.Request) *fake.Failure {
		if method == "roles.insert" && n.Add(1) == 1 {
			return &fake.Failure{Status: 503, Reason: "backendError", Message: "Backend Error"}
		}
		return nil
	})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{{
			Config:      roleConfig(env, name, "", "GROUPS_RETRIEVE"),
			ExpectError: regexp.MustCompile(`the name is taken`),
		}},
	})
}

// Renaming a group keeps its memberships and role assignments in place.
func TestAccGroupRenameKeepsReferences(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("uses the fake's seeded users and roles")
	}
	// group_member and group_members get separate groups: managing one
	// member with both makes their creates race.
	cfg := func(stage string) string {
		return env.config(`
resource "googleworkspace_group" "g" {
  email = %q
}
resource "googleworkspace_group" "g2" {
  email = %q
}
resource "googleworkspace_group_member" "m" {
  group_id = googleworkspace_group.g.email
  email    = "alice@%[3]s"
}
resource "googleworkspace_group_members" "all" {
  group_id = googleworkspace_group.g2.email
  members {
    email = "alice@%[3]s"
  }
}
resource "googleworkspace_role_assignment" "ra" {
  role_id     = "1003"
  assigned_to = googleworkspace_group.g.email
}
`, env.email(stage), env.email(stage+"2"), fake.PrimaryDomain)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{Config: cfg("before")},
			{
				Config: cfg("after"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("googleworkspace_group_member.m", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("googleworkspace_group_members.all", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("googleworkspace_role_assignment.ra", plancheck.ResourceActionUpdate),
				}},
			},
		},
	})
}

// A member added by an alias stays matched to its member.
func TestAccGroupMembers_alias(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("uses the fake's user aliases")
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{{
			Config: env.config(`
resource "googleworkspace_group" "g" {
  email = %q
}
resource "googleworkspace_group_member" "m" {
  group_id = googleworkspace_group.g.id
  email    = "alice.alias@%[2]s"
}
resource "googleworkspace_group" "g2" {
  email = %q
}
resource "googleworkspace_group_members" "all" {
  group_id = googleworkspace_group.g2.id
  members {
    email = "alice.alias@%[2]s"
  }
}
`, env.email("alias1"), fake.PrimaryDomain, env.email("alias2")),
			ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
		}},
	})
}

// Clearing a description while reads lag saves what was written.
func TestAccRole_clearDescriptionWithStaleReads(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("uses the fake's stale reads")
	}
	name := env.Prefix
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{Config: roleConfig(env, name, "first", "GROUPS_RETRIEVE")},
			{
				PreConfig:          func() { env.Fake.SetStaleReads(100000) },
				Config:             roleConfig(env, name, "", "GROUPS_RETRIEVE"),
				ExpectNonEmptyPlan: true,
			},
			{
				PreConfig: func() { env.Fake.SetStaleReads(0) },
				Config:    roleConfig(env, name, "", "GROUPS_RETRIEVE"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
			},
		},
	})
}
