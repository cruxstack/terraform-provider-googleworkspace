# terraform-provider-googleworkspace

A Terraform and OpenTofu provider for the Google Workspace directory: org units,
secondary domains, domain aliases, custom user schemas, groups and group
settings, plus read-only data sources for auditing admin roles.

Built on the Terraform Plugin Framework (protocol 6) and Google's official Go
clients. Works with Terraform and OpenTofu 1.11 and later.

## Features

- **Omitted means unmanaged.** Optional attributes have no provider defaults.
  Leave one out and Google's value stays; adopting existing groups and settings
  changes only what the configuration states.
- **Works with an admin's own token.** A Workspace admin's short-lived OAuth
  access token is enough: no service account, no domain-wide delegation.
  Application Default Credentials, service-account impersonation and
  domain-wide delegation are supported as separate modes.
- **Human-friendly imports.** Groups by email or alias, org units by path,
  schemas by name, domains by name, in `import` blocks or on the command line.
- **No perpetual diffs.** Emails compare without case, org unit paths are
  normalised, aliases are a set, and schema fields are matched by name.
- **Plan-time checks.** Missing OAuth scopes, forbidden schema changes, a
  security label that can't be removed and invalid group setting combinations
  fail the plan, not the apply.
- **Errors that say what to do.** A 403 names the missing scope, the API to
  enable and its project, or the Admin console privilege the caller lacks.
- **Eventual consistency handled.** Writes are followed by reads until Google
  reflects them; a slow read after a successful create warns instead of
  tainting the resource.

| Resource | Data source |
| --- | --- |
| `googleworkspace_org_unit` | `googleworkspace_customer` |
| `googleworkspace_domain` | `googleworkspace_org_unit`, `googleworkspace_org_units` |
| `googleworkspace_domain_alias` | `googleworkspace_group`, `googleworkspace_groups` |
| `googleworkspace_schema` | `googleworkspace_domain` |
| `googleworkspace_group` | `googleworkspace_privileges`, `googleworkspace_roles` |
| `googleworkspace_group_settings` | `googleworkspace_role_assignments` |

## Install

```hcl
terraform {
  required_providers {
    googleworkspace = {
      source  = "cruxstack/googleworkspace"
      version = "~> 0.1"
    }
  }
}

provider "googleworkspace" {
  # or set GOOGLE_OAUTH_ACCESS_TOKEN
  access_token = var.admin_access_token
}
```

`customer_id` defaults to `my_customer`, the caller's own customer.

## Quickstart

```hcl
resource "googleworkspace_org_unit" "engineering" {
  name                 = "engineering"
  parent_org_unit_path = "/"
}

resource "googleworkspace_group" "engineering" {
  email   = "engineering@example.com"
  name    = "Engineering"
  aliases = ["eng@example.com"]
}

resource "googleworkspace_group_settings" "engineering" {
  email        = googleworkspace_group.engineering.email
  who_can_join = "INVITED_CAN_JOIN"
}

import {
  to = googleworkspace_group.existing
  id = "sales@example.com"
}

resource "googleworkspace_group" "existing" {
  email = "sales@example.com"
}
```

## Documentation

- Provider and authentication: [docs/index.md](docs/index.md)
- Resources and data sources: [docs/resources](docs/resources),
  [docs/data-sources](docs/data-sources)
- Moving from the SDKv2 `googleworkspace` providers:
  [docs/guides/migrating.md](docs/guides/migrating.md)
- Design and rationale: [docs/design.md](docs/design.md)

## Development

See [CONTRIBUTING.md](CONTRIBUTING.md). The acceptance suite runs against a
built-in fake of the Google APIs, so it needs no credentials; it can also run
against a dedicated test tenant.

## License

[MPL-2.0](LICENSE)
