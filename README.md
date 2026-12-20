# terraform-provider-googleworkspace

A Terraform and OpenTofu provider for the Google Workspace directory: org units,
secondary domains, domain aliases, custom user schemas, groups and group
settings. Read-only data sources cover admin roles for audits.

## Features

- Works with an admin's own OAuth token; service accounts are optional
- Omitted attributes stay unmanaged, so adopting groups changes only what you
  set
- Imports groups by email or alias, org units by path, schemas and domains by
  name
- No perpetual diffs from email case, org unit paths or schema field order
- Missing OAuth scopes and invalid settings fail the plan, not the apply
- Errors name the missing scope, API or Admin console privilege
- Waits out Google's eventual consistency instead of tainting resources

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

Works with Terraform and OpenTofu 1.11 and later.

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

The [registry docs](https://registry.terraform.io/providers/cruxstack/googleworkspace/latest/docs) cover authentication and
every resource and data source:

| Resource | Data source |
| --- | --- |
| `googleworkspace_org_unit` | `googleworkspace_customer` |
| `googleworkspace_domain` | `googleworkspace_org_unit`, `googleworkspace_org_units` |
| `googleworkspace_domain_alias` | `googleworkspace_group`, `googleworkspace_groups` |
| `googleworkspace_schema` | `googleworkspace_domain` |
| `googleworkspace_group` | `googleworkspace_privileges`, `googleworkspace_roles` |
| `googleworkspace_group_settings` | `googleworkspace_role_assignments` |

Moving from the SDKv2 `googleworkspace` providers is covered in the
[migration guide](https://registry.terraform.io/providers/cruxstack/googleworkspace/latest/docs/guides/migrating). The design
and its rationale are in [docs/design.md](docs/design.md).

## Development

Requires Go (version in `go.mod`), Terraform or OpenTofu for acceptance tests,
and `golangci-lint` v2.

```sh
make build         # build the provider binary
make fmt           # gofmt -s -w .
make vet           # go vet ./...
make lint          # golangci-lint run
make test          # unit tests, with the race detector
make testacc       # acceptance tests against the fake Google APIs
make testacc-live  # acceptance tests against a live test tenant
make docs          # regenerate docs/ with tfplugindocs
```

Acceptance tests run the real CLI against `internal/workspace/fake`, an
in-memory fake of the Directory, Groups Settings and Cloud Identity APIs, so
they need only `TF_ACC=1`. To run them with OpenTofu:

```sh
TF_ACC=1 TF_ACC_TERRAFORM_PATH=$(command -v tofu) \
  TF_ACC_PROVIDER_HOST=registry.opentofu.org go test ./internal/provider/...
```

`make testacc-live` runs the same tests against a dedicated test tenant, never
a production one. The suite refuses to start unless the credentials belong to
that customer and the tenant has an org unit named `/tf-acc-guard`. Every
object it creates is named `tf-acc-<random>`.

| Variable | Value |
| --- | --- |
| `GOOGLEWORKSPACE_ACC_CUSTOMER_ID` | The test tenant's customer ID (`C...`). |
| `GOOGLEWORKSPACE_ACC_ALLOW_TENANT` | The same customer ID, typed again on purpose. |
| `GOOGLEWORKSPACE_ACC_DOMAIN` | A domain of the tenant; test groups are created in it. |
| `GOOGLEWORKSPACE_ACC_DOMAIN_TESTS` | `1` to also add and remove test domains and domain aliases. |
| Credentials | `GOOGLE_OAUTH_ACCESS_TOKEN`, or `GOOGLEWORKSPACE_CREDENTIALS` with `GOOGLEWORKSPACE_IMPERSONATED_USER_EMAIL`. |

To try a local build:

```sh
go build -o terraform-provider-googleworkspace .
sed "s#DEV_OVERRIDE_DIR#$PWD#" dev.tfrc > /tmp/googleworkspace-dev.tfrc
export TF_CLI_CONFIG_FILE=/tmp/googleworkspace-dev.tfrc
```

## License

Apache-2.0. See [LICENSE](LICENSE).
