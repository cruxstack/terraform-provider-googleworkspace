// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	admin "google.golang.org/api/admin/directory/v1"
	"google.golang.org/api/groupssettings/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace/fake"
)

const gsAddr = "googleworkspace_group_settings.test"

func TestAccGroupSettings_basic(t *testing.T) {
	env := newTestEnv(t, func(q *fake.Quirks) { q.SettingsLag = 3 })
	email := env.email("gs")
	renamed := env.email("gs2")
	cfg := func(addr, settings string) string {
		return env.config(`
resource "googleworkspace_group" "test" {
  email = %q
}
resource "googleworkspace_group_settings" "test" {
  email = googleworkspace_group.test.email
  %s
}
`, addr, settings)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: cfg(email, `
  who_can_join         = "INVITED_CAN_JOIN"
  allow_web_posting    = false
  custom_footer_text   = "footer"
`),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(gsAddr, tfjsonpath.New("who_can_join"), knownvalue.StringExact("INVITED_CAN_JOIN")),
					statecheck.ExpectKnownValue(gsAddr, tfjsonpath.New("allow_web_posting"), knownvalue.Bool(false)),
					// Unconfigured settings keep Google's values.
					statecheck.ExpectKnownValue(gsAddr, tfjsonpath.New("spam_moderation_level"), knownvalue.StringExact("MODERATE")),
					statecheck.ExpectKnownValue(gsAddr, tfjsonpath.New("primary_language"), knownvalue.StringExact("en_US")),
					statecheck.ExpectKnownValue(gsAddr, tfjsonpath.New("id"), knownvalue.StringExact(email)),
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			// archive_only rewrites who_can_post_message; leaving the latter out is fine.
			{
				Config: cfg(email, `
  who_can_join       = "INVITED_CAN_JOIN"
  archive_only       = true
  custom_footer_text = ""
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectUnknownValue(gsAddr, tfjsonpath.New("who_can_post_message")),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(gsAddr, tfjsonpath.New("who_can_post_message"), knownvalue.StringExact("NONE_CAN_POST")),
					statecheck.ExpectKnownValue(gsAddr, tfjsonpath.New("custom_footer_text"), knownvalue.StringExact("")),
					statecheck.ExpectKnownValue(gsAddr, tfjsonpath.New("allow_web_posting"), knownvalue.Bool(false)),
				},
			},
			// The settings follow a group rename in place.
			{
				Config: cfg(renamed, `
  who_can_join = "INVITED_CAN_JOIN"
  archive_only = true
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(gsAddr, plancheck.ResourceActionUpdate),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(gsAddr, tfjsonpath.New("id"), knownvalue.StringExact(renamed)),
				},
			},
			{
				ResourceName:            gsAddr,
				ImportState:             true,
				ImportStateIdFunc:       func(*terraform.State) (string, error) { return renamed, nil },
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"timeouts"},
			},
			// Drift on a managed setting is put back; on an unmanaged one it's left.
			{
				PreConfig: func() {
					env.patchSettings(renamed, &groupssettings.Groups{WhoCanJoin: "ANYONE_CAN_JOIN", ReplyTo: "REPLY_TO_LIST"})
				},
				Config: cfg(renamed, `
  who_can_join = "INVITED_CAN_JOIN"
  archive_only = true
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(gsAddr, plancheck.ResourceActionUpdate),
					plancheck.ExpectKnownValue(gsAddr, tfjsonpath.New("reply_to"), knownvalue.StringExact("REPLY_TO_LIST")),
					plancheck.ExpectKnownValue(gsAddr, tfjsonpath.New("custom_roles_enabled_for_settings_to_be_merged"), knownvalue.Bool(false)),
				}},
			},
		},
	})
}

func TestAccGroupSettings_adoptLeavesOthersAlone(t *testing.T) {
	env := newTestEnv(t)
	email := env.email("adopt")
	if _, err := env.Client.Directory.Groups.Insert(&admin.Group{Email: email}).Do(); err != nil {
		t.Fatal(err)
	}
	env.patchSettings(email, &groupssettings.Groups{WhoCanViewGroup: "ALL_IN_DOMAIN_CAN_VIEW", IncludeInGlobalAddressList: "false"})
	t.Cleanup(func() { _ = env.Client.Directory.Groups.Delete(email).Do() })
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{{
			Config: env.config(`
import {
  to = googleworkspace_group_settings.test
  id = %q
}
resource "googleworkspace_group_settings" "test" {
  email        = %q
  who_can_join = "ALL_IN_DOMAIN_CAN_JOIN"
}
`, email, email),
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(gsAddr, tfjsonpath.New("who_can_join"), knownvalue.StringExact("ALL_IN_DOMAIN_CAN_JOIN")),
				statecheck.ExpectKnownValue(gsAddr, tfjsonpath.New("who_can_view_group"), knownvalue.StringExact("ALL_IN_DOMAIN_CAN_VIEW")),
				statecheck.ExpectKnownValue(gsAddr, tfjsonpath.New("include_in_global_address_list"), knownvalue.Bool(false)),
			},
		}},
	})
}

func TestAccGroupSettings_validation(t *testing.T) {
	env := newTestEnv(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: env.config(`
resource "googleworkspace_group_settings" "test" {
  email                = "x@example.com"
  archive_only         = true
  who_can_post_message = "ALL_MEMBERS_CAN_POST"
}
`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Archive-only groups can't accept posts`),
			},
			{
				Config: env.config(`
resource "googleworkspace_group_settings" "test" {
  email    = "x@example.com"
  reply_to = "REPLY_TO_CUSTOM"
}
`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`REPLY_TO_CUSTOM needs custom_reply_to`),
			},
			{
				Config: env.config(`
resource "googleworkspace_group_settings" "test" {
  email        = "x@example.com"
  who_can_join = "invited_can_join"
}
`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`value must be one of`),
			},
		},
	})
}

func TestAccGroupSettings_groupDeletedOutOfBand(t *testing.T) {
	env := newTestEnv(t)
	email := env.email("gone")
	cfg := env.config(`
resource "googleworkspace_group" "test" {
  email = %q
}
resource "googleworkspace_group_settings" "test" {
  email        = googleworkspace_group.test.email
  who_can_join = "INVITED_CAN_JOIN"
}
`, email)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				PreConfig: func() {
					if err := env.Client.Directory.Groups.Delete(email).Do(); err != nil {
						t.Fatal(err)
					}
				},
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(groupAddr, plancheck.ResourceActionCreate),
					plancheck.ExpectResourceAction(gsAddr, plancheck.ResourceActionCreate),
				}},
			},
		},
	})
}

func (e *testEnv) patchSettings(email string, body *groupssettings.Groups) {
	e.t.Helper()
	if _, err := e.Client.GroupsSettings.Groups.Patch(email, body).Do(); err != nil {
		e.t.Fatal(err)
	}
}
