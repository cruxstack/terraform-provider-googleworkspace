// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

const chromeAddr = "googleworkspace_chrome_policy.test"

func chromeOUConfig(env *testEnv, policies string) string {
	return env.config(`
resource "googleworkspace_org_unit" "ou" {
  name                 = %q
  parent_org_unit_path = "/"
}
resource "googleworkspace_chrome_policy" "test" {
  org_unit_id = googleworkspace_org_unit.ou.org_unit_id
%s
}
`, env.Prefix, policies)
}

func chromePolicyBlock(schema string, values ...string) string {
	return "  policies {\n    schema_name = \"" + schema + "\"\n    schema_values = {\n      " +
		strings.Join(values, "\n      ") + "\n    }\n  }"
}

func TestAccChromePolicy_orgUnit(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("uses the fake's policy schemas")
	}
	maxConn := func(n string) string {
		return chromePolicyBlock("chrome.users.MaxConnectionsPerProxy", "maxConnectionsPerProxy = jsonencode("+n+")")
	}
	cache := chromePolicyBlock("chrome.users.DiskCacheSize", "diskCacheSize = jsonencode(104857600)")
	blocklist := chromePolicyBlock("chrome.users.UrlBlocklist", `urlBlocklist = jsonencode(["example.com", "example.org"])`)
	var ouID string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				// INT64 comes back as a string; it must not show as a diff.
				Config: chromeOUConfig(env, maxConn("34")+"\n"+cache),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(chromeAddr, tfjsonpath.New("policies"), knownvalue.ListSizeExact(2)),
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check: func(s *terraform.State) error {
					ouID = s.RootModule().Resources[chromeAddr].Primary.ID
					return nil
				},
			},
			// Change one value, drop one schema, add another.
			{
				Config: chromeOUConfig(env, maxConn("20")+"\n"+blocklist),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(chromeAddr, plancheck.ResourceActionUpdate),
				}},
			},
			// A value changed in the console is put back.
			{
				PreConfig: func() {
					env.Fake.SetChromePolicy("orgunits/"+ouID, nil, "chrome.users.MaxConnectionsPerProxy", map[string]any{"maxConnectionsPerProxy": 99})
				},
				Config: chromeOUConfig(env, maxConn("20")+"\n"+blocklist),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(chromeAddr, plancheck.ResourceActionUpdate),
				}},
			},
			// A policy reverted in the console (now only inherited) is set again.
			{
				PreConfig: func() {
					env.Fake.SetChromePolicy("orgunits/root", nil, "chrome.users.UrlBlocklist", map[string]any{"urlBlocklist": []string{"x.com"}})
					env.Fake.SetChromePolicy("orgunits/"+ouID, nil, "chrome.users.UrlBlocklist", nil)
				},
				Config: chromeOUConfig(env, maxConn("20")+"\n"+blocklist),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(chromeAddr, plancheck.ResourceActionUpdate),
				}},
			},
			{
				ResourceName: chromeAddr,
				ImportState:  true,
				ImportStateIdFunc: func(*terraform.State) (string, error) {
					return ouID + "/chrome.users.MaxConnectionsPerProxy,chrome.users.UrlBlocklist", nil
				},
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"timeouts", "org_unit_id"},
			},
		},
	})
}

