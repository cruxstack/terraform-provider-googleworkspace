// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

func TestProviderSchemas(t *testing.T) {
	server, err := providerserver.NewProtocol6WithError(New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range resp.Diagnostics {
		t.Errorf("%s: %s: %s", d.Severity, d.Summary, d.Detail)
	}
	wantResources := []string{
		"googleworkspace_org_unit", "googleworkspace_domain", "googleworkspace_domain_alias",
		"googleworkspace_schema", "googleworkspace_group", "googleworkspace_group_settings",
	}
	for _, r := range wantResources {
		if _, ok := resp.ResourceSchemas[r]; !ok {
			t.Errorf("missing resource %s", r)
		}
	}
	wantData := []string{
		"googleworkspace_customer", "googleworkspace_org_unit", "googleworkspace_org_units", "googleworkspace_group",
		"googleworkspace_groups", "googleworkspace_domain", "googleworkspace_privileges", "googleworkspace_roles",
		"googleworkspace_role_assignments",
	}
	for _, d := range wantData {
		if _, ok := resp.DataSourceSchemas[d]; !ok {
			t.Errorf("missing data source %s", d)
		}
	}
	for name, s := range resp.ResourceSchemas {
		if s.Version != 0 {
			t.Errorf("%s: schema version %d; state moves from the existing providers need version 0", name, s.Version)
		}
	}
}
