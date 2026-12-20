// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

// Package provider implements the googleworkspace Terraform provider.
package provider

import (
	"context"
	"fmt"
	"os"

	"github.com/hashicorp/terraform-plugin-framework-validators/providervalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

// Environment variables read when the matching attribute isn't set.
const (
	EnvAccessToken               = "GOOGLE_OAUTH_ACCESS_TOKEN"
	EnvCredentials               = "GOOGLEWORKSPACE_CREDENTIALS"
	EnvImpersonateServiceAccount = "GOOGLEWORKSPACE_IMPERSONATE_SERVICE_ACCOUNT"
	EnvImpersonatedUserEmail     = "GOOGLEWORKSPACE_IMPERSONATED_USER_EMAIL"
	EnvCustomerID                = "GOOGLEWORKSPACE_CUSTOMER_ID"
	EnvQuotaProject              = "GOOGLE_CLOUD_QUOTA_PROJECT"
)

var (
	_ provider.Provider                     = &Provider{}
	_ provider.ProviderWithConfigValidators = &Provider{}
)

// Provider is the googleworkspace provider.
type Provider struct {
	version    string
	clientOpts []workspace.Option
}

// New returns a constructor for the provider. Options are for tests.
func New(version string, opts ...workspace.Option) func() provider.Provider {
	return func() provider.Provider {
		return &Provider{version: version, clientOpts: opts}
	}
}

type providerModel struct {
	AccessToken                        types.String `tfsdk:"access_token"`
	Credentials                        types.String `tfsdk:"credentials"`
	ImpersonateServiceAccount          types.String `tfsdk:"impersonate_service_account"`
	ImpersonateServiceAccountDelegates types.List   `tfsdk:"impersonate_service_account_delegates"`
	ImpersonatedUserEmail              types.String `tfsdk:"impersonated_user_email"`
	OAuthScopes                        types.List   `tfsdk:"oauth_scopes"`
	CustomerID                         types.String `tfsdk:"customer_id"`
	QuotaProject                       types.String `tfsdk:"quota_project"`
}

func (p *Provider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "googleworkspace"
	resp.Version = p.version
}

func (p *Provider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	nonEmpty := []validator.String{stringvalidator.LengthAtLeast(1)}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage Google Workspace org units, domains, custom schemas, groups and group settings, " +
			"and read the admin-role setup. See the provider documentation for the authentication modes.",
		Attributes: map[string]schema.Attribute{
			"access_token": schema.StringAttribute{
				Optional:  true,
				Sensitive: true,
				MarkdownDescription: "An OAuth 2.0 access token, used as is and never refreshed. Typically a Workspace admin's own " +
					"short-lived token. Read from `" + EnvAccessToken + "` when unset. Conflicts with `credentials`.",
				Validators: nonEmpty,
			},
			"credentials": schema.StringAttribute{
				Optional:  true,
				Sensitive: true,
				MarkdownDescription: "Path to, or contents of, a Google credentials JSON file: a service account key, " +
					"`authorized_user`, `external_account` or `impersonated_service_account`. Read from `" + EnvCredentials +
					"` when unset. Without this or `access_token`, Application Default Credentials are used.",
				Validators: nonEmpty,
			},
			"impersonate_service_account": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Email of a service account to impersonate through the IAM Credentials API, starting from " +
					"the base credential. Read from `" + EnvImpersonateServiceAccount + "` when unset.",
				Validators: nonEmpty,
			},
			"impersonate_service_account_delegates": schema.ListAttribute{
				Optional:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Delegation chain for `impersonate_service_account`.",
			},
			"impersonated_user_email": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "The Workspace user to act as through domain-wide delegation. Needs a service account " +
					"identity: `impersonate_service_account`, or a service account key. Read from `" + EnvImpersonatedUserEmail +
					"` when unset.",
				Validators: nonEmpty,
			},
			"oauth_scopes": schema.ListAttribute{
				Optional:    true,
				ElementType: types.StringType,
				MarkdownDescription: "Scopes requested for tokens the provider mints (service accounts, impersonation and " +
					"domain-wide delegation). Ignored for `access_token` and user credentials, whose scopes are fixed when " +
					"they're minted. Defaults to the scopes the resources need.",
			},
			"customer_id": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "The Workspace customer ID. Defaults to `my_customer`, the caller's own customer. Read from `" +
					EnvCustomerID + "` when unset.",
				Validators: nonEmpty,
			},
			"quota_project": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Google Cloud project to bill and check quota against, sent as `X-Goog-User-Project`. Only " +
					"needed for user credentials minted by another OAuth client, such as gcloud's. Read from `" + EnvQuotaProject +
					"` when unset.",
				Validators: nonEmpty,
			},
		},
	}
}