func TestAccChromePolicy_validation(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("uses the fake's policy schemas")
	}
	cases := map[string]struct{ policy, want string }{
		"unknown field": {chromePolicyBlock("chrome.users.MaxConnectionsPerProxy", "maxConnections = jsonencode(3)"), `has no field "maxConnections"`},
		"INT32 float":   {chromePolicyBlock("chrome.users.MaxConnectionsPerProxy", "maxConnectionsPerProxy = jsonencode(3.5)"), `must be a whole number`},
		"bool":          {chromePolicyBlock("chrome.users.BookmarkBarEnabled", `bookmarkBarEnabled = jsonencode("yes")`), `must be true or false`},
		"enum":          {chromePolicyBlock("chrome.users.SafeBrowsingProtectionLevel", `safeBrowsingProtectionLevel = jsonencode("MAX")`), `must be one of SAFE_BROWSING`},
		"repeated":      {chromePolicyBlock("chrome.users.UrlBlocklist", `urlBlocklist = jsonencode("example.com")`), `must be a list`},
		"target key":    {chromePolicyBlock("chrome.users.apps.InstallType", `appInstallType = jsonencode("FORCED")`), `needs the target key "app_id"`},
		"message field": {chromePolicyBlock("chrome.users.Wallpaper", `wallpaperImage = jsonencode({ url = "x" })`), `has no field "url"`},
	}
	var steps []resource.TestStep
	for _, c := range cases {
		steps = append(steps, resource.TestStep{
			Config:      chromeOUConfig(env, c.policy),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(strings.ReplaceAll(regexp.QuoteMeta(c.want), " ", `\s+`)),
		})
	}
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: env.Factory, Steps: steps})
}

func TestAccChromePolicy_deprecatedWarns(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("uses the fake's policy schemas")
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{{
			Config: chromeOUConfig(env, chromePolicyBlock("chrome.users.OldProxyLimit", "oldProxyLimit = jsonencode(5)")),
		}},
	})
}

func TestAccChromeGroupPolicy_appsAndPriority(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("uses the fake's policy schemas")
	}
	app := "chrome:aaaabbbbccccddddeeeeffffgggghhhh"
	cfg := func(order string) string {
		return env.config(`
resource "googleworkspace_group" "a" {
  email = %[1]q
}
resource "googleworkspace_group" "b" {
  email = %[2]q
}
resource "googleworkspace_chrome_group_policy" "a" {
  group_id = googleworkspace_group.a.email
  additional_target_keys {
    target_key   = "app_id"
    target_value = %[3]q
  }
  policies {
    schema_name   = "chrome.users.apps.InstallType"
    schema_values = { appInstallType = jsonencode("FORCED") }
  }
}
resource "googleworkspace_chrome_group_policy" "b" {
  group_id = googleworkspace_group.b.id
  additional_target_keys {
    target_key   = "app_id"
    target_value = %[3]q
  }
  policies {
    schema_name   = "chrome.users.apps.InstallType"
    schema_values = { appInstallType = jsonencode("BLOCKED") }
  }
}
resource "googleworkspace_chrome_policy_group_priority_ordering" "test" {
  policy_schema = "chrome.users.apps.InstallType"
  policy_target_key {
    target_resource             = ""
    additional_target_key_names = { app_id = %[3]q }
  }
  group_ids  = %[4]s
  depends_on = [googleworkspace_chrome_group_policy.a, googleworkspace_chrome_group_policy.b]
}
`, env.email("ga"), env.email("gb"), app, order)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: cfg(`[googleworkspace_group.a.email, googleworkspace_group.b.id]`),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("googleworkspace_chrome_policy_group_priority_ordering.test",
						tfjsonpath.New("policy_namespace"), knownvalue.StringExact("chrome.users.apps")),
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				Config: cfg(`[googleworkspace_group.b.id, googleworkspace_group.a.email]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("googleworkspace_chrome_policy_group_priority_ordering.test", plancheck.ResourceActionUpdate),
				}},
			},
		},
	})
}

func TestAccChromePolicyFile_reuploadOnChange(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("uploads to the fake")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "wallpaper.png")
	write := func(content string) {
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("first")
	cfg := env.config(`
resource "googleworkspace_chrome_policy_file" "test" {
  file_path    = %q
  policy_field = "chrome.users.Wallpaper.wallpaperImage"
}
`, file)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("googleworkspace_chrome_policy_file.test", tfjsonpath.New("download_uri"),
						knownvalue.StringRegexp(regexp.MustCompile(`^https://chromepolicy\.fake/files/`))),
				},
			},
			{
				PreConfig: func() { write("second") },
				Config:    cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("googleworkspace_chrome_policy_file.test", plancheck.ResourceActionDestroyBeforeCreate),
				}},
			},
		},
	})
}

