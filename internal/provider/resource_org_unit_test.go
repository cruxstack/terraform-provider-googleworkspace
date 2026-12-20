// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"fmt"
	"regexp"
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

const ouAddr = "googleworkspace_org_unit.test"

var idPrefixRE = regexp.MustCompile(`^id:`)

func TestAccOrgUnit_basic(t *testing.T) {
	env := newTestEnv(t, func(q *fake.Quirks) { q.ReadLag = 2; q.OrgUnitLoginRequired = 1 })
	name := env.Prefix
	path := "/" + name

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		CheckDestroy:             env.checkOrgUnitGone(path),
		Steps: []resource.TestStep{
			{
				Config: env.config(`
resource "googleworkspace_org_unit" "test" {
  name                 = %q
  parent_org_unit_path = "/"
  description          = "first"
}
`, name),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(ouAddr, tfjsonpath.New("org_unit_path"), knownvalue.StringExact(path)),
					statecheck.ExpectKnownValue(ouAddr, tfjsonpath.New("parent_org_unit_path"), knownvalue.StringExact("/")),
					statecheck.ExpectKnownValue(ouAddr, tfjsonpath.New("org_unit_id"), knownvalue.StringRegexp(idPrefixRE)),
					statecheck.ExpectKnownValue(ouAddr, tfjsonpath.New("description"), knownvalue.StringExact("first")),
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			// Omitting description leaves it alone.
			{
				Config: env.config(`
resource "googleworkspace_org_unit" "test" {
  name                 = %q
  parent_org_unit_path = "/"
}
`, name),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(ouAddr, tfjsonpath.New("description"), knownvalue.StringExact("first")),
				},
			},
			// Rename and clear the description in place.
			{
				Config: env.config(`
resource "googleworkspace_org_unit" "test" {
  name                 = "%s-renamed"
  parent_org_unit_path = "/"
  description          = ""
}
`, name),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(ouAddr, plancheck.ResourceActionUpdate),
					plancheck.ExpectUnknownValue(ouAddr, tfjsonpath.New("org_unit_path")),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(ouAddr, tfjsonpath.New("org_unit_path"), knownvalue.StringExact(path+"-renamed")),
					statecheck.ExpectKnownValue(ouAddr, tfjsonpath.New("description"), knownvalue.StringExact("")),
				},
			},
			{
				ResourceName:            ouAddr,
				ImportState:             true,
				ImportStateIdFunc:       func(*terraform.State) (string, error) { return path + "-renamed", nil },
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"timeouts"},
			},
			// Drift: a description changed in the console is put back.
			{
				PreConfig: func() { env.patchOrgUnit(path+"-renamed", &admin.OrgUnit{Description: "console"}) },
				Config: env.config(`
resource "googleworkspace_org_unit" "test" {
  name                 = "%s-renamed"
  parent_org_unit_path = "/"
  description          = ""
}
`, name),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(ouAddr, plancheck.ResourceActionUpdate),
				}},
			},
		},
	})
}

func TestAccOrgUnit_moveAndNewParentInOneApply(t *testing.T) {
	env := newTestEnv(t)
	p := env.Prefix
	cfg := func(parent string) string {
		return env.config(`
resource "googleworkspace_org_unit" "a" {
  name                 = "%[1]s-a"
  parent_org_unit_path = "/"
}

resource "googleworkspace_org_unit" "b" {
  name                 = "%[1]s-b"
  parent_org_unit_path = "/"
}

# The parent path is a literal, as when OUs are keyed by path, so Terraform
# doesn't order the two creates.
resource "googleworkspace_org_unit" "child" {
  name                 = "child"
  parent_org_unit_path = %[2]q
}
`, p, parent)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: cfg("/" + p + "-a"),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("googleworkspace_org_unit.child", tfjsonpath.New("org_unit_path"), knownvalue.StringExact("/"+p+"-a/child")),
				},
			},
			{
				Config: cfg("/" + p + "-b"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("googleworkspace_org_unit.child", plancheck.ResourceActionUpdate),
					plancheck.ExpectUnknownValue("googleworkspace_org_unit.child", tfjsonpath.New("parent_org_unit_id")),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("googleworkspace_org_unit.child", tfjsonpath.New("org_unit_path"), knownvalue.StringExact("/"+p+"-b/child")),
				},
			},
			// Case and trailing slashes in the parent path aren't changes.
			{
				Config:           cfg("/" + p + "-B/"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("googleworkspace_org_unit.child", plancheck.ResourceActionUpdate)}},
			},
		},
	})
}

func TestAccOrgUnit_importByID(t *testing.T) {
	env := newTestEnv(t)
	name := env.Prefix
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: env.config(`
resource "googleworkspace_org_unit" "test" {
  name                 = %q
  parent_org_unit_path = "/"
}
`, name),
			},
			{
				ResourceName:            ouAddr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"timeouts"},
			},
			{
				Config: env.config(`
resource "googleworkspace_org_unit" "test" {
  name                 = %q
  parent_org_unit_path = "/"
}
`, name),
				ResourceName:    ouAddr,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   "/" + name,
			},
		},
	})
}

func TestAccOrgUnit_outOfBandDelete(t *testing.T) {
	env := newTestEnv(t)
	name := env.Prefix
	cfg := env.config(`
resource "googleworkspace_org_unit" "test" {
  name                 = %q
  parent_org_unit_path = "/"
}
`, name)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				PreConfig: func() { env.deleteOrgUnit("/" + name) },
				Config:    cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(ouAddr, plancheck.ResourceActionCreate),
				}},
			},
		},
	})
}

func (e *testEnv) patchOrgUnit(path string, body *admin.OrgUnit) {
	e.t.Helper()
	ou, err := getOrgUnitByPath(e.ctx(), e.Client, path)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.Client.Directory.Orgunits.Patch(e.Client.CustomerID, ou.OrgUnitId, body).Do(); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testEnv) deleteOrgUnit(path string) {
	e.t.Helper()
	ou, err := getOrgUnitByPath(e.ctx(), e.Client, path)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.Client.Directory.Orgunits.Delete(e.Client.CustomerID, ou.OrgUnitId).Do(); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testEnv) checkOrgUnitGone(paths ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		for _, p := range paths {
			if _, err := getOrgUnitByPath(e.ctx(), e.Client, p); err == nil {
				return fmt.Errorf("org unit %s still exists", p)
			}
		}
		return nil
	}
}
