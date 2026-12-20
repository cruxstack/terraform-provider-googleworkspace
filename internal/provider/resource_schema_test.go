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

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace/fake"
)

const schemaAddr = "googleworkspace_schema.test"

func schemaConfig(env *testEnv, name string, fields ...string) string {
	return env.config(`
resource "googleworkspace_schema" "test" {
  schema_name = %q
%s
}
`, name, strings.Join(fields, "\n"))
}

func field(name, typ string, extra ...string) string {
	return fmt.Sprintf("  fields {\n    field_name = %q\n    field_type = %q\n    %s\n  }", name, typ, strings.Join(extra, "\n    "))
}

func TestAccSchema_basic(t *testing.T) {
	// Google returns fields in its own order; plans must not see it.
	env := newTestEnv(t, func(q *fake.Quirks) { q.ReverseSchemaFields = true })
	name := strings.ReplaceAll(env.Prefix, "-", "_")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: schemaConfig(env, name,
					field("EmployeeId", "STRING", `display_name = "Employee ID"`),
					field("CostCenter", "INT64", "numeric_indexing_spec {\n      min_value = 100\n    }"),
				),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(schemaAddr, tfjsonpath.New("display_name"), knownvalue.StringExact(name)),
					statecheck.ExpectKnownValue(schemaAddr, tfjsonpath.New("fields").AtSliceIndex(0).AtMapKey("field_name"), knownvalue.StringExact("EmployeeId")),
					statecheck.ExpectKnownValue(schemaAddr, tfjsonpath.New("fields").AtSliceIndex(1).AtMapKey("display_name"), knownvalue.StringExact("CostCenter")),
					statecheck.ExpectKnownValue(schemaAddr, tfjsonpath.New("fields").AtSliceIndex(1).AtMapKey("indexed"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue(schemaAddr, tfjsonpath.New("fields").AtSliceIndex(1).AtMapKey("read_access_type"), knownvalue.StringExact("ALL_DOMAIN_USERS")),
				},
				ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			// A field inserted in the middle doesn't take its neighbour's values,
			// and nothing replaces the schema.
			{
				Config: schemaConfig(env, name,
					field("EmployeeId", "STRING", `display_name = "Employee ID"`),
					field("Team", "STRING", `multi_valued = true`, `read_access_type = "ADMINS_AND_SELF"`),
					field("CostCenter", "INT64", "numeric_indexing_spec {\n      min_value = 100\n    }"),
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(schemaAddr, plancheck.ResourceActionUpdate),
					plancheck.ExpectKnownValue(schemaAddr, tfjsonpath.New("fields").AtSliceIndex(2).AtMapKey("display_name"), knownvalue.StringExact("CostCenter")),
					plancheck.ExpectUnknownValue(schemaAddr, tfjsonpath.New("fields").AtSliceIndex(1).AtMapKey("field_id")),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(schemaAddr, tfjsonpath.New("fields").AtSliceIndex(1).AtMapKey("read_access_type"), knownvalue.StringExact("ADMINS_AND_SELF")),
				},
			},
			{
				Config: schemaConfig(env, name,
					field("EmployeeId", "INT64"),
					field("Team", "STRING", `multi_valued = true`),
					field("CostCenter", "INT64"),
				),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Google can't change a field's type`),
			},
			{
				Config: schemaConfig(env, name,
					field("EmployeeId", "STRING"),
					field("Team", "STRING", `multi_valued = false`),
					field("CostCenter", "INT64"),
				),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`single-valued again`),
			},
			// Removing a field updates in place.
			{
				Config: schemaConfig(env, name,
					field("EmployeeId", "STRING", `display_name = "Employee ID"`),
					field("CostCenter", "INT64", "numeric_indexing_spec {\n      min_value = 100\n    }"),
				),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(schemaAddr, plancheck.ResourceActionUpdate),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(schemaAddr, tfjsonpath.New("fields"), knownvalue.ListSizeExact(2)),
				},
			},
		},
	})
}

// Import takes fields in Google's order, which is the order they were
// created in; write them in that order to avoid a reorder on first apply.
func TestAccSchema_import(t *testing.T) {
	env := newTestEnv(t)
	name := strings.ReplaceAll(env.Prefix, "-", "_")
	cfg := schemaConfig(env, name, field("A", "STRING"), field("B", "BOOL", `indexed = false`))
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				ResourceName:            schemaAddr,
				ImportState:             true,
				ImportStateIdFunc:       func(*terraform.State) (string, error) { return name, nil },
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"timeouts"},
			},
			{
				Config:          cfg,
				ResourceName:    schemaAddr,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithID,
				ImportStateId:   name,
			},
		},
	})
}

func TestAccSchema_validation(t *testing.T) {
	env := newTestEnv(t)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config:      schemaConfig(env, "s", field("A", "STRING"), field("a", "STRING")),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Duplicate field name`),
			},
			{
				Config:      schemaConfig(env, "s", field("A", "STRING", "numeric_indexing_spec {\n      max_value = 1\n    }")),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`needs a numeric field`),
			},
		},
	})
}

const domainAddr = "googleworkspace_domain.test"

func TestAccDomain_basic(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil && !liveDomainTests() {
		t.Skip("live domain tests need " + envAccDomainTests + "=1")
	}
	name := env.Prefix + ".example.net"
	alias := env.Prefix + ".example.org"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: env.config(`
resource "googleworkspace_domain" "test" {
  domain_name = %q
}
resource "googleworkspace_domain_alias" "test" {
  domain_alias_name  = %q
  parent_domain_name = googleworkspace_domain.test.domain_name
}
`, name, alias),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(domainAddr, tfjsonpath.New("is_primary"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue("googleworkspace_domain_alias.test", tfjsonpath.New("parent_domain_name"), knownvalue.StringExact(name)),
				},
			},
			{
				ResourceName:            domainAddr,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"timeouts", "domain_aliases"},
			},
			{
				ResourceName:            "googleworkspace_domain_alias.test",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"timeouts"},
			},
			// Case changes aren't replacements.
			{
				Config: env.config(`
resource "googleworkspace_domain" "test" {
  domain_name = %q
}
resource "googleworkspace_domain_alias" "test" {
  domain_alias_name  = %q
  parent_domain_name = googleworkspace_domain.test.domain_name
}
`, strings.ToUpper(name), alias),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(domainAddr, plancheck.ResourceActionUpdate),
				}},
			},
		},
	})
}

func TestAccDomain_primaryCantBeDestroyed(t *testing.T) {
	env := newTestEnv(t)
	if env.Fake == nil {
		t.Skip("uses the fake's primary domain")
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: env.Factory,
		Steps: []resource.TestStep{
			{
				Config: env.config(`
import {
  to = googleworkspace_domain.test
  id = %q
}
resource "googleworkspace_domain" "test" {
  domain_name = %q
}
`, fake.PrimaryDomain, fake.PrimaryDomain),
			},
			{
				Config:      env.providerConfig(),
				ExpectError: regexp.MustCompile(`The primary domain can't be removed`),
			},
			{
				Config: env.config(`
removed {
  from = googleworkspace_domain.test
  lifecycle {
    destroy = false
  }
}
`),
			},
		},
	})
}

func liveDomainTests() bool { return liveMode() && envSet(envAccDomainTests) }