// Target keys keep their written order; refresh must not plan a replacement.
func TestAccChromePolicy_targetKeyOrder(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("uses the fake's policy schemas")
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{{
			Config: chromeOUConfig(env, `
  additional_target_keys {
    target_key   = "z_key"
    target_value = "z"
  }
  additional_target_keys {
    target_key   = "app_id"
    target_value = "chrome:aaaabbbbccccddddeeeeffffgggghhhh"
  }
`+chromePolicyBlock("chrome.users.apps.TwoKeyTest", "enabled = jsonencode(true)")),
			ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
		}},
	})
}

// An import block for values set outside Terraform is a no-op when the
// configuration matches, including INT64 values and URLs with "&".
func TestAccChromePolicy_importBlockNoop(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("sets policies in the fake")
	}
	ou := env.config(`
resource "googleworkspace_org_unit" "ou" {
  name                 = %q
  parent_org_unit_path = "/"
}
`, env.Prefix)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: ou,
				Check: func(s *terraform.State) error {
					id := strings.TrimPrefix(s.RootModule().Resources["googleworkspace_org_unit.ou"].Primary.ID, "id:")
					env.Fake.SetChromePolicy("orgunits/"+id, nil, "chrome.users.DiskCacheSize", map[string]any{"diskCacheSize": 104857600})
					env.Fake.SetChromePolicy("orgunits/"+id, nil, "chrome.users.UrlBlocklist", map[string]any{"urlBlocklist": []string{"https://x.com/?a=1&b=2"}})
					return nil
				},
			},
			{
				Config: ou + `
import {
  to = googleworkspace_chrome_policy.test
  id = "${trimprefix(googleworkspace_org_unit.ou.org_unit_id, "id:")}/chrome.users.DiskCacheSize,chrome.users.UrlBlocklist"
}
resource "googleworkspace_chrome_policy" "test" {
  org_unit_id = googleworkspace_org_unit.ou.org_unit_id
` + chromePolicyBlock("chrome.users.DiskCacheSize", "diskCacheSize = jsonencode(104857600)") + "\n" +
					chromePolicyBlock("chrome.users.UrlBlocklist", `urlBlocklist = jsonencode(["https://x.com/?a=1&b=2"])`) + `
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(chromeAddr, plancheck.ResourceActionNoop),
				}},
			},
		},
	})
}

// Web app IDs contain "/", which the import ID must allow. The invalid step
// runs first: the post-test destroy uses the last step's configuration.
func TestAccChromeGroupPolicy_webAppImport(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("uses the fake's policy schemas")
	}
	email := env.email("web")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: env.config(`
resource "googleworkspace_chrome_policy_group_priority_ordering" "test" {
  policy_schema    = "chrome.users.apps.InstallType"
  policy_namespace = ""
  policy_target_key {
    target_resource = ""
  }
  group_ids = ["x"]
}
`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`policy_namespace`),
			},
			{
				Config: env.config(`
resource "googleworkspace_group" "g" {
  email = %q
}
resource "googleworkspace_chrome_group_policy" "test" {
  group_id = googleworkspace_group.g.email
  additional_target_keys {
    target_key   = "app_id"
    target_value = "web:https://translate.google.com/app"
  }
  policies {
    schema_name   = "chrome.users.apps.InstallType"
    schema_values = { appInstallType = jsonencode("FORCED") }
  }
}
`, email),
			},
			{
				ResourceName:            "googleworkspace_chrome_group_policy.test",
				ImportState:             true,
				ImportStateId:           email + "/app_id=web:https://translate.google.com/app/chrome.users.apps.InstallType",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"timeouts"},
			},
		},
	})
}
