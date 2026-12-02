---
page_title: "Migrating from other googleworkspace providers"
description: |-
  Move configuration and state from the SDKv2 googleworkspace providers.
---

# Migrating from other googleworkspace providers

This provider keeps the `googleworkspace_` type names and most attribute names of the SDKv2 providers that descend
from `hashicorp/googleworkspace` (including `macadmins/googleworkspace` and `SamuZad/googleworkspace`). For the six
resources it supports, configuration switches by changing `source`, and state moves with `state replace-provider`.

## Steps

1. Change the provider source:

   ```terraform
   terraform {
     required_providers {
       googleworkspace = {
         source  = "cruxstack/googleworkspace"
         version = "~> 0.1"
       }
     }
   }
   ```

2. Apply the configuration changes listed below.

3. Move the state and plan:

   ```shell
   tofu init -upgrade
   tofu state replace-provider \
     registry.opentofu.org/macadmins/googleworkspace \
     registry.opentofu.org/cruxstack/googleworkspace
   tofu plan
   ```

   With Terraform, use `registry.terraform.io/...` addresses.

The state loads at schema version 0, the version every predecessor uses. Attributes this provider dropped, such as
`etag`, are discarded, and lists that became sets load unchanged.

Resource types this provider doesn't have yet (users, Gmail send-as aliases, dynamic groups) must stay on the old
provider. Move only the supported types, or wait for later releases.

For a partial move, use `removed` and `import` blocks instead. Always write `lifecycle { destroy = false }` in the
`removed` block: without it Terraform destroys the object, while OpenTofu only forgets it.

## Changes

| Where | Change | What to do |
| --- | --- | --- |
| Provider | `customer_id` is optional and defaults to `my_customer`. | Nothing. |
| Provider | `access_token` takes the token itself, not a file path. | Use `file(...)`. |
| Provider | `credentials` reads only `GOOGLEWORKSPACE_CREDENTIALS` from the environment. | Rename `GOOGLE_CREDENTIALS` or `GOOGLEWORKSPACE_CLOUD_KEYFILE_JSON`. |
| Provider | `service_account` is replaced by `impersonate_service_account`, which works with any base credential. | Rename the attribute. |
| Provider | `impersonated_user_email` fails when it can't be honoured, instead of being ignored. | Use a service account identity. |
| Provider | Default `oauth_scopes` is the five resource write scopes. | Add data source scopes explicitly. |
| All resources | `etag` is removed. | Remove references. |
| `googleworkspace_org_unit` | `block_inheritance` is removed; Google ignores it. A parent change now moves the OU. Import takes `/path` or `id:XXXX`. | Remove `block_inheritance`. The first plan may show a real move where configuration and Google disagreed. |
| `googleworkspace_domain` | `domain_aliases` is a set. | Replace index expressions. |
| `googleworkspace_domain_alias` | `parent_domain_name` is required. | Set it. |
| `googleworkspace_schema` | Fields are matched by name and nothing in `fields` replaces the schema. Changing a field's type, or making it single-valued again, fails at plan time. | Nothing. |
| `googleworkspace_group` | `aliases` is a set; omitting it leaves aliases alone. `security_group` has no default: leave it out to never call Cloud Identity. Import takes an email, alias or ID. | Replace `aliases[0]` with `one(...)` or `sort(...)`. |
| `googleworkspace_group_settings` | No defaults: omitted settings keep Google's values. `name` and `description` are removed. Enum values must be upper case. Import takes an email, alias or group ID. | Set every value you want enforced. Use the group's `name` and `description`. |
| `googleworkspace_group_member` | `group_id` takes the group's email as well as its ID. `type` is read-only: Google works it out from the address. `etag` is removed. Import takes `<group>/<member>` as well as `groups/<id>/members/<id>`. | Remove `type`. |
| `googleworkspace_group_members` | Each `members` block has only `email` (lowercase), `role` (omit for `MEMBER`) and `delivery_settings`; `type`, `status` and `id` are gone. `delivery_settings` isn't checked for drift. | Remove those attributes. The first plan after the move shows the member list once, as `MEMBER` roles and default delivery settings drop out of state; applying changes nothing at Google. |
| `googleworkspace_role` | `etag` is removed. Privileges are checked at plan time; changing a system role fails at plan time. Import takes the role name as well as its ID. | Nothing. |
| `googleworkspace_role_assignment` | `assigned_to` also takes a user's or group's email. `scope_type` is optional (Google's default is `CUSTOMER`) and validated in upper case. `org_unit_id` works with or without the `id:` prefix. `condition` and `assignee_id` are new. | Nothing. |
| `googleworkspace_chrome_policy`, `googleworkspace_chrome_group_policy` | `additional_target_keys` entries form one target instead of one target each. Keys removed from `schema_values` stop being managed instead of reverting. Values are validated at plan time. `group_id` takes an email as well as an ID. | Split resources that listed several apps into one resource per app. |
| `googleworkspace_chrome_policy_file` | `file_hash` is computed at plan time (at apply for a file created in the same run), so changed content uploads a new file. | Nothing. |
| `googleworkspace_chrome_policy_group_priority_ordering` | `group_ids` takes emails as well as IDs. Import keeps the target keys. | Nothing. |
| Data sources | A lookup that finds nothing is an error. | Nothing, unless configuration relied on null results. |
