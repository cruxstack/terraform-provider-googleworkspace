// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"fmt"
	"regexp"
	"strings"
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

const groupAddr = "googleworkspace_group.test"

func TestAccGroup_basic(t *testing.T) {
	env := newTestEnv(t, func(q *fake.Quirks) { q.ReadLag = 2; q.RenameKeepsAlias = true })
	email := env.email("grp")
	renamed := env.email("grp2")
	alias1, alias2 := env.email("a1"), env.email("a2")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		CheckDestroy:             env.checkGroupGone(email, renamed),
		Steps: []resource.TestStep{
			{
				// Mixed case in config, lowercase at Google: no diff.
				Config: env.config(`
resource "googleworkspace_group" "test" {
  email       = %q
  name        = "Test group"
  description = "first"
  aliases     = [%q, %q]
}
`, strings.ToUpper(email[:3])+email[3:], strings.ToUpper(alias2), alias1),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(groupAddr, tfjsonpath.New("aliases"), knownvalue.SetSizeExact(2)),
					statecheck.ExpectKnownValue(groupAddr, tfjsonpath.New("admin_created"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue(groupAddr, tfjsonpath.New("security_group"), knownvalue.Null()),
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			// Leaving out name, description and aliases leaves them alone.
			{
				Config: env.config(`
resource "googleworkspace_group" "test" {
  email = %q
}
`, email),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(groupAddr, plancheck.ResourceActionUpdate)}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(groupAddr, tfjsonpath.New("name"), knownvalue.StringExact("Test group")),
					statecheck.ExpectKnownValue(groupAddr, tfjsonpath.New("aliases"), knownvalue.SetSizeExact(2)),
				},
			},
			// Rename in place; managed aliases drop the old address Google keeps.
			{
				Config: env.config(`
resource "googleworkspace_group" "test" {
  email       = %q
  description = ""
  aliases     = [%q]
}
`, renamed, alias1),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(groupAddr, plancheck.ResourceActionUpdate)}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(groupAddr, tfjsonpath.New("aliases"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact(alias1)})),
					statecheck.ExpectKnownValue(groupAddr, tfjsonpath.New("description"), knownvalue.StringExact("")),
				},
			},
			{
				ResourceName:            groupAddr,
				ImportState:             true,
				ImportStateIdFunc:       func(*terraform.State) (string, error) { return renamed, nil },
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"timeouts", "security_group"},
			},
			// Import by alias, through an import block.
			{
				Config: env.config(`
resource "googleworkspace_group" "test" {
  email       = %q
  description = ""
  aliases     = [%q]
}
`, renamed, alias1),
				ResourceName:    groupAddr,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   alias1,
			},
			// Drift: an alias added in the console is removed again.
			{
				PreConfig: func() { env.addGroupAlias(renamed, env.email("console")) },
				Config: env.config(`
resource "googleworkspace_group" "test" {
  email       = %q
  description = ""
  aliases     = [%q]
}
`, renamed, alias1),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(groupAddr, plancheck.ResourceActionUpdate)}},
			},
		},
	})
}

func TestAccGroup_renameWithUnmanagedAliases(t *testing.T) {
	env := newTestEnv(t, func(q *fake.Quirks) { q.RenameKeepsAlias = true })
	email, renamed := env.email("old"), env.email("new")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{Config: env.config(`resource "googleworkspace_group" "test" { email = %q }`, email)},
			{
				Config: env.config(`resource "googleworkspace_group" "test" { email = %q }`, renamed),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectUnknownValue(groupAddr, tfjsonpath.New("aliases")),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(groupAddr, tfjsonpath.New("aliases"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact(email)})),
				},
			},
		},
	})
}

func TestAccGroup_securityLabel(t *testing.T) {
	env := newTestEnv(t, func(q *fake.Quirks) { q.CloudIdentityLag = 2 })
	email := env.email("sec")
	plain := env.email("plain")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: env.config(`
resource "googleworkspace_group" "test" {
  email          = %q
  security_group = true
}
resource "googleworkspace_group" "plain" {
  email          = %q
  security_group = false
}
`, email, plain),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(groupAddr, tfjsonpath.New("security_group"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue("googleworkspace_group.plain", tfjsonpath.New("security_group"), knownvalue.Bool(false)),
				},
			},
			{
				Config: env.config(`
resource "googleworkspace_group" "test" {
  email          = %q
  security_group = false
}
resource "googleworkspace_group" "plain" {
  email          = %q
  security_group = false
}
`, email, plain),
				ExpectError: regexp.MustCompile(`Google can't remove a security label`),
			},
			// Omitting the attribute stops managing it, with no Cloud Identity call.
			{
				Config: env.config(`
resource "googleworkspace_group" "test" {
  email = %q
}
resource "googleworkspace_group" "plain" {
  email = %q
}
`, email, plain),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

func TestAccGroup_importSecurityGroup(t *testing.T) {
	env := newTestEnv(t)
	email := env.email("imp")
	g, err := env.Client.Directory.Groups.Insert(&admin.Group{Email: email}).Do()
	if err != nil {
		t.Fatal(err)
	}
	env.Fake.AddSecurityLabel(email)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: env.config(`
import {
  to = googleworkspace_group.test
  id = %q
}
resource "googleworkspace_group" "test" {
  email          = %q
  security_group = true
}
`, g.Id, email),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(groupAddr, plancheck.ResourceActionNoop),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(groupAddr, tfjsonpath.New("security_group"), knownvalue.Bool(true)),
				},
			},
			{
				Config: env.config(`
resource "googleworkspace_group" "test" {
  email          = %q
  security_group = false
}
`, email),
				ExpectError: regexp.MustCompile(`Google can't remove a security label`),
			},
		},
	})
}

func TestAccGroup_missingScopeFailsAtPlan(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("needs the fake's token table")
	}
	env.Fake.AddToken("read-only", fake.AdminEmail, "admin.directory.group.readonly")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
provider "googleworkspace" {
  access_token = "read-only"
}
resource "googleworkspace_group" "test" {
  email = %q
}
`, env.email("scope")),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`(?s)Missing OAuth scope.*admin\.directory\.group`),
		}},
	})
}

func TestAccGroup_conflictSuggestsImport(t *testing.T) {
	env := newTestEnv(t)
	email := env.email("dup")
	if _, err := env.Client.Directory.Groups.Insert(&admin.Group{Email: email}).Do(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = env.Client.Directory.Groups.Delete(email).Do() })
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{{
			Config:      env.config(`resource "googleworkspace_group" "test" { email = %q }`, email),
			ExpectError: regexp.MustCompile(`(?s)already.*import \{`),
		}},
	})
}

func (e *testEnv) addGroupAlias(group, alias string) {
	e.t.Helper()
	if _, err := e.Client.Directory.Groups.Aliases.Insert(group, &admin.Alias{Alias: alias}).Do(); err != nil {
		e.t.Fatal(err)
	}
}

func (e *testEnv) checkGroupGone(emails ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		for _, m := range emails {
			if _, err := e.Client.Directory.Groups.Get(m).Do(); err == nil {
				return fmt.Errorf("group %s still exists", m)
			}
		}
		return nil
	}
}
