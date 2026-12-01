---
page_title: "googleworkspace Provider"
description: |-
  Manage Google Workspace org units, domains, custom schemas, groups and group settings.
---

# googleworkspace Provider

Manages the Google Workspace directory: organizational units, secondary domains, domain aliases, custom user schemas,
groups and their Groups Settings records. Data sources read the customer, org units, groups, domains and the admin-role
setup for audits.

Works with Terraform and OpenTofu 1.11 and later.

Two rules hold for every resource:

- **An optional attribute left out of the configuration is left as Google has it.** Nothing is reset to a provider
  default. To clear a string, set it to `""`.
- **Problems that can be found at plan time are reported at plan time**, including a token that lacks a scope the plan
  needs.

## Example Usage

```terraform
# A Workspace admin's own short-lived access token, minted outside Terraform.
# Leave access_token out to read GOOGLE_OAUTH_ACCESS_TOKEN instead.
provider "googleworkspace" {
  access_token = var.admin_access_token
}

variable "admin_access_token" {
  type      = string
  sensitive = true
}
```

## Authentication

The provider uses exactly one credential, chosen in this order:

1. `access_token`, or `GOOGLE_OAUTH_ACCESS_TOKEN`: an OAuth access token used as is.
2. `credentials`, or `GOOGLEWORKSPACE_CREDENTIALS`: a credentials JSON file or its contents.
3. Application Default Credentials (`GOOGLE_APPLICATION_CREDENTIALS`, the gcloud ADC file, or the metadata server).

Setting both `access_token` and `credentials` is an error. `impersonate_service_account` and
`impersonated_user_email` then build on that credential.

| Mode | Configure | Acts as | Notes |
| --- | --- | --- | --- |
| Admin access token | `access_token` | The admin who minted the token | Needs nothing else: no service account, no domain-wide delegation. The token is never refreshed, so a run must finish within its lifetime (one hour). |
| Application Default Credentials, user | `gcloud auth application-default login --scopes=...` | That user | The scopes are the ones granted at login; `oauth_scopes` has no effect. Tokens from gcloud's own OAuth client usually need `quota_project`. |
| Service account with an admin role | `credentials`, ADC or `impersonate_service_account` | The service account | Assign the service account an admin role in the Admin console (any role except Super Admin). |
| Domain-wide delegation | A service account identity plus `impersonated_user_email` | The named user | Grant every scope in `oauth_scopes` to the service account's client ID in the Admin console, or the token exchange fails. With `impersonate_service_account`, no key is needed. |

`impersonated_user_email` needs a service account identity. With any other credential, configuration fails rather than
silently running without delegation.

### Admin access token

The primary mode is a Workspace admin's own short-lived token, minted outside Terraform with an OAuth client of your
own (Google's device flow can't request Admin SDK scopes, so use the authorization code flow). The token's scopes and
the admin's role together decide what the provider can do, and every change appears in the Admin audit log under that
admin.

Calls made with a user token are billed to the project of the OAuth client that minted it. Enable the Admin SDK API,
the Groups Settings API and, for security labels, the Cloud Identity API in that project.

### Scopes and privileges

| Object | Read scope | Write scope | Admin console privilege |
| --- | --- | --- | --- |
| Org units | `admin.directory.orgunit.readonly` | `admin.directory.orgunit` | Organizational Units |
| Domains and domain aliases | `admin.directory.domain.readonly` | `admin.directory.domain` | Domain Settings |
| Custom schemas | `admin.directory.userschema.readonly` | `admin.directory.userschema` | Users: Manage user custom attributes |
| Groups | `admin.directory.group.readonly` | `admin.directory.group` | Groups |
| Group security label | `cloud-identity.groups.readonly` | `cloud-identity.groups` | Super Admin or Groups Admin to add the label |
| Group settings | `apps.groups.settings` | `apps.groups.settings` | Groups |
| Customer | `admin.directory.customer.readonly` | | Any admin role |
| Privileges, roles and role assignments | `admin.directory.rolemanagement.readonly` | | Admin roles: Read |

All scopes are under `https://www.googleapis.com/auth/`. For tokens the provider mints, `oauth_scopes` defaults to the
five write scopes for org units, domains, schemas, groups and group settings, and the default never grows within a
major version. Add the scopes a data source or the security label needs explicitly.

When a call fails, the error names the missing scope, the API that isn't enabled and its project, or the Admin console
privilege the caller lacks.

## Consistency

The Directory API is eventually consistent: a new object can be invisible for a short time, and a renamed group's old
address becomes an alias. The provider waits until reads reflect each write, within the resource's `timeouts`. If a
write succeeds but reads haven't caught up by then, it saves what it wrote and warns instead of failing, and the next
refresh corrects any difference.

<!-- schema generated by tfplugindocs -->
## Schema

### Optional

- `access_token` (String, Sensitive) An OAuth 2.0 access token, used as is and never refreshed. Typically a Workspace admin's own short-lived token. Read from `GOOGLE_OAUTH_ACCESS_TOKEN` when unset. Conflicts with `credentials`.
- `credentials` (String, Sensitive) Path to, or contents of, a Google credentials JSON file: a service account key, `authorized_user`, `external_account` or `impersonated_service_account`. Read from `GOOGLEWORKSPACE_CREDENTIALS` when unset. Without this or `access_token`, Application Default Credentials are used.
- `customer_id` (String) The Workspace customer ID. Defaults to `my_customer`, the caller's own customer. Read from `GOOGLEWORKSPACE_CUSTOMER_ID` when unset.
- `impersonate_service_account` (String) Email of a service account to impersonate through the IAM Credentials API, starting from the base credential. Read from `GOOGLEWORKSPACE_IMPERSONATE_SERVICE_ACCOUNT` when unset.
- `impersonate_service_account_delegates` (List of String) Delegation chain for `impersonate_service_account`.
- `impersonated_user_email` (String) The Workspace user to act as through domain-wide delegation. Needs a service account identity: `impersonate_service_account`, or a service account key. Read from `GOOGLEWORKSPACE_IMPERSONATED_USER_EMAIL` when unset.
- `oauth_scopes` (List of String) Scopes requested for tokens the provider mints (service accounts, impersonation and domain-wide delegation). Ignored for `access_token` and user credentials, whose scopes are fixed when they're minted. Defaults to the scopes the resources need.
- `quota_project` (String) Google Cloud project to bill and check quota against, sent as `X-Goog-User-Project`. Only needed for user credentials minted by another OAuth client, such as gcloud's. Read from `GOOGLE_CLOUD_QUOTA_PROJECT` when unset.
