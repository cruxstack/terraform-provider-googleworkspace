# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.1.1] - 2026-12-03

### Fixed

- `googleworkspace_group_settings`: the read-only
  `custom_roles_enabled_for_settings_to_be_merged` keeps its value in plans
  instead of showing `(known after apply)` on every update.

## [0.1.0] - 2026-12-02

### Added

- Provider with four authentication modes: a caller-supplied access token
  (`access_token` / `GOOGLE_OAUTH_ACCESS_TOKEN`), a credentials file or
  Application Default Credentials, service-account impersonation, and
  domain-wide delegation through `impersonated_user_email`. `customer_id`
  defaults to `my_customer`; `quota_project` sets `X-Goog-User-Project`.
- Resources: `googleworkspace_org_unit`, `googleworkspace_domain`,
  `googleworkspace_domain_alias`, `googleworkspace_schema`,
  `googleworkspace_group` (with the opt-in `security_group` label) and
  `googleworkspace_group_settings`.
- Data sources: `googleworkspace_customer`, `googleworkspace_org_unit`,
  `googleworkspace_org_units`, `googleworkspace_group`,
  `googleworkspace_groups`, `googleworkspace_domain`,
  `googleworkspace_privileges`, `googleworkspace_roles` and
  `googleworkspace_role_assignments`.
- Resources: `googleworkspace_role` (privileges checked at plan time),
  `googleworkspace_role_assignment` (assignees by email or ID),
  `googleworkspace_group_member` and the authoritative
  `googleworkspace_group_members`.
- Chrome policy resources: `googleworkspace_chrome_policy`,
  `googleworkspace_chrome_group_policy`, `googleworkspace_chrome_policy_file`
  and `googleworkspace_chrome_policy_group_priority_ordering`, with values
  validated against Google's policy schemas at plan time.
- Plan-time OAuth scope checks, and errors that name the missing scope, the
  disabled API and its project, or the missing Admin console privilege.
- Read-after-write consistency handling, retries bounded by resource timeouts,
  and reconciliation of inserts that may have succeeded.
- A guide for moving state from the SDKv2 `googleworkspace` providers with
  `state replace-provider`.

### Notes

- Not yet tested against a live Workspace tenant: the acceptance suite has run
  against the built-in fake of the Google APIs on Terraform and OpenTofu. The
  behaviours to confirm live are listed in `docs/design.md`, section 10.5.

[unreleased]: https://github.com/cruxstack/terraform-provider-googleworkspace/compare/v0.1.1...HEAD
[0.1.1]: https://github.com/cruxstack/terraform-provider-googleworkspace/releases/tag/v0.1.1
[0.1.0]: https://github.com/cruxstack/terraform-provider-googleworkspace/releases/tag/v0.1.0
