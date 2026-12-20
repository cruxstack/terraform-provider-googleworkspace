// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// State written by the SDKv2 providers (macadmins 1.5.3, SamuZad and HashiCorp
// share these shapes), built from their published schemas. Attributes this
// provider dropped (etag, block_inheritance, group_settings name and
// description) are included, as they are in real state files.
var foreignState = map[string]string{
	"googleworkspace_org_unit": `{"id":"id:03ph8a2z1","name":"eng","description":"","etag":"\"e1\"","block_inheritance":false,
		"org_unit_id":"id:03ph8a2z1","org_unit_path":"/eng","parent_org_unit_id":"id:root","parent_org_unit_path":"/"}`,
	"googleworkspace_domain": `{"id":"example.net","domain_name":"example.net","domain_aliases":["example.org"],"verified":true,
		"etag":"","creation_time":1700000000000,"is_primary":false}`,
	"googleworkspace_domain_alias": `{"id":"example.org","domain_alias_name":"example.org","parent_domain_name":"example.net",
		"verified":false,"creation_time":1700000000001,"etag":"\"e2\""}`,
	"googleworkspace_schema": `{"id":"sch1","schema_id":"sch1","schema_name":"hr","display_name":"HR","etag":"\"e3\"",
		"fields":[{"field_name":"cost_center","field_id":"f1","field_type":"INT64","multi_valued":false,"etag":"\"e4\"","indexed":true,
		"display_name":"Cost center","read_access_type":"ALL_DOMAIN_USERS","numeric_indexing_spec":[{"min_value":1,"max_value":0}]}],
		"timeouts":null}`,
	"googleworkspace_group": `{"id":"01abc","email":"eng@example.com","name":"Eng","description":"","admin_created":true,
		"direct_members_count":3,"etag":"\"e5\"","aliases":["b@example.com","a@example.com"],"non_editable_aliases":[],
		"security_group":false,"timeouts":null}`,
	"googleworkspace_group_settings": `{"id":"eng@example.com","email":"eng@example.com","name":"Eng","description":"",
		"who_can_join":"CAN_REQUEST_TO_JOIN","who_can_view_membership":"ALL_MEMBERS_CAN_VIEW","who_can_view_group":"ALL_MEMBERS_CAN_VIEW",
		"allow_external_members":false,"who_can_post_message":"ALL_IN_DOMAIN_CAN_POST","allow_web_posting":true,"primary_language":"en_US",
		"is_archived":false,"archive_only":false,"message_moderation_level":"MODERATE_NONE","spam_moderation_level":"MODERATE",
		"reply_to":"REPLY_TO_IGNORE","custom_reply_to":"","include_custom_footer":false,"custom_footer_text":"",
		"send_message_deny_notification":false,"default_message_deny_notification_text":"","members_can_post_as_the_group":false,
		"include_in_global_address_list":true,"who_can_leave_group":"ALL_MEMBERS_CAN_LEAVE","who_can_contact_owner":"ANYONE_CAN_CONTACT",
		"who_can_moderate_members":"OWNERS_AND_MANAGERS","who_can_moderate_content":"OWNERS_AND_MANAGERS","who_can_assist_content":"NONE",
		"custom_roles_enabled_for_settings_to_be_merged":false,"enable_collaborative_inbox":false,
		"who_can_discover_group":"ALL_IN_DOMAIN_CAN_DISCOVER","etag":"\"e6\"","timeouts":null}`,
	"googleworkspace_group_member": `{"id":"groups/01abc/members/1001","group_id":"01abc","email":"alice@example.com",
		"role":"MEMBER","type":"USER","delivery_settings":"ALL_MAIL","status":"ACTIVE","member_id":"1001","etag":"\"e7\"","timeouts":null}`,
	"googleworkspace_group_members": `{"id":"groups/01abc","group_id":"01abc","etag":"\"e8\"","members":[
		{"email":"alice@example.com","role":"MEMBER","type":"USER","delivery_settings":"ALL_MAIL","status":"ACTIVE","id":"1001"}]}`,
	"googleworkspace_role": `{"id":"5001","name":"Help desk","description":"","etag":"\"e9\"","is_system_role":false,
		"is_super_admin_role":false,"privileges":[{"service_id":"00haapch16h1ysv","privilege_name":"GROUPS_RETRIEVE"}]}`,
	"googleworkspace_role_assignment": `{"id":"9001","role_id":"5001","etag":"\"e10\"","assigned_to":"100000000000000000011",
		"scope_type":"CUSTOMER","org_unit_id":""}`,
}

// TestForeignStateUpgrades checks that state from the SDKv2 providers loads
// at schema version 0, which is what `state replace-provider` relies on.
func TestForeignStateUpgrades(t *testing.T) {
	ctx := context.Background()
	server, err := providerserver.NewProtocol6WithError(New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for typ, raw := range foreignState {
		t.Run(typ, func(t *testing.T) {
			resp, err := server.UpgradeResourceState(ctx, &tfprotov6.UpgradeResourceStateRequest{
				TypeName: typ,
				Version:  0,
				RawState: &tfprotov6.RawState{JSON: []byte(raw)},
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range resp.Diagnostics {
				t.Errorf("%s: %s: %s", d.Severity, d.Summary, d.Detail)
			}
			if resp.UpgradedState == nil {
				t.Fatal("no upgraded state")
			}
			objType := schemas.ResourceSchemas[typ].ValueType()
			v, err := resp.UpgradedState.Unmarshal(objType)
			if err != nil {
				t.Fatal(err)
			}
			var attrs map[string]tftypes.Value
			if err := v.As(&attrs); err != nil {
				t.Fatal(err)
			}
			var id string
			if err := attrs["id"].As(&id); err != nil || id == "" {
				t.Errorf("id not carried over: %q %v", id, err)
			}
		})
	}
}
