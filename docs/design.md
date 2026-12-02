# Design: terraform-provider-googleworkspace

| Field   | Value                                                       |
| ------- | ----------------------------------------------------------- |
| Status  | Reviewed 2026-12-01; decisions in section 11.               |
| Date    | 2026-12-01                                                  |
| Address | `cruxstack/googleworkspace` (Terraform and OpenTofu)        |
| Stack   | Go, `terraform-plugin-framework` (protocol 6), Google's Go clients |
| License | MPL-2.0                                                     |

This document is the design for a new Google Workspace provider, written
before any code. Section 11 records the decisions made in review.

## Contents

1. [Goals and non-goals](#1-goals-and-non-goals)
2. [Prior art](#2-prior-art)
3. [Provider configuration and authentication](#3-provider-configuration-and-authentication)
4. [Resources and data sources](#4-resources-and-data-sources)
5. [Consistency](#5-consistency)
6. [Errors and diagnostics](#6-errors-and-diagnostics)
7. [Naming, compatibility and migration](#7-naming-compatibility-and-migration)
8. [Security](#8-security)
9. [Repository, tooling and release](#9-repository-tooling-and-release)
10. [Test plan](#10-test-plan)
11. [Open questions](#11-open-questions)
12. [References](#12-references)

## 1. Goals and non-goals

Goals:

- Manage the Workspace directory structure as code: org units, secondary
  domains, domain aliases, custom user schemas, groups and group settings, plus
  read-only data sources for an admin-role audit.
- Work with nothing but a Workspace admin's own short-lived OAuth access token.
  Service accounts, domain-wide delegation (DWD) and Application Default
  Credentials (ADC) are supported as separate, documented modes.
- An attribute left out of the configuration is left as Google has it. No
  provider-invented defaults, no perpetual diffs, no surprise resets on import.
- Fail at plan time where the problem is knowable at plan time, and turn every
  Google error into a message that says what to change.
- Configurations written for the existing community providers switch with a
  `source` change, except for the breaks listed in section 7.2, and their
  state moves with `state replace-provider`.
- Run on Terraform >= 1.11 and OpenTofu >= 1.11, with CI covering both.

Non-goals for v0.1: users, group memberships, Gmail settings, dynamic groups,
Chrome policy, writes to admin roles, and any Workspace setting that has no
public API (security settings, SSO profiles, API controls, per-service
settings). Section 4.10 designs the next resources; section 4.11 explains what
stays out.

## 2. Prior art

### 2.1 The existing providers

All three come from HashiCorp's provider and share its design: SDKv2, protocol
5, an ETag-counting consistency poller, a global retry transport, and schemas
with defaults. None runs acceptance tests in CI.

| Provider | Lineage | State on 2026-12-01 |
| --- | --- | --- |
| [`hashicorp/googleworkspace`][hc] | Original | Archived 2025-06-30. Last release 0.7.0 (2022-06-10). 137 issues (68 open), unanswered since mid-2022. |
| [`SamuZad/googleworkspace`][sz] | Fork of HashiCorp at `eeaff96` (2023-03) | 0.12.0 (2026-08-29). About 2.2M downloads. Fixes many consistency and diff bugs; adds dynamic groups and Gmail delegates. One maintainer. |
| [`macadmins/googleworkspace`][ma] | HashiCorp, then Yohan460, then vdesouza, then macadmins | 1.5.3 (2026-10-23). Adds Chrome group policy, policy files, group priority ordering and `security_group`. The directory resources are unchanged from HashiCorp 0.7.0. Issues are disabled. On the OpenTofu registry without a signing key. |

Every in-scope resource in all three is at schema version 0, with no state
upgraders.

### 2.2 What to keep

- **Read canonicalises the ID.** `groups.get` accepts an ID, email or alias, so
  importing a group by email already works in macadmins even though the docs
  only show the opaque ID ([test][ma-group-import]). We keep the behaviour and
  document it.
- **Stable IDs in state.** Group ID, `id:`-prefixed org unit ID, domain name,
  alias name, schema ID and group email (for settings). Keeping the same `id`
  values is what lets state move between providers (section 7.3).
- **Root OU lookup through `orgunits.list` with `type=allIncludingParent`**,
  because the root can't be fetched by path ([HC #424][hc424], fixed in
  macadmins 1.2.31).
- **Group rename handling** from [SamuZad #35][sz35]: Google keeps the old
  address as an alias, so the provider must not re-insert it, must delete it
  when aliases are managed and it isn't configured, and must wait until reads
  return the new email.
- **A deleted group drops its settings from state** instead of failing every
  plan ([SamuZad #30][sz30]).
- **Logging outside the auth layer**, so bearer tokens never reach the log
  ([macadmins logging transport][ma-logging]).
- **Data source schemas derived from resource schemas**, so names match.
- **A flat `privileges` list** (macadmins `googleworkspace_privileges`).

### 2.3 What to fix

| # | Problem | Evidence | Fix in this design |
| --- | --- | --- | --- |
| F1 | `group_settings` gives 21 of 26 optional fields a default, so omitting a field resets it and adoption overwrites existing settings. Create sends a full update with every default. | [macadmins schema][ma-gs-schema], [create][ma-gs-create] | Every setting is Optional+Computed with no default. Create sends only configured fields (section 4.7). |
| F2 | Optional but not Computed where Google fills a value: `primary_language` started returning `en_US` in April 2024 and every group diffed; `aliases`, `parent_domain_name` and four settings strings likewise. SamuZad "fixed" `primary_language` with a hard `en_US` default. | [HC #479][hc479], [SamuZad #5][sz5] | Optional+Computed (section 4.1). |
| F3 | Ordered lists for unordered collections. Alias order diffs; schema `fields` come back in a different order and, with ForceNew on nested `field_name`/`field_type`, plans replace the whole schema, which erases every user's values. | [HC #360][hc360], [SamuZad #11][sz11], [HC #366][hc366] | `aliases` is a set. Schema fields are matched by name, and no field change ever replaces the schema (section 4.5). |
| F4 | Google lowercases group emails; mixed-case configs diff forever, and the Groups Settings API keeps the original case. | [HC #331][hc331] | Case-insensitive email types (section 4.1). |
| F5 | Updates build structs with omitted empty strings and compare pointers that are always unequal, so descriptions can't be cleared and every update sends a full PUT. | [macadmins group update][ma-group-update] | PATCH with only changed fields; `""` is sent explicitly to clear. |
| F6 | Changing an org unit's parent is ignored (neither sent nor ForceNew), so the move never happens and every plan shows it. A rename leaves `org_unit_path` stale for dependents. | [macadmins org_unit update][ma-ou-update] | Moves and renames in place; `org_unit_path` is unknown in the plan when it will change (section 4.2). |
| F7 | The ETag-counting poller: a group with two aliases takes about 4.6 minutes to create; server-side ETag churn resets the counter; a timeout after a successful create taints the resource. SamuZad lowered the count from 4 to 2. | [HC #405][hc405], [#263][hc263], [#387][hc387], [#475][hc475], [HC PR #488][hc488] | Poll until a read reflects the write; never taint after a successful create (section 5.4). |
| F8 | The retry transport hides a 90 s window per call (no Terraform context is passed), retries 401 "Login Required" (bad credentials stall for 90 s), retries non-idempotent inserts on 5xx (a request that succeeded becomes a 409 and an orphan), and matches error text by substring. SamuZad added a blanket retry of 403 "Not Authorized", which also hides real permission errors for 3 minutes. | [HC #431][hc431], [macadmins retry predicates][ma-retry] | Per-operation retry classes bound by the Terraform context, and insert reconciliation (section 5). |
| F9 | Every group read calls Cloud Identity twice to check the security label. A missing scope or disabled API is only a warning, and state keeps a stale value. Removing the label fails at apply time, after other changes have gone out. | [macadmins group read][ma-group-read], [label removal][ma-label-remove] | The label is read only when configured; failures are errors; removal fails at plan time (section 4.6). |
| F10 | Auth: the DWD subject is silently ignored for anything but key files (WIF, gcloud user ADC, metadata); the ADC quota project is dropped; a 12-scope default must all be granted or the DWD exchange fails; adding a default scope broke existing grants; docs say `impersonated_user_email` is required; `customer_id` is required; env vars collide with the `google` provider; the User-Agent is never set. | [HC #503][hc503], [#264][hc264], [#465][hc465], [#213][hc213], [#228][hc228], [macadmins auth][ma-auth] | Section 3. |
| F11 | Data sources return all-null attributes instead of an error when a lookup by ID misses, and `org_unit_path = "/"` returns nulls. | [HC #424][hc424], [macadmins data source helper][ma-ds-helper] | Not found is an error. |
| F12 | Debug logging dumps full request and response bodies. Before macadmins 1.4.0 user passwords and SMTP passwords were logged. | [macadmins logging transport][ma-logging] | Metadata only (section 8.1). |
| F13 | Imports need opaque IDs: org units need `id:XXXX` or a path without a leading slash, and a bare ID fails. | [macadmins org_unit docs][ma-ou-docs] | Human-friendly import IDs for every resource (section 4.1). |
| F14 | Chrome policy (for later): INT32 fields always fail validation, repeated fields fail, `batchModify` sometimes returns 200 without applying, reads return effective rather than explicit values, an update reverts everything to inherited before re-applying, and a changed policy file is never re-uploaded. | [HC #471][hc471], [HC #474][hc474], [macadmins chrome policy notes][ma-chrome] | Section 4.10.4. |

### 2.4 What to leave out

- **Deprecated and merged Groups Settings fields** (`whoCanAdd`, `whoCanInvite`,
  `showInGroupDirectory`, `allowGoogleCommunication`, `maxMessageBytes`,
  `messageDisplayFont` and the topic and tag families). Google merged them into
  `whoCanModerateMembers`, `whoCanModerateContent`, `whoCanAssistContent` and
  `whoCanDiscoverGroup` ([Groups Settings reference][gs-ref]). None of the
  three providers exposes them either.
- **`etag` attributes.** They change on unrelated server activity, mean
  nothing to a configuration, and add plan noise. ETags are kept in private
  state where the provider needs them (section 5.6).
- **`name` and `description` on `group_settings`.** They duplicate the Directory
  group's fields, and Google documents different length limits for the two
  APIs. Manage them on `googleworkspace_group`.
- **`block_inheritance`.** Google documents the field as deprecated with no
  effect ([orgunits reference][ref-ou]). The provider starts without deprecated
  attributes, so it isn't in the schema.
- **Users with passwords, Gmail send-as aliases with SMTP passwords, and dynamic
  groups.** See section 4.11.

### 2.5 Google API behaviours the design must handle

- **Read-after-write lag.** Right after a write, reads of the new object can
  return 404, 401 "Login Required" (new org units) or 403 "Not Authorized to
  access this resource/api" for seconds to minutes ([HC #286][hc286],
  [SamuZad #44][sz-notes]). Reads of long-lived objects also
  return the occasional spurious 404 (SamuZad 0.12.0 added a 404 retry to every
  read for this reason).
- **ETags change on their own**, for example when Google adds non-editable
  aliases or a member count changes.
- **Rate limits come in two shapes**: 429 and 403 with reason `quotaExceeded`,
  `rateLimitExceeded` or `userRateLimitExceeded`. The Directory API allows 2,400
  queries a minute per user per project and **one org unit create or update a
  second per customer** ([Directory limits][dir-limits]).
- **Org units.** The API addresses an OU by its path without the leading slash,
  or by `id:<orgUnitId>`. IDs come back with the `id:` prefix; Chrome Policy and
  role assignments want the bare ID. Names are unique among siblings regardless
  of case and can't contain `/`. The root can't be fetched by path. Only an OU
  with no child OUs and no users can be deleted ([OU guide][ou-guide]).
- **Groups.** Emails are stored lowercase. `aliases` is read-only on the group
  and changed only through `groups.aliases`; edits in a group POST or PUT are
  ignored ([groups reference][ref-groups]). Up to 30 aliases, and alias changes
  can take up to 24 hours to apply everywhere ([alias help][kb-group-alias]).
  Search results can lag up to 36 hours, so reads after writes must use
  `groups.get`, never `groups.list` with a query ([group search][dir-search-groups]).
- **Groups Settings** are addressed by email only, have no create or delete,
  return booleans as strings and the ETag only in a response header, and have
  no documented defaults for a new group. `archiveOnly = true` forces
  `whoCanPostMessage` to `NONE_CAN_POST`, and `NONE_CAN_POST` without
  `archiveOnly` is an error. `primaryLanguage` is case-sensitive. The JSON key
  for the default sender is `default_sender` in the discovery document and
  `defaultSender` in the reference ([Groups Settings reference][gs-ref],
  [discovery][d-gs]).
- **The security label** lives only in the Cloud Identity API. It is added with
  `groups.patch` (`updateMask=labels`, the full label map, scope
  `cloud-identity.groups`), returns a long-running operation, can only be added
  by a Super Admin or Groups Admin, and can never be removed ([security groups
  how-to][ci-security], [Cloud Identity discovery][d-ci]). The Directory API
  can neither read nor set it.
- **Custom schemas.** Fields can't change type, can go from single-valued to
  multi-valued but not back, and can't be renamed; schemas can't be renamed.
  A PATCH replaces the whole `fields` array ([schema guide][schema-guide],
  [performance guide][dir-perf]).
- **Domains and aliases** have no update method.
- **Quota projects.** Calls made with a user token from the admin's own OAuth
  client are billed to that client's project. Tokens minted by someone else's
  client, such as gcloud's ADC client, need `X-Goog-User-Project` and the API
  enabled on that project ([quota project][quota-project], [ADC
  troubleshooting][adc-troubleshoot]).

## 3. Provider configuration and authentication

### 3.1 Schema

```hcl
provider "googleworkspace" {
  access_token = var.admin_access_token  # the primary mode
  customer_id  = "my_customer"           # optional; this is the default
}
```

| Attribute | Type | Env var (used when unset) | Description |
| --- | --- | --- | --- |
| `access_token` | String, sensitive | `GOOGLE_OAUTH_ACCESS_TOKEN` | An OAuth 2.0 access token, used as is and never refreshed. The value itself, not a file path. |
| `credentials` | String, sensitive | `GOOGLEWORKSPACE_CREDENTIALS` | Path to, or contents of, a Google credentials JSON file: a service-account key, an `authorized_user` file, an `external_account` (workload identity federation) file or an `impersonated_service_account` file. |
| `impersonate_service_account` | String | `GOOGLEWORKSPACE_IMPERSONATE_SERVICE_ACCOUNT` | Email of a service account to impersonate through the IAM Credentials API, starting from whichever base credential is in effect. |
| `impersonate_service_account_delegates` | List(String) | none | Delegation chain for the impersonation. |
| `impersonated_user_email` | String | `GOOGLEWORKSPACE_IMPERSONATED_USER_EMAIL` | The Workspace user to act as through domain-wide delegation. Needs a service-account identity (section 3.2). |
| `oauth_scopes` | List(String) | none | Scopes requested for tokens the provider mints. Ignored, with a warning, when `access_token` is used without impersonation. Default in section 3.3. |
| `customer_id` | String | `GOOGLEWORKSPACE_CUSTOMER_ID` | The Workspace customer. Defaults to `my_customer`, the caller's own customer. |
| `quota_project` | String | `GOOGLE_CLOUD_QUOTA_PROJECT` | Project to bill and check quota against, sent as `X-Goog-User-Project`. Only needed for user credentials from someone else's OAuth client (section 3.4). |

Each attribute takes its environment variable only when it isn't set in
configuration. Schema validators reject conflicting attributes written in
configuration (`access_token` with `credentials`). Configure checks the same
rules after
environment variables are applied, because validators can't see them, and
names where each conflicting value came from.

### 3.2 Modes and precedence

The provider builds one credential in four steps.

1. **Base credential.** Exactly one of:
   - `access_token`: a static token source;
   - `credentials`: parsed by type;
   - neither: ADC (`GOOGLE_APPLICATION_CREDENTIALS`, the gcloud ADC file, then
     the metadata server).

   Setting both `access_token` and `credentials` is an error.
2. **Impersonation.** If `impersonate_service_account` is set, the base
   credential impersonates that account through the IAM Credentials API
   (`generateAccessToken`). The base identity needs
   `roles/iam.serviceAccountTokenCreator` on the account.
3. **Delegation.** If `impersonated_user_email` is set:
   - with impersonation, the token is minted for that user through IAM
     `signJwt`, which is keyless DWD;
   - without impersonation, the base credential must be a service-account key,
     whose JWT then carries the user as subject;
   - with any other base credential (user ADC, workload identity federation,
     metadata, a plain `access_token`), configuration fails, naming the reason.

   The existing providers silently drop the subject in that last case and run
   undelegated ([HC #503][hc503]).
4. **Quota project.** `quota_project` is applied when set. Otherwise the ADC
   file's `quota_project_id` is kept, because the client is built with
   `option.WithCredentials`, not a bare token source ([HC #264][hc264]).

| Mode | Configure with | Acts as | Reaches |
| --- | --- | --- | --- |
| **Admin access token** (primary) | `access_token` or `GOOGLE_OAUTH_ACCESS_TOKEN` | The admin who minted the token | Everything the token's scopes and the admin's role both allow. No service account, DWD or GCP setup beyond the OAuth client's project. |
| **ADC, user** | `gcloud auth application-default login --scopes=...` | That user | As above. `oauth_scopes` has no effect: user refresh tokens carry the scopes granted at login. gcloud's own client usually needs `quota_project`. |
| **Service account with an admin role** | `credentials`, ADC, or `impersonate_service_account`; no subject | The service account | Directory, Groups Settings and Cloud Identity, if a role is assigned to the service account in the Admin console. Google allows any role except Super Admin ([Cloud Identity setup][ci-setup]). |
| **Domain-wide delegation** | A service-account identity plus `impersonated_user_email` | The named user | Every scope in `oauth_scopes`, which must all be granted to the client ID in the Admin console, or the exchange fails as a whole. |

### 3.3 Scopes

With `access_token`, the token's scopes are whatever its minting client asked
for; the provider never asks for more. For minted tokens, `oauth_scopes`
defaults to what the v0.1 resources need:

```text
https://www.googleapis.com/auth/admin.directory.orgunit
https://www.googleapis.com/auth/admin.directory.domain
https://www.googleapis.com/auth/admin.directory.userschema
https://www.googleapis.com/auth/admin.directory.group
https://www.googleapis.com/auth/apps.groups.settings
```

The default never grows within a major version. Adding a scope to a DWD
request fails the whole exchange when the Admin console grant lacks it, which
is how macadmins 1.2.0 broke existing setups. Data sources and the security
label document the extra scopes they need, and users add them to
`oauth_scopes` explicitly. Section 4.9 lists the scopes and Admin console
privileges for every resource and data source.

Every operation the provider performs is listed in one internal table with its
API, method and the scopes Google accepts for it. The table drives the error
messages in section 6 and the plan-time scope check in section 3.6, and a unit
test fails if a call site has no entry.

### 3.4 Quota project

Google bills client-based APIs to the project of the OAuth client that minted
the token. For the primary mode, that is the admin's own client, so the
project needs the Admin SDK API, the Groups Settings API and, for the security
label, the Cloud Identity API enabled, and no `quota_project` is needed. Tokens
minted by another client, such as gcloud's, need `quota_project` (or the ADC
file's `quota_project_id`), the APIs enabled there, and
`serviceusage.services.use` on it. Errors name the consumer project Google
reports (section 6).

### 3.5 Customer

`customer_id` defaults to `my_customer`, which every Directory call in scope
accepts. The real `C…` ID is looked up once, lazily, only for calls that need
it (Cloud Identity `groups.create` in later versions). No v0.1 call needs it.

### 3.6 Token lifetime and preflight

A static token is never refreshed. When a call returns 401, the provider asks
Google's `tokeninfo` endpoint about the token and reports whether it expired
and when. The token is sent only to Google.

The same `tokeninfo` response, fetched lazily at most once per provider
instance, lists the token's scopes. During plan, a resource that will need a
scope the token lacks fails with the scope's name before anything is changed.
This applies to every mode, since the provider always holds the token it uses.
If `tokeninfo` is unreachable, the check is skipped and the API's own 403 is
translated instead.

## 4. Resources and data sources

### 4.1 Conventions

**Optional means unmanaged when omitted.** Every optional attribute that
Google stores is Optional+Computed with no default. When the configuration
omits it, the plan keeps the prior state value (`UseStateForUnknown`, which
since framework 1.15.1 also keeps a null), nothing is sent, and the value is
refreshed from Google like any other. To clear a string, set it to `""`. Where
Google has a default, the attribute's documentation states it. Removing an
attribute from configuration therefore stops managing it rather than
resetting it. This is a deliberate change from SDKv2 habits, and each
resource's documentation says so.

**Volatile computed values** such as `direct_members_count` and `verified` don't
use `UseStateForUnknown`. They are unknown in any plan that updates the
resource, so the provider never promises a value Google might change.

**Normalisation.** Two custom string types carry semantic equality, so a value
Google rewrites is not a diff:

- `email`: compared case-insensitively. State keeps the configured spelling
  when it matches Google's lowercase value.
- `org_unit_path`: a leading slash is added, a trailing slash is ignored, and
  segments compare case-insensitively, as Google does for sibling names.

Sets of emails (group `aliases`) use a set type whose semantic equality
compares lowercased members. Enumerations are validated with exact,
upper-case values, because Google returns them that way and a case-insensitive
validator only moves the diff ([macadmins][ma-gs-schema]).

**IDs and import.** Every resource keeps a computed `id` in the same format as
the existing providers (section 7.3), and accepts human-friendly import IDs:

| Resource | Import ID forms | Stored `id` |
| --- | --- | --- |
| `org_unit` | `/path/to/ou`, `id:<orgUnitId>` | `id:<orgUnitId>` |
| `domain` | domain name | domain name |
| `domain_alias` | alias name | alias name |
| `schema` | schema name, schema ID | schema ID |
| `group` | email, alias, group ID | group ID |
| `group_settings` | email, alias, group ID | group email |

`ImportState` resolves the friendly form to the canonical ID with one API
call, so `import` blocks and `terraform import` behave the same. An unparseable
ID fails with the accepted forms in the message.

**Collections.**

| Collection | Semantics |
| --- | --- |
| `group.aliases` | Authoritative once set: aliases not in the set are removed. Omitted: not managed. |
| `schema.fields` | Authoritative: fields not in the list are removed from the schema. |
| `domain.domain_aliases`, `group.non_editable_aliases` | Computed only. |
| Membership | Not managed in v0.1. |

**Not found.** A resource whose object is gone (two 404s two seconds apart) is
removed from state with a warning. A data source that finds nothing is an
error.

**Timeouts.** Each resource has a `timeouts` block (`create`, `read`, `update`,
`delete`) using `terraform-plugin-framework-timeouts`. It is a block, not an
attribute, so configurations and state from the SDKv2 providers stay valid.
The defaults are 5 minutes, and 10 minutes for `group` create and update.

**Resource identity** (Terraform 1.12+) is left out of v0.1. On OpenTofu 1.12
and 1.13, a `moved` block into a resource type with a required identity
attribute fails ([opentofu#4666][otf4666]), and the fix is held for 1.14.
Identity can be added in a minor release once a fixed OpenTofu is out; it
doesn't change import IDs.

### 4.2 `googleworkspace_org_unit`

| Attribute | Mode | Notes |
| --- | --- | --- |
| `name` | Required | No `/`. Renames in place. |
| `parent_org_unit_path` | Optional+Computed | `/` for a top-level OU. Path type. Exactly one of the two parent attributes must be configured. |
| `parent_org_unit_id` | Optional+Computed | Accepts `id:XXXX` or `XXXX`; stored with the prefix. |
| `description` | Optional+Computed | `""` clears. |
| `org_unit_path` | Computed | Unknown in the plan when `name` or the parent changes. |
| `org_unit_id` | Computed | `id:`-prefixed. |
| `id` | Computed | Same as `org_unit_id`. |

- **Create:** resolve the parent path to an ID, then `orgunits.insert`, then poll
  `orgunits.get(id:…)` until it returns the new OU.
- **Parent created in the same apply.** If the parent path doesn't exist yet,
  create waits for it, up to the create timeout. Terraform has no ordering
  between instances of one `for_each` resource, so a new OU under a new parent
  otherwise fails and needs a second apply. The error after the wait names
  the missing parent.
- **Update:** one PATCH with the changed fields. A parent change resolves the
  parent's ID and sends `parentOrgUnitId`, so the move doesn't depend on path
  encoding. Changing one parent attribute marks the other unknown. When the
  parent is given by ID, any change to the OU marks both paths unknown, since
  an ancestor may be renamed in the same apply; with the parent given by path,
  a known planned path is kept and the next refresh corrects it.
- **Addressing:** reads and writes always use `id:<orgUnitId>`, which avoids
  path encoding of spaces and reserved characters, and keeps working when an
  ancestor is renamed.
- **Delete:** `orgunits.delete`, then poll until 404. Google refuses to delete
  an OU with users, devices or child OUs. When child OUs exist, delete waits for
  them, up to the delete timeout, because they may be deleted in the same apply
  (the mirror of create waiting for a parent); otherwise the error says to move
  the users and devices first.
- **Rate limit:** org unit writes are serialised to one a second per customer,
  Google's documented limit.
- **Import:** `/path` or `id:XXXX`. The root `/` is not a managed object and
  can't be imported.

### 4.3 `googleworkspace_domain`

| Attribute | Mode | Notes |
| --- | --- | --- |
| `domain_name` | Required, RequiresReplace | Compared case-insensitively. |
| `verified` | Computed | Volatile. |
| `is_primary` | Computed | |
| `creation_time` | Computed (Int64, epoch ms) | |
| `domain_aliases` | Computed, Set(String) | Alias names. |
| `id` | Computed | The domain name. |

- **Create:** `domains.insert`. The domain then needs DNS verification in the
  Admin console; the Site Verification API is out of scope.
- **No update:** Google has no update method.
- **Delete:** `domains.delete`. A plan that destroys the primary domain fails at
  plan time. Google refuses to delete a domain that users, groups or aliases
  still use, and the error explains that.
- **Import:** the domain name.

### 4.4 `googleworkspace_domain_alias`

| Attribute | Mode | Notes |
| --- | --- | --- |
| `domain_alias_name` | Required, RequiresReplace | |
| `parent_domain_name` | Required, RequiresReplace | Was Optional in the existing providers, which planned a replacement whenever it was omitted. |
| `verified` | Computed | Volatile. |
| `creation_time` | Computed | |
| `id` | Computed | The alias name. |

Insert, get and delete only. Import by alias name.

### 4.5 `googleworkspace_schema`

| Attribute | Mode | Notes |
| --- | --- | --- |
| `schema_name` | Required, RequiresReplace | Letters, digits, `_`, `-`. Google can't rename a schema. |
| `display_name` | Optional+Computed | Google requires one on create; if omitted, the provider sends `schema_name`. Never enforced afterwards. |
| `fields` | List block, at least 1 | Authoritative. A block, so `dynamic "fields"` keeps working. |
| `fields.field_name` | Required | Can't be renamed. A rename is a removal plus an addition. |
| `fields.field_type` | Required | `BOOL`, `DATE`, `DOUBLE`, `EMAIL`, `INT64`, `PHONE`, `STRING`. Changing the type of an existing field fails at plan time. |
| `fields.display_name` | Optional+Computed | If omitted on create, the provider sends `field_name`, because Google requires a value. |
| `fields.multi_valued` | Optional+Computed | Google default `false`. `true` to `false` fails at plan time. |
| `fields.indexed` | Optional+Computed | Google default `true`. |
| `fields.read_access_type` | Optional+Computed | `ALL_DOMAIN_USERS` (Google default) or `ADMINS_AND_SELF`. Google says changes take up to 24 hours to apply. |
| `fields.numeric_indexing_spec` | List block, at most 1 | `min_value`, `max_value` (Float64, Optional). Only for `INT64` and `DOUBLE`. |
| `fields.field_id` | Computed | |
| `schema_id` | Computed | |
| `id` | Computed | Same as `schema_id`. |

- **Field order:** `fields` stays a list, because order is how the Admin console
  shows them. Read reorders Google's fields to match prior state by
  `field_name` and appends unknown fields at the end, so Google's ordering
  never shows as a diff ([HC #366][hc366]).
- **Plan:** a list-level plan modifier fills unconfigured optional field
  attributes from the prior-state field with the same name, not the same
  index. A field inserted in the middle therefore doesn't inherit its
  neighbour's computed values.
- **Update:** `schemas.patch` with the complete field list, since a PATCH
  replaces the array anyway.
- **Removed fields:** Google's guide shows fields being removed by omitting
  them. What happens to users' stored values is undocumented; the docs warn,
  and section 10.5 checks it on a test tenant.
- **No replacement on field changes.** Nothing inside `fields` forces
  replacement of the schema. Changes Google rejects are plan errors that
  explain the alternative (a new field name). Deleting a schema erases every
  user's values in it, so the docs recommend `prevent_destroy`.
- **Import:** schema name or ID. An import has no prior order, so fields take
  Google's order; writing them in that order avoids a reorder on the first
  apply.

### 4.6 `googleworkspace_group`

| Attribute | Mode | Notes |
| --- | --- | --- |
| `email` | Required | Email type. Changing it renames the group in place. |
| `name` | Optional+Computed | |
| `description` | Optional+Computed | `""` clears. Up to 4,096 characters. |
| `aliases` | Optional+Computed, Set(String) | Authoritative once set; case-insensitive; at most 30. |
| `non_editable_aliases` | Computed, Set(String) | Volatile. |
| `admin_created` | Computed | |
| `direct_members_count` | Computed (Int64) | Volatile. |
| `security_group` | Optional+Computed, Bool | See below. |
| `id` | Computed | The group ID. |

- **Create:**
  1. `groups.insert`, then poll `groups.get(id)` until it answers.
  2. Insert each alias, then poll until all are present.
  3. Apply the security label if configured `true`.
- **Update:**
  1. Rename first and wait until reads return the new email.
  2. Reconcile aliases: delete the ones removed from the set, including the old
     address Google adds on a rename when it isn't configured; insert the
     added ones. After a rename, keep watching for the old address for a
     settle window (30 seconds), because Google sometimes adds it late.
  3. PATCH `name` and `description`.
  4. Apply the label.

  When `email` changes and `aliases` isn't configured, the plan marks
  `aliases` unknown, because Google will add the old address.
- **Delete:** `groups.delete`; a 404 counts as done.
- **Import:** email, alias or ID.

**Security label decision.** The label stays an attribute, `security_group`,
not a separate resource, because the existing provider exposes it that way and
a configuration should switch by changing `source` alone. The attribute is
opt-in, and it's the only thing on a group that talks to Cloud Identity:

| Configured | Behaviour | Cloud Identity calls |
| --- | --- | --- |
| omitted | Not managed; state keeps its last known value (null for new groups). | None. |
| `true` | Ensures the label: looks the group up (`groups:lookup`), then `groups.patch` with `updateMask=labels` and the existing labels plus `cloudidentity.googleapis.com/groups.security`, and waits for the operation. Needs `cloud-identity.groups` and a Super Admin or Groups Admin. | On create, and on plans where the state isn't already `true`. |
| `false` | Asserts the group isn't a security group. Checked when the plan starts managing the attribute or changes it. | One lookup and one get, at plan time. |
| `true` to `false` | Plan-time error: Google can't remove the label. | None. |

- **Refresh** never calls Cloud Identity, except once right after an import,
  when it records the label if the token can read it. A token that can't read
  it leaves the value null rather than failing the import. A configured value
  then triggers the plan-time check, which does fail clearly.
- **No refresh-time check is needed for drift.** Google never removes a label,
  so the only out-of-band change possible is someone adding one to a group
  configured `false`, and that is caught the next time the attribute is
  checked.
- **Scopes:** reading needs `cloud-identity.groups.readonly`; adding needs
  `cloud-identity.groups`. A token with only the read-only scope can manage
  `false` and adopt existing security groups as `true`, but can't make a new
  security group. The plan-time scope check says so before anything changes.

### 4.7 `googleworkspace_group_settings`

| Attribute | Mode | Values |
| --- | --- | --- |
| `email` | Required | Email type. A change updates in place, following a group rename. |
| `who_can_join` | Optional+Computed | `ANYONE_CAN_JOIN`, `ALL_IN_DOMAIN_CAN_JOIN`, `INVITED_CAN_JOIN`, `CAN_REQUEST_TO_JOIN` |
| `who_can_view_membership` | Optional+Computed | `ALL_IN_DOMAIN_CAN_VIEW`, `ALL_MEMBERS_CAN_VIEW`, `ALL_MANAGERS_CAN_VIEW`, `ALL_OWNERS_CAN_VIEW` |
| `who_can_view_group` | Optional+Computed | `ANYONE_CAN_VIEW`, `ALL_IN_DOMAIN_CAN_VIEW`, `ALL_MEMBERS_CAN_VIEW`, `ALL_MANAGERS_CAN_VIEW`, `ALL_OWNERS_CAN_VIEW` |
| `who_can_post_message` | Optional+Computed | `NONE_CAN_POST`, `ALL_MANAGERS_CAN_POST`, `ALL_MEMBERS_CAN_POST`, `ALL_OWNERS_CAN_POST`, `ALL_IN_DOMAIN_CAN_POST`, `ANYONE_CAN_POST` |
| `who_can_leave_group` | Optional+Computed | `ALL_MANAGERS_CAN_LEAVE`, `ALL_MEMBERS_CAN_LEAVE`, `ALL_OWNERS_CAN_LEAVE`, `NONE_CAN_LEAVE` |
| `who_can_contact_owner` | Optional+Computed | `ALL_IN_DOMAIN_CAN_CONTACT`, `ALL_MANAGERS_CAN_CONTACT`, `ALL_MEMBERS_CAN_CONTACT`, `ANYONE_CAN_CONTACT`, `ALL_OWNERS_CAN_CONTACT` |
| `who_can_moderate_members` | Optional+Computed | `ALL_MEMBERS`, `OWNERS_AND_MANAGERS`, `OWNERS_ONLY`, `NONE` |
| `who_can_moderate_content` | Optional+Computed | `ALL_MEMBERS`, `OWNERS_AND_MANAGERS`, `OWNERS_ONLY`, `NONE` |
| `who_can_assist_content` | Optional+Computed | `ALL_MEMBERS`, `OWNERS_AND_MANAGERS`, `MANAGERS_ONLY`, `OWNERS_ONLY`, `NONE` |
| `who_can_discover_group` | Optional+Computed | `ANYONE_CAN_DISCOVER`, `ALL_IN_DOMAIN_CAN_DISCOVER`, `ALL_MEMBERS_CAN_DISCOVER` |
| `allow_external_members` | Optional+Computed | Bool |
| `allow_web_posting` | Optional+Computed | Bool |
| `archive_only` | Optional+Computed | Bool |
| `is_archived` | Optional+Computed | Bool |
| `members_can_post_as_the_group` | Optional+Computed | Bool |
| `include_in_global_address_list` | Optional+Computed | Bool |
| `include_custom_footer` | Optional+Computed | Bool |
| `custom_footer_text` | Optional+Computed | Up to 1,000 characters; `""` clears. |
| `send_message_deny_notification` | Optional+Computed | Bool |
| `default_message_deny_notification_text` | Optional+Computed | Up to 10,000 characters; `""` clears. |
| `enable_collaborative_inbox` | Optional+Computed | Bool |
| `favorite_replies_on_top` (new) | Optional+Computed | Bool |
| `message_moderation_level` | Optional+Computed | `MODERATE_ALL_MESSAGES`, `MODERATE_NON_MEMBERS`, `MODERATE_NEW_MEMBERS`, `MODERATE_NONE` |
| `spam_moderation_level` | Optional+Computed | `ALLOW`, `MODERATE` (Google's documented default), `SILENTLY_MODERATE`, `REJECT` |
| `reply_to` | Optional+Computed | `REPLY_TO_CUSTOM`, `REPLY_TO_SENDER`, `REPLY_TO_LIST`, `REPLY_TO_OWNER`, `REPLY_TO_IGNORE`, `REPLY_TO_MANAGERS` |
| `custom_reply_to` | Optional+Computed | Email; `""` clears. |
| `primary_language` | Optional+Computed | Case-sensitive language tag such as `en_US`. |
| `custom_roles_enabled_for_settings_to_be_merged` | Computed | Read-only in the API. |
| `id` | Computed | The group email. |

The enum lists follow the existing provider and the discovery document. Values
Google accepts but doesn't document, such as `ALL_OWNERS_CAN_VIEW`, stay
accepted, and section 10.5 checks them on a test tenant.

- **Create:** there is no create API. The provider PATCHes only the configured
  fields, then reads every field back. Adopting an existing group changes only
  what the configuration states.
- **Update:** PATCH only the changed fields.
- **Delete:** removes the resource from state with a warning that the settings
  stay on the group.
- **Read:** for ten minutes after the resource is created, a 404 is checked
  against the Directory: if the group exists there, the read waits for the
  Groups Settings API to catch up; if it doesn't, the settings are gone.
  Otherwise two 404s drop it from state.
- **Email changes:** an `email` change PATCHes the new address, after polling
  until the Groups Settings API knows it ([SamuZad #35][sz35] notes the same
  lag).
- **Import:** email, alias or group ID. An alias or ID is resolved to the
  primary email through `groups.get`, which needs a Directory group scope.

Plan-time validation:

- `archive_only = true` with any `who_can_post_message` other than
  `NONE_CAN_POST` is an error, and so is `NONE_CAN_POST` with `archive_only =
  false`.
- When `archive_only` changes and `who_can_post_message` isn't configured, the
  latter is unknown in the plan, because Google rewrites it.
- `reply_to = "REPLY_TO_CUSTOM"` needs `custom_reply_to`.
- `default_message_deny_notification_text` needs
  `send_message_deny_notification = true` when both are known.
- Length limits are checked.

**Left out of v0.1.** `whoCanAddExternalMembers` is in the discovery document
but not in Google's Go client, so it can't be sent without bypassing the
client. `default_sender` is sent as `default_sender` by the Go client while the
reference documents `defaultSender`; it ships once a live tenant shows which key
the API reads (section 10.5).

### 4.8 Data sources

| Data source | Inputs | Outputs | Call |
| --- | --- | --- | --- |
| `googleworkspace_customer` | none (uses the provider's `customer_id`) | `id` (the `C…` ID), `customer_domain`, `alternate_email`, `language`, `phone_number`, `creation_time`, `postal_address` (object) | `customers.get` |
| `googleworkspace_org_unit` | Exactly one of `org_unit_path` (`/` allowed) or `org_unit_id` | The resource's attributes | `orgunits.get`, or `orgunits.list` for `/` |
| `googleworkspace_org_units` | Optional `parent_org_unit_path` or `parent_org_unit_id` (default root); optional `type`: `children` (Google's default), `all` or `all_including_parent` | `org_units`: list of {`org_unit_id`, `org_unit_path`, `name`, `description`, `parent_org_unit_id`, `parent_org_unit_path`}, sorted by path | `orgunits.list` |
| `googleworkspace_group` | Exactly one of `id` or `email` (an alias works too); optional `include_security_label` | The resource's attributes; `security_group` only when `include_security_label` is true | `groups.get` (+ Cloud Identity lookup and get) |
| `googleworkspace_groups` | Optional `domain`, optional `query` (Directory search syntax) | `groups`: list of {`id`, `email`, `name`, `description`, `aliases`, `non_editable_aliases`, `admin_created`, `direct_members_count`}, sorted by email | `groups.list`, paged at 200 |
| `googleworkspace_domain` | `domain_name` | The resource's attributes | `domains.get` |
| `googleworkspace_privileges` | none | `items`: flattened list of {`service_id`, `service_name`, `privilege_name`, `is_org_unit_scopable`, `parent_privilege_name`} | `privileges.list` |
| `googleworkspace_roles` | none | `roles`: list of {`id`, `name`, `description`, `is_system_role`, `is_super_admin_role`, `privileges` (set of {`service_id`, `privilege_name`})} | `roles.list`, paged |
| `googleworkspace_role_assignments` | Optional `role_id`; optional `user_key` (email or ID); optional `include_indirect` (needs `user_key`) | `role_assignments`: list of {`id`, `role_id`, `assigned_to`, `assignee_type`, `scope_type`, `org_unit_id`, `condition`} | `roleAssignments.list`, paged through empty pages that still carry a token |

The last three serve an admin-role audit and need only
`admin.directory.rolemanagement.readonly`.

### 4.9 Scopes and Admin console privileges

Read operations accept either the read-only or the full scope; the table lists
the narrowest. Privilege names are the Admin console's "Admin API privileges";
section 10.5 confirms each one on a test tenant before release.

| Object | Read scope | Write scope | Admin privilege |
| --- | --- | --- | --- |
| `org_unit` (resource and data sources) | `admin.directory.orgunit.readonly` | `admin.directory.orgunit` | Organizational Units: Read, Create, Update, Delete |
| `domain`, `domain_alias` | `admin.directory.domain.readonly` | `admin.directory.domain` | Domain Settings |
| `schema` | `admin.directory.userschema.readonly` | `admin.directory.userschema` | Users: Manage user custom attributes (schema management) |
| `group` (resource and data sources) | `admin.directory.group.readonly` | `admin.directory.group` | Groups: Read, Create, Update, Delete |
| `group.security_group` | `cloud-identity.groups.readonly` | `cloud-identity.groups` | Super Admin or Groups Admin (Google's rule for adding the label) |
| `group_settings` | `apps.groups.settings` | `apps.groups.settings` | Groups: Read, Update |
| `customer` | `admin.directory.customer.readonly` | n/a | Any admin role |
| `privileges`, `roles`, `role_assignments` | `admin.directory.rolemanagement.readonly` | n/a | Admin roles: Read |

The scope set a Workspace admin needs to run every v0.1 resource and data
source, including reading but not adding security labels, is the five default
scopes plus `admin.directory.customer.readonly`,
`cloud-identity.groups.readonly` and
`admin.directory.rolemanagement.readonly`. `openid` and `email` are harmless
extras that let `tokeninfo` report the admin's address in error messages.

### 4.10 After v0.1

These are designed now so v0.1 doesn't paint them into a corner. Roles, role
assignments, group membership and Chrome policy are implemented for releases
after v0.1. Where the implementation differs from the
first design, the text below says so.

#### 4.10.1 `googleworkspace_role`

- **Attributes:**
  - `name` (Required)
  - `description` (Optional+Computed)
  - `privileges`: Required, authoritative set of {`service_id`,
    `privilege_name`}
  - `is_system_role`, `is_super_admin_role`, `id` (Computed)
- **Writes:** `roles.patch` for in-place updates.
- **System roles:** they can't be modified, so a plan that changes an imported
  system role fails at plan time.
- **Plan-time validation:** privileges are checked against
  `privileges.list`, so a typo fails at plan rather than at apply.
- **Import:** role ID or name.
- **Needs:** `admin.directory.rolemanagement` and, for most changes, a Super
  Admin.

#### 4.10.2 `googleworkspace_role_assignment`

- **No update API,** so every input is RequiresReplace.
- **Attributes:**
  - `role_id`: the numeric role ID (names aren't accepted: a name can't be
    stored in a RequiresReplace attribute without a lookup on every plan; the
    `googleworkspace_roles` data source maps names to IDs)
  - `assigned_to`: accepts a user, group or service-account email, or a
    unique ID; an email is resolved to the ID
  - `scope_type`: Optional+Computed; Google default `CUSTOMER`
  - `org_unit_id`: path or ID, sent without the `id:` prefix; required for
    `ORG_UNIT`, which is checked at plan time
  - `condition`: Optional
  - `assignee_id`, `assignee_type`, `id`: Computed
- **Equivalent forms:** an email and the ID it resolves to, or an org unit ID
  with and without its prefix, are not replacements. ModifyPlan resolves the
  email at plan time and compares it with the stored `assignee_id`.
- **Normalisation:** the existing provider's lower-case `scope_type`
  replacement loop disappears with exact enum validation.
- **Import:** the assignment ID.

#### 4.10.3 Group membership

Two resources, mirroring the existing ones but fixing their bugs:

- **`googleworkspace_group_member`:** additive, one member.
  - `group_id`: email or ID (the existing providers' name, which required the
    ID)
  - `email`: Email type
  - `role` and `delivery_settings`: Optional+Computed
  - `type`, `status`, `member_id`: Computed (Google works out `type` from the
    address and ignores a configured one)
  - Import as `<group>/<member>` or the existing `groups/<group ID>/members/<member ID>`.
- **`googleworkspace_group_members`:** authoritative, a set of `members`
  blocks keyed by email. Each block has `email` (lowercase), `role` (omit for
  `MEMBER`) and `delivery_settings`. The existing providers' computed `type`,
  `status` and `id` inside the blocks are gone: computed values inside set
  elements change the elements' identity and produce perpetual diffs.
- **Group identity:** a `group_id` written as an email that doesn't resolve at
  plan time, while the group in state still exists, is treated as a rename in
  the same apply and confirmed at apply, so renaming a group never replaces
  its memberships. The same applies to `role_assignment.assigned_to`.
- **Fixes:**
  - A 409 on a retried insert is reconciled by reading the member, and
    adopted only if it matches what was sent ([HC #307][hc307]).
  - Members are matched by ID, so an alias or a user's old address doesn't
    flap; `group_members` keeps the address it was given in private state.
  - A list read right after inserts is polled until it matches the
    configuration ([SamuZad #40][sz40]).
  - `delivery_settings`, which the list call doesn't return, is sent when
    configured and not checked for drift in `group_members`;
    `group_member` reads it per member.

#### 4.10.4 Chrome policy

Resources keep the existing names and the `policies { schema_name,
schema_values }` shape, with values as JSON strings, so configurations still
switch:

- `chrome_policy` (org unit target)
- `chrome_group_policy`
- `chrome_policy_file`
- `chrome_policy_group_priority_ordering`

Fixes for the problems in F14:

- **Validation** runs at plan time against the live policy schema, with
  correct handling of INT32, INT64-as-string, repeated and map fields. A
  `null` value is rejected; an empty message is written `{}`.
- **Read** uses `resolve` and keeps only values whose `sourceKey` equals the
  target, so inherited values aren't mistaken for local ones. Only configured
  keys are compared.
- **Each additional target key** is read separately.
- **Update** never reverts a schema that stays configured. It `batchModify`s
  with an exact `updateMask`, and `batchInherit`s or `batchDelete`s only
  removed schemas.
- **Writes are verified** by reading back, because `batchModify` can return 200
  without applying ([HC #474][hc474]).
- **Import** writes values the way `jsonencode` does, with INT64 values as
  numbers, so a matching configuration plans no changes. Target key values
  may contain `/`, as web app IDs do.
- **`chrome_policy_file`** hashes the file at plan time (`file_hash`), so
  changed content re-uploads; a file created in the same run is hashed at
  apply.
- **`chrome_policy_group_priority_ordering`** always sends the full set of
  groups, which Google requires to include every group with any policy for
  the app, and skips the call when the order already matches. Its ID and
  import include the target keys. Groups may be written as emails or IDs;
  private state maps each written form to its ID. Google can't clear an
  ordering, so destroy only removes it from state.
- **Keys removed from `schema_values`** stop being managed, following the
  rule in 4.1; schemas removed from `policies` revert (org units) or are
  deleted (groups).
- **`additional_target_keys`** form one target, as the API defines it, and
  keep their written order. The existing provider made each entry a separate
  target.
- **Writes** are spaced two seconds apart, under Google's 30 a minute.
- **Needs:** `chrome.management.policy`, the Chrome Policy API enabled, and a
  client-side limit of 30 writes a minute ([Chrome Policy quotas][cp-quotas]).

### 4.11 Out of scope

- **Users, and users with passwords.** User lifecycle usually belongs to an
  identity provider. A password resource would need write-only attributes
  (`password_wo` plus `password_wo_version`, Terraform and OpenTofu 1.11+) so
  no password reaches state. It can be added later on that basis.
- **Gmail send-as aliases** need per-user delegation and SMTP passwords; same
  reasoning.
- **Dynamic groups** need Enterprise or Cloud Identity Premium. Google rewrites
  their queries, and query changes only apply through the v1beta1 API
  ([macadmins #14][ma14], [SamuZad #32][sz32]).

## 5. Consistency

### 5.1 Contexts and deadlines

Every API call takes the Terraform context, which carries the operation's
timeout. There is no hidden per-request window ([HC #431][hc431]). Retrying
stops at the deadline, and the error then says what was being waited for.

### 5.2 Retry classes

The Google Go clients don't retry. The provider wraps each call in a retry
policy chosen by the call site, not by a global transport.

| Condition | Retried | Notes |
| --- | --- | --- |
| 429; 403 `rateLimitExceeded`, `userRateLimitExceeded`, `quotaExceeded` | Every method | Honours `Retry-After`. |
| 500, 502, 503, 504, `backendError`, connection reset or timeout | GET, PATCH, PUT, DELETE | |
| The same, on an insert | Yes, then reconcile | Section 5.3. |
| 404, 401 "Login Required", 403 "Not Authorized" on the object just written | Only in the post-write wait for that object | Section 5.4. |
| 404 on refresh | One re-read after 2 s | Then removed from state. |
| 401 otherwise | No | Translated, with `tokeninfo` details. |
| Token exchange failure (`oauth2.RetrieveError`, impersonation) | No | No API call was made; never marked ambiguous. |
| 412 and every other 4xx | No | |

Backoff is exponential with full jitter: base 1 s, factor 2, cap 30 s, until
the deadline. That is Google's guidance of 2^n s plus jitter, without a fixed
retry count ([Directory limits][dir-limits]). Errors are classified from the
structured `apierror` reason first, then the legacy `errors[].reason`, and the
message text only for the two documented transient messages.

### 5.3 Inserts that may have succeeded

A 5xx or a dropped connection on an insert doesn't say whether the object was
created. The provider retries. If the retry returns 409, it reads the object
by its natural key: OU path, group email, schema name, domain or alias name.
If what it finds matches what was sent, the create succeeded. Anything else is
a 409 error that suggests an `import` block. A genuine 409 on the first
attempt gets the same suggestion.

### 5.4 Read after write

After a create or update, the provider polls the object by ID until the read
reflects every field it wrote: email, name, parent, the alias set, the field
list. That read becomes the new state. This replaces the ETag-counting
heuristic, which can't tell "settled" from "unchanged" and resets on unrelated
churn. Each wait is bounded by a converge window of two minutes inside the
operation timeout, so a slow phase leaves time for the phases after it (a
group's aliases and security label). 404 is tolerated for the whole window;
401 "Login Required" and 403 "Not Authorized" or "(or it may not exist)" for
up to three minutes from the first one.

If the write succeeded but the read never converges in that window, the
provider saves the planned values it wrote, plus the server-assigned ID, and
returns a warning instead of an error. The resource isn't tainted, and the next refresh
corrects any difference ([HC #475][hc475]).

Deletes poll until 404 for up to a minute, so a delete followed by a re-create
with the same name in one apply doesn't collide. A delete that doesn't settle
in that time is a warning.

### 5.5 Ordering within one apply

Terraform orders only through references. Two places need help from the
provider:

- **A new org unit whose parent is created in the same apply** waits for the
  parent (section 4.2).
- **Group settings right after a group create** wait out the Groups Settings
  API's lag (section 4.7).

Everything else is expressed through references, such as `email =
googleworkspace_group.x.email`.

### 5.6 ETags and preconditions

ETags are kept in private state, not as attributes. The Directory API's
support for `If-Match` (a 412 on mismatch) is undocumented. If a test tenant
shows it works (section 10.5), updates send the ETag from the last read, and a
412 becomes "changed outside Terraform since the last refresh; run plan
again." If it doesn't work, no preconditions are sent: the provider relies on
the refresh before every plan. The Groups Settings API returns its ETag only in
a response header and is treated the same way.

### 5.7 Rate limits

Org unit writes are serialised to one a second per customer. Chrome Policy
writes will be limited to 30 a minute. Everything else relies on backoff,
because Terraform's default parallelism of 10 stays well under 2,400 queries a
minute.

### 5.8 Token expiry

A static token lasts an hour and is never refreshed, so an apply that outlives
it fails with 401. The message gives the expiry time from `tokeninfo` and says
to start the apply with a fresh token or use a refreshing mode.

## 6. Errors and diagnostics

Every API error becomes one diagnostic. Its summary names the operation and
the object; its detail gives the HTTP status, Google's reason, Google's
message, and the remediation:

| Google response | Detection | Diagnostic |
| --- | --- | --- |
| 401 | status | "Google rejected the credentials for `<op>`." The detail gives the token's expiry from `tokeninfo` or says it is invalid, and notes that `access_token` is used as is. |
| 403, missing scope | `ACCESS_TOKEN_SCOPE_INSUFFICIENT` or `insufficientPermissions` | "`<op>` needs the OAuth scope `<scope>`." The detail lists the token's scopes from `tokeninfo` and how to add the scope for the active mode: the token's client, `oauth_scopes`, or the DWD grant. |
| 403, API disabled | `SERVICE_DISABLED` or `accessNotConfigured` | "The `<API>` is not enabled in project `<consumer>`." The detail gives the console link and explains the client project versus `quota_project`. |
| 403, quota project | `USER_PROJECT_DENIED` | "`<principal>` can't use `<project>` as a quota project." It needs `serviceusage.services.use`. |
| 403, privilege | `forbidden` / "Not Authorized to access this resource/api" | "`<principal>` lacks the Admin console privilege for `<op>`." The detail names the privilege from section 4.9 and, with DWD, the delegated user. |
| 404 in a data source | status | "`<type>` `<key>` not found." |
| 409 on create | `duplicate` | "`<type>` `<key>` already exists." The detail gives the `import` block with the right ID. |
| 400 | `invalid`, `required`, `badRequest` | Google's message, plus a hint for known cases: missing OU parent, `primary_language` case, `NONE_CAN_POST` without `archive_only`, a schema change Google forbids. |
| 412 | `conditionNotMet` | "Changed outside Terraform since the last refresh." |
| Rate limit after the deadline | reasons from section 5.2 | Names the quota and suggests lower `-parallelism`. |
| DWD exchange failure | `unauthorized_client` from the token endpoint | Lists the requested scopes and says every one must be granted to the client ID in the Admin console. |

The principal's email comes from `tokeninfo` when the token carries the
`email` scope.

Diagnostics never include request bodies, tokens or credentials. Google's error
bodies don't echo them.

## 7. Naming, compatibility and migration

### 7.1 Names

- **Type names:** the provider keeps `googleworkspace_` and the existing type
  names, so state moves without `moved` blocks.
- **Attribute names:** they match `macadmins/googleworkspace` except where 7.2
  says otherwise.
- **New attributes and data sources** use Google's field names in snake case.

### 7.2 Deliberate breaks

| Where | Change | Why | Effect after switching |
| --- | --- | --- | --- |
| Provider | `customer_id` is optional, defaulting to `my_customer` | The API accepts it | None |
| Provider | `access_token` takes the token only, not a file path | A path and a token are ambiguous | Pass `file(...)` |
| Provider | `credentials` reads only `GOOGLEWORKSPACE_CREDENTIALS`, not `GOOGLEWORKSPACE_CLOUD_KEYFILE_JSON` or `GOOGLE_CREDENTIALS` | `GOOGLE_CREDENTIALS` belongs to the `google` provider and silently changed this provider's identity | Rename the env var |
| Provider | `service_account` replaced by `impersonate_service_account`, generalised to any base credential | The old name didn't say what it did, and it only worked with `access_token` | Rename the attribute |
| Provider | `impersonated_user_email` fails when it can't be honoured | It was silently ignored for non-key credentials | A configuration error instead of undelegated calls |
| Provider | Default `oauth_scopes` is the five v0.1 resource scopes, not twelve | Every default scope must be in the DWD grant | DWD setups with narrower grants start working; data sources may need explicit scopes |
| Every resource | `etag` removed | Noise; churns on its own | References to `.etag` fail |
| `group` | `aliases` is a set | Order is meaningless | `aliases[0]` fails; use `sort(...)` or `tolist(...)` |
| `group` | `security_group` has no default of `false`; omitted means unmanaged; removal fails at plan time | F9 | Fewer API calls; no stale warnings |
| `group_settings` | No defaults | F1 | Omitted fields are no longer reset |
| `group_settings` | `name` and `description` removed | Duplicates of the group | References fail; use the group's |
| `group_settings` | Enum values must be upper case | Google returns upper case | Lower-case values fail validation instead of diffing forever |
| `org_unit` | A parent change moves the OU | It was ignored | The first plan may show a real move where configuration and Google already disagreed |
| `org_unit` | `block_inheritance` removed | Google ignores it | Remove it from configuration; state drops it |
| `org_unit` import | `/path` or `id:XXXX`; a path without the leading slash no longer works | Unambiguous | Use the absolute path |
| `domain` | `domain_aliases` is a set | Order is meaningless | Index expressions fail |
| `domain_alias` | `parent_domain_name` is Required | The API requires it, and omitting it planned a replacement | Configurations must set it |
| `schema` | Fields matched by name; nothing replaces the schema; a type change is a plan error | F3 | No surprise destroys |
| Data sources | Not found is an error | F11 | Configurations relying on null results fail |
| `privileges` | `items[].etag` removed; `parent_privilege_name` added | | |
| `groups` | `security_group` removed from list items | It was never populated | |

### 7.3 Moving state

**`state replace-provider` works for all six v0.1 resources.** These are the
conditions, all met:

- **Same type names**, because `replace-provider` only rewrites provider
  addresses.
- **Same schema version.** All three predecessors are at schema version 0 for
  every in-scope resource, and so is this provider. With equal versions,
  Terraform and OpenTofu strip stored attributes the new schema lacks (`etag`,
  `group_settings.name` and `description`). The framework then decodes the
  rest, and missing attributes become null.
- **Compatible types.** Lists becoming sets is fine, since both are JSON arrays.
  `numeric_indexing_spec` stays a list block of at most one, because a change
  to a single nested object would be a hard type error. `timeouts` stays a
  block. SDKv2's `""` values stay in state, and the Optional+Computed rule
  keeps them from showing as diffs.
- **Same `id` values.** IDs keep the formats in section 4.1.

Steps:

```shell
# after changing source to cruxstack/googleworkspace in required_providers
tofu init -upgrade
tofu state replace-provider \
  registry.opentofu.org/macadmins/googleworkspace \
  registry.opentofu.org/cruxstack/googleworkspace
tofu plan   # expect no changes except the breaks in 7.2
```

For Terraform, use `registry.terraform.io/...` addresses. The same works from
`SamuZad/googleworkspace` and `hashicorp/googleworkspace`. Their state has no
`security_group`, which then reads as null: unmanaged.

**Expected first-plan differences.**

- An org unit whose configured parent never matched Google now plans a real
  move.
- A group configured `security_group = false` that is actually a security
  group now fails at plan time instead of at apply.
- Resource types not in v0.1 (users, members, Chrome policy, send-as, dynamic
  groups) have no schema here. `replace-provider` would move them too, so a
  configuration that still has them must keep the old provider for those
  types, or wait for the later releases.

**`removed` plus `import` blocks** work on every supported version and suit
partial migrations. Always write `lifecycle { destroy = false }` in the
`removed` block: without it, Terraform destroys the object while OpenTofu only
forgets it.

**`moved` blocks across providers** aren't needed, since the type names match,
and are best avoided. They depend on `MoveResourceState`, which OpenTofu only
handles correctly from 1.11.13 and 1.12.5.

### 7.4 Per-resource migration table (from `macadmins/googleworkspace` 1.5.3)

| Resource | Attribute changes | Import ID (old → new) | State move |
| --- | --- | --- | --- |
| `org_unit` | `etag` and `block_inheritance` removed; parent changes now applied | `id:XXXX` or slashless path → `/path` or `id:XXXX` | `replace-provider` |
| `domain` | `etag` removed; `domain_aliases` list → set | domain name → same | `replace-provider` |
| `domain_alias` | `etag` removed; `parent_domain_name` Required | alias name → same | `replace-provider` |
| `schema` | `etag` and `fields[].etag` removed; schema and field attributes Optional+Computed without defaults; no ForceNew on fields | schema ID or name → same | `replace-provider` |
| `group` | `etag` removed; `aliases` and `non_editable_aliases` list → set; `security_group` without a default | group ID, email or alias → same | `replace-provider` |
| `group_settings` | `name`, `description` and `etag` removed; no defaults; `favorite_replies_on_top` added | email → email, alias or group ID | `replace-provider` |

## 8. Security

### 8.1 Logging

The HTTP client logs, at DEBUG, the method, the URL path, the query with any
`access_token` parameter removed, the status, the duration and the retry
attempt. It never logs headers or bodies. The `Authorization` header is added
inside the logged layer, so it can't appear. `tflog` masking is also set for
the field keys `access_token`, `credentials`, `private_key` and `password`, as
a second line of defence.

### 8.2 Secrets

- **Provider credentials** are sensitive and never written to state; provider
  configuration isn't persisted.
- **No v0.1 resource takes a secret.** Any later secret input will be a
  write-only attribute.
- **Credentials JSON** is parsed in memory. Validation errors never echo it,
  only the key type and the field that failed.

### 8.3 Supply chain

- **Actions** are pinned by commit SHA.
- **Dependencies** are tracked by Dependabot.
- **`govulncheck`** runs in CI on reachable findings, as buildkit does.
- **Releases** are GoReleaser builds with GPG-signed checksums. Tags are
  signed, and every commit is signed.

## 9. Repository, tooling and release

The layout and tooling follow `cruxstack/terraform-provider-buildkit`.

```text
main.go                          provider server, go:generate tfplugindocs
internal/provider/               provider, resources, data sources
internal/provider/types/         email and org-unit-path types, set semantics
internal/workspace/              API client: auth, retry policies, errors, scope table, logging
internal/workspace/fake/         httptest fake of the Directory, Groups Settings and Cloud Identity APIs
internal/acctest/                acceptance helpers, tenant guard, sweepers
examples/                        provider, resource and data source examples, import.sh/import blocks
templates/                       tfplugindocs templates (index with the auth guide)
docs/                            generated docs, plus docs/design.md
.github/workflows/test.yml       build, lint, unit, govulncheck, fake acceptance matrix
.github/workflows/acceptance.yml live acceptance, manual dispatch, protected environment
.github/workflows/release.yml    GoReleaser on v* tags
Makefile .golangci.yml .goreleaser.yml terraform-registry-manifest.json
README.md CONTRIBUTING.md SECURITY.md PUBLISHING.md CHANGELOG.md LICENSE (MPL-2.0)
```

- **Dependencies:** `terraform-plugin-framework` 1.19.x, `terraform-plugin-go`
  0.31.x, `terraform-plugin-testing` 1.16.x, `terraform-plugin-docs` 0.25.x
  (as a Go tool), framework timeouts and validators, and
  `google.golang.org/api` (current, v0.317.0 at the time of writing).
- **Docs:** the docs index carries the auth guide from section 3 and the scope
  table from section 4.9. Every resource page has an "Unmanaged when omitted"
  note and its import forms.
- **CI:**
  - The fake-backed acceptance suite runs on Terraform 1.11 and the latest
    1.x, and on OpenTofu 1.11.14 (the last 1.11 patch; the series is out of
    support since 2026-08-01), 1.12 and 1.13.
  - Both setup actions run with their wrappers off.
  - OpenTofu runs set `TF_ACC_TERRAFORM_PATH`,
    `TF_ACC_PROVIDER_HOST=registry.opentofu.org` and
    `TF_ACC_PROVIDER_NAMESPACE=cruxstack`.
  - Tests that need a Terraform-only feature detect OpenTofu explicitly,
    because `tofu version -json` reports its own number in the Terraform field.
- **Release:**
  - Tagging `v0.1.0` runs GoReleaser: zips per platform, `_SHA256SUMS`, a
    binary `_SHA256SUMS.sig`, and `_manifest.json` with protocol 6.0.
  - The Terraform Registry picks releases up through its webhook.
  - On the OpenTofu registry, the provider is submitted through the "Submit
    new Provider" issue form after the first release. The cruxstack
    namespace already has a namespace-wide signing key there
    (`keys/c/cruxstack/`), so if releases are signed with that key, no key
    submission is needed.

## 10. Test plan

### 10.1 Unit tests

- Normalisation: email and path semantic equality, set equality, path forms
  (`/`, trailing slash, case).
- Import ID parsing and resolution for every resource, including rejected
  forms.
- API ↔ model mapping for every resource and data source, including string
  booleans, absent `multiValued`, and `id:` prefixes.
- Plan modifiers: schema fields matched by name, `aliases` unknown on rename,
  `org_unit_path` unknown on move, `who_can_post_message` unknown when
  `archive_only` changes, the security label transitions.
- Validators: enums, lengths, the cross-field rules in 4.7, mutually exclusive
  provider attributes.
- Auth: mode selection and precedence with every combination of attributes and
  env vars; DWD refusal for non-service-account credentials; scope defaults.
- Error classification: one case per row of section 6, built from recorded
  Google error bodies.
- Retry policy: classes, `Retry-After`, deadline handling, insert
  reconciliation.
- Scope table coverage: every call site has an entry.
- State compatibility: raw state JSON in the shape the predecessors write
  (written from their published schemas) goes through `UpgradeResourceState`
  and `ReadResource` without errors or diffs.

### 10.2 The fake Workspace API

`internal/workspace/fake` is an `httptest` server implementing the methods v0.1
calls on the Directory, Groups Settings and Cloud Identity APIs, plus
`tokeninfo`. It is written from Google's discovery documents and reference
pages. The provider is pointed at it through a test-only constructor option,
never an environment variable, so a release binary can't be redirected.

Besides plain CRUD, it reproduces every quirk in section 2.5, each switchable
per test:

- emails stored lowercase, and the old address added as an alias on a rename;
- schema fields returned in a different order;
- 404 or 401 "Login Required" for N reads after a create;
- Groups Settings 404 for N seconds after a group insert;
- `archiveOnly` rewriting `whoCanPostMessage`;
- a 5xx after committing an insert, to exercise 409 reconciliation;
- 429 and `quotaExceeded` injection;
- scope enforcement from a token-to-scopes table, so the 403 diagnostics are
  tested end to end;
- `SERVICE_DISABLED` injection;
- the irreversible security label and its long-running operation;
- the root OU's path behaviour, and refusal to delete a non-empty OU.

### 10.3 Acceptance tests

Acceptance tests use `terraform-plugin-testing` with `ProtoV6ProviderFactories`
and run the real Terraform or OpenTofu binary. The same tests run in two modes:

- **Fake mode** (`TF_ACC=1`, the default when no tenant is configured) runs in
  CI on every pull request across the matrix in section 9.
- **Live mode** (`TF_ACC=1` plus `GOOGLEWORKSPACE_ACC_CUSTOMER_ID`,
  `GOOGLEWORKSPACE_ACC_DOMAIN` and credentials) runs against a dedicated test
  tenant from a manually dispatched workflow, with secrets in a protected
  environment.

Live mode refuses to start unless all of these hold:

- `customers.get(my_customer)` returns the configured customer ID;
- `GOOGLEWORKSPACE_ACC_ALLOW_TENANT` equals that same ID;
- the customer has an org unit named `/tf-acc-guard`, created once by hand in
  the test tenant.

Every object the tests create is named `tf-acc-<random>`. A sweeper deletes
`tf-acc-` objects older than an hour, and nothing else. Domain and domain alias
tests need a test domain and run only with `GOOGLEWORKSPACE_ACC_DOMAIN_TESTS=1`.
Live mode must never run against a production tenant.

### 10.4 Per-resource matrix

Every resource has these steps in fake and live mode:

| Step | Check |
| --- | --- |
| Create | `ConfigStateChecks` on every attribute, including computed ones |
| No-op re-plan | `plancheck.ExpectEmptyPlan()` after apply and refresh |
| Update | Each mutable attribute changed in turn; `ExpectResourceAction(..., Update)`; no replacement |
| Unmanaged when omitted | Remove an optional attribute from configuration; the plan is empty and Google keeps the value |
| Import | Every import ID form, through `ImportStateKind: ImportBlockWithID` (no-op import) and the CLI form with `ImportStateVerify` |
| Drift | Change the object directly through the API in `PreConfig`; the plan shows an update back to configuration. Delete it directly; the plan shows a create |
| Destroy | `CheckDestroy` confirms 404 |

Plus resource-specific cases:

- **org unit:** move, rename, a child and its new parent in one apply, refusal
  to delete a non-empty OU;
- **schema:** field reorder (no diff), a field added in the middle, a forbidden
  type change (plan error), multi-valued to single (plan error);
- **group:** rename with and without managed aliases, mixed-case email,
  aliases beyond 30 (plan error), the four security label transitions, import
  of an existing security group;
- **group settings:** adoption that leaves unconfigured settings alone,
  `archive_only` interplay, settings right after group create, group rename,
  group deleted out of band;
- **auth:** each mode against the fake, the missing-scope plan check, expired
  token messaging.

### 10.5 Live checks before release

Google leaves these undocumented, and the design depends on them. They are
checked on the test tenant, and each result is written into the docs:

- `orgunits.get` with `id:XXXX` vs `XXXX`;
- trailing slashes and case in paths;
- the error for a non-empty OU;
- `+`, `&`, `?` and `#` in OU names;
- Directory `If-Match` (412 or ignored);
- whether an API rename adds the old address to `aliases`;
- the Groups Settings 404 window after insert;
- `default_sender` vs `defaultSender`;
- `ALL_OWNERS_CAN_VIEW` and `ALL_OWNERS_CAN_LEAVE` acceptance;
- `ANYONE_CAN_*` values in a private organisation;
- actual settings on a new API-created group;
- schema field order and name case;
- mutability of `indexed`, `display_name` and `numeric_indexing_spec`;
- removing a field that holds data;
- the domain delete error while in use;
- whether Cloud Identity's group ID equals the Directory ID (if so, the
  lookup call can be skipped);
- the consumer project named in `SERVICE_DISABLED` for a token from a custom
  OAuth client;
- each Admin privilege name in section 4.9.

### 10.6 What isn't tested against a real tenant

No test tenant is available for v0.1 (section 11). Everything in 10.5 rests on
documentation and the existing providers' bug reports, and the fake encodes
those assumptions. The release notes say so, and which checks have run live
once a tenant exists.

## 11. Review decisions

Decided in review on 2026-12-01:

1. **No test tenant is available.** v0.1 is tested against the fake (section
   10.2) on Terraform and OpenTofu. The live acceptance suite is complete and
   ready to run, but hasn't run; section 10.5 stays open.
2. **The read-only Cloud Identity scope is enough for v0.1.** The docs say
   that making a new security group needs `cloud-identity.groups`.
3. **Default `oauth_scopes` is the five resource scopes**, and it doesn't grow
   within a major version.
4. **Creating an org unit waits for a parent created in the same apply**, up
   to the create timeout, and the error names the missing parent.
5. **No deprecated resources, attributes or settings.** The provider starts
   fresh: `block_inheritance` and `service_account` are not part of the
   schema.
6. **Resource identity is deferred** until an OpenTofu release with the fix for
   opentofu#4666 is out.

## 12. References

Existing providers: [HashiCorp][hc], [SamuZad][sz], [macadmins][ma]. Code
links point at the `v1.5.3` tag of macadmins; issue and PR numbers are from
the HashiCorp and SamuZad trackers (macadmins has issues disabled).

[hc]: https://github.com/hashicorp/terraform-provider-googleworkspace
[sz]: https://github.com/SamuZad/terraform-provider-googleworkspace
[ma]: https://github.com/macadmins/terraform-provider-googleworkspace
[hc213]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/213
[hc228]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/228
[hc263]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/263
[hc264]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/264
[hc286]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/286
[hc307]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/307
[hc331]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/331
[hc360]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/360
[hc366]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/366
[hc387]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/387
[hc405]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/405
[hc424]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/424
[hc431]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/431
[hc465]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/465
[hc471]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/471
[hc474]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/474
[hc475]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/475
[hc479]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/479
[hc488]: https://github.com/hashicorp/terraform-provider-googleworkspace/pull/488
[hc503]: https://github.com/hashicorp/terraform-provider-googleworkspace/issues/503
[sz5]: https://github.com/SamuZad/terraform-provider-googleworkspace/pull/5
[sz11]: https://github.com/SamuZad/terraform-provider-googleworkspace/pull/11
[sz30]: https://github.com/SamuZad/terraform-provider-googleworkspace/pull/30
[sz32]: https://github.com/SamuZad/terraform-provider-googleworkspace/pull/32
[sz35]: https://github.com/SamuZad/terraform-provider-googleworkspace/pull/35
[sz40]: https://github.com/SamuZad/terraform-provider-googleworkspace/issues/40
[sz-notes]: https://github.com/SamuZad/terraform-provider-googleworkspace/issues/44
[ma14]: https://github.com/macadmins/terraform-provider-googleworkspace/pull/14
[ma-auth]: https://github.com/macadmins/terraform-provider-googleworkspace/blob/v1.5.3/internal/provider/provider_config.go#L37-L119
[ma-retry]: https://github.com/macadmins/terraform-provider-googleworkspace/blob/v1.5.3/internal/provider/retry_predicates.go#L19-L113
[ma-logging]: https://github.com/macadmins/terraform-provider-googleworkspace/blob/v1.5.3/internal/provider/logging_transport.go#L14-L157
[ma-ds-helper]: https://github.com/macadmins/terraform-provider-googleworkspace/blob/v1.5.3/internal/provider/datasource_helpers.go#L13-L81
[ma-group-import]: https://github.com/macadmins/terraform-provider-googleworkspace/blob/v1.5.3/internal/provider/resource_group_test.go#L45-L53
[ma-group-read]: https://github.com/macadmins/terraform-provider-googleworkspace/blob/v1.5.3/internal/provider/resource_group.go#L222-L273
[ma-group-update]: https://github.com/macadmins/terraform-provider-googleworkspace/blob/v1.5.3/internal/provider/resource_group.go#L349-L357
[ma-label-remove]: https://github.com/macadmins/terraform-provider-googleworkspace/blob/v1.5.3/internal/provider/resource_group.go#L391-L404
[ma-gs-schema]: https://github.com/macadmins/terraform-provider-googleworkspace/blob/v1.5.3/internal/provider/resource_group_settings.go#L38-L351
[ma-gs-create]: https://github.com/macadmins/terraform-provider-googleworkspace/blob/v1.5.3/internal/provider/resource_group_settings.go#L355-L450
[ma-ou-update]: https://github.com/macadmins/terraform-provider-googleworkspace/blob/v1.5.3/internal/provider/resource_org_unit.go#L211-L292
[ma-ou-docs]: https://github.com/macadmins/terraform-provider-googleworkspace/blob/v1.5.3/docs/resources/org_unit.md
[ma-chrome]: https://github.com/macadmins/terraform-provider-googleworkspace/blob/v1.5.3/internal/provider/resource_chrome_policy.go#L365-L435
[otf4666]: https://github.com/opentofu/opentofu/issues/4666

Google:

- Directory API: [discovery][d-dir], [org units guide][ou-guide], [org units
  reference][ref-ou], [schemas guide][schema-guide], [groups
  reference][ref-groups], [group search][dir-search-groups],
  [limits][dir-limits], [performance][dir-perf]
- Groups Settings: [reference][gs-ref], [discovery][d-gs]
- Cloud Identity: [discovery][d-ci], [security groups][ci-security],
  [setup][ci-setup]
- Auth and quota: [quota project][quota-project], [ADC
  troubleshooting][adc-troubleshoot]
- Chrome Policy: [quotas][cp-quotas]
- Help center: [group aliases][kb-group-alias]

[d-dir]: https://admin.googleapis.com/$discovery/rest?version=directory_v1
[d-gs]: https://www.googleapis.com/discovery/v1/apis/groupssettings/v1/rest
[d-ci]: https://cloudidentity.googleapis.com/$discovery/rest?version=v1
[ou-guide]: https://developers.google.com/workspace/admin/directory/v1/guides/manage-org-units
[ref-ou]: https://developers.google.com/workspace/admin/directory/reference/rest/v1/orgunits
[schema-guide]: https://developers.google.com/workspace/admin/directory/v1/guides/manage-schemas
[ref-groups]: https://developers.google.com/workspace/admin/directory/reference/rest/v1/groups
[dir-search-groups]: https://developers.google.com/workspace/admin/directory/v1/guides/search-groups
[dir-limits]: https://developers.google.com/workspace/admin/directory/v1/limits
[dir-perf]: https://developers.google.com/workspace/admin/directory/v1/guides/performance
[gs-ref]: https://developers.google.com/workspace/admin/groups-settings/v1/reference/groups
[ci-security]: https://cloud.google.com/identity/docs/how-to/update-group-to-security-group
[ci-setup]: https://cloud.google.com/identity/docs/how-to/setup
[quota-project]: https://cloud.google.com/docs/quotas/quota-project
[adc-troubleshoot]: https://cloud.google.com/docs/authentication/troubleshoot-adc
[cp-quotas]: https://developers.google.com/chrome/policy/guides/api-quotas
[kb-group-alias]: https://knowledge.workspace.google.com/admin/groups/give-a-group-an-additional-alias-address
