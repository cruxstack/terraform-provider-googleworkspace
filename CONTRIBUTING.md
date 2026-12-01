# Contributing

Thanks for your interest in improving `terraform-provider-googleworkspace`.

## Development requirements

- Go (see `go.mod` for the version).
- Terraform or OpenTofu on `PATH` for acceptance tests.
- `golangci-lint` v2 built with the same Go version, for `make lint`.

## Common tasks

```sh
make build     # build the provider binary
make fmt       # gofmt -s -w .
make vet       # go vet ./...
make lint      # golangci-lint run
make test      # unit tests, with the race detector
make testacc   # acceptance tests against the fake Google APIs
make docs      # regenerate docs/ with tfplugindocs
```

## Tests

Unit tests cover normalisation, error classification, retries, auth precedence
and state compatibility with the SDKv2 providers.

Acceptance tests use `terraform-plugin-testing` and run the real CLI. By
default they run against `internal/workspace/fake`, an in-memory fake of the
Directory, Groups Settings and Cloud Identity APIs that enforces OAuth scopes
and reproduces Google's quirks (read lag, renamed groups keeping their old
address, reordered schema fields, the Groups Settings delay after a group is
created). They need `TF_ACC=1` and nothing else:

```sh
TF_ACC=1 go test ./internal/provider/...

# with OpenTofu
TF_ACC=1 TF_ACC_TERRAFORM_PATH=$(command -v tofu) \
  TF_ACC_PROVIDER_HOST=registry.opentofu.org go test ./internal/provider/...
```

### Live tenant

The same tests run against a real tenant when these are set. Use a dedicated
test tenant, never a production one.

| Variable | Value |
| --- | --- |
| `GOOGLEWORKSPACE_ACC_CUSTOMER_ID` | The test tenant's customer ID (`C...`). |
| `GOOGLEWORKSPACE_ACC_ALLOW_TENANT` | The same customer ID, typed again on purpose. |
| `GOOGLEWORKSPACE_ACC_DOMAIN` | A domain of the tenant; test groups are created in it. |
| `GOOGLEWORKSPACE_ACC_DOMAIN_TESTS` | `1` to also add and remove test domains and domain aliases. |
| Credentials | `GOOGLE_OAUTH_ACCESS_TOKEN`, or `GOOGLEWORKSPACE_CREDENTIALS` with `GOOGLEWORKSPACE_IMPERSONATED_USER_EMAIL`. |

The suite refuses to start unless the credentials belong to that customer and
the tenant has an org unit named `/tf-acc-guard`, created once by hand. Every
object it creates is named `tf-acc-<random>`.

```sh
make testacc-live
```

## Local install for manual testing

```sh
go build -o terraform-provider-googleworkspace .
sed "s#DEV_OVERRIDE_DIR#$PWD#" dev.tfrc > /tmp/googleworkspace-dev.tfrc
export TF_CLI_CONFIG_FILE=/tmp/googleworkspace-dev.tfrc
```

## Pull requests

- Run `make fmt vet lint test testacc` before pushing.
- Add or update acceptance tests for behaviour changes, including a no-op
  re-plan and an import step.
- Regenerate docs (`make docs`) when schema descriptions or examples change.
- Add a `CHANGELOG.md` entry under `## [Unreleased]`.
- Sign your commits.

## Cutting a release (maintainers)

See [PUBLISHING.md](PUBLISHING.md).