func (p *Provider) ConfigValidators(context.Context) []provider.ConfigValidator {
	return []provider.ConfigValidator{
		providervalidator.Conflicting(path.MatchRoot("access_token"), path.MatchRoot("credentials")),
	}
}

func (p *Provider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var m providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	for name, v := range map[string]interface{ IsUnknown() bool }{
		"access_token": m.AccessToken, "credentials": m.Credentials, "impersonate_service_account": m.ImpersonateServiceAccount,
		"impersonate_service_account_delegates": m.ImpersonateServiceAccountDelegates, "impersonated_user_email": m.ImpersonatedUserEmail,
		"oauth_scopes": m.OAuthScopes, "customer_id": m.CustomerID, "quota_project": m.QuotaProject,
	} {
		if v.IsUnknown() {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Unknown provider configuration",
				fmt.Sprintf("%s isn't known until apply, so the provider can't connect to Google during plan. Pass a value "+
					"that is known at plan time, such as a variable or a data source result.", name))
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}

	cfg := workspace.Config{UserAgent: fmt.Sprintf("terraform-provider-googleworkspace/%s (%s)", p.version, req.TerraformVersion)}
	cfg.AccessToken, cfg.AccessTokenFrom = fromConfigOrEnv(m.AccessToken, "access_token", EnvAccessToken)
	cfg.Credentials, cfg.CredentialsFrom = fromConfigOrEnv(m.Credentials, "credentials", EnvCredentials)
	cfg.ImpersonateServiceAccount, _ = fromConfigOrEnv(m.ImpersonateServiceAccount, "", EnvImpersonateServiceAccount)
	cfg.ImpersonatedUserEmail, _ = fromConfigOrEnv(m.ImpersonatedUserEmail, "", EnvImpersonatedUserEmail)
	cfg.CustomerID, _ = fromConfigOrEnv(m.CustomerID, "", EnvCustomerID)
	cfg.QuotaProject, _ = fromConfigOrEnv(m.QuotaProject, "", EnvQuotaProject)
	resp.Diagnostics.Append(m.ImpersonateServiceAccountDelegates.ElementsAs(ctx, &cfg.Delegates, false)...)
	resp.Diagnostics.Append(m.OAuthScopes.ElementsAs(ctx, &cfg.Scopes, false)...)
	if resp.Diagnostics.HasError() {
		return
	}

	client, err := workspace.New(ctx, cfg, p.clientOpts...)
	if err != nil {
		resp.Diagnostics.AddError("Invalid googleworkspace provider credentials", err.Error())
		return
	}
	for _, w := range client.Warnings {
		resp.Diagnostics.AddWarning("googleworkspace provider configuration", w)
	}
	resp.ResourceData = client
	resp.DataSourceData = client
}

// fromConfigOrEnv returns the configured value, or the environment variable
// when unset, and where the value came from.
func fromConfigOrEnv(v types.String, attr, env string) (string, string) {
	if !v.IsNull() && v.ValueString() != "" {
		return v.ValueString(), "the " + attr + " attribute"
	}
	if e := os.Getenv(env); e != "" {
		return e, env
	}
	return "", ""
}

func (p *Provider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewOrgUnitResource,
		NewDomainResource,
		NewDomainAliasResource,
		NewSchemaResource,
		NewGroupResource,
		NewGroupSettingsResource,
		NewGroupMemberResource,
		NewGroupMembersResource,
		NewRoleResource,
		NewRoleAssignmentResource,
		NewChromePolicyResource,
		NewChromeGroupPolicyResource,
		NewChromePolicyFileResource,
		NewChromePriorityOrderingResource,
	}
}

func (p *Provider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewCustomerDataSource,
		NewOrgUnitDataSource,
		NewOrgUnitsDataSource,
		NewGroupDataSource,
		NewGroupsDataSource,
		NewDomainDataSource,
		NewPrivilegesDataSource,
		NewRolesDataSource,
		NewRoleAssignmentsDataSource,
	}
}
