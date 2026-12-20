// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	admin "google.golang.org/api/admin/directory/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

var (
	_ resource.ResourceWithConfigure   = &domainAliasResource{}
	_ resource.ResourceWithImportState = &domainAliasResource{}
	_ resource.ResourceWithModifyPlan  = &domainAliasResource{}
)

// NewDomainAliasResource returns the googleworkspace_domain_alias resource.
func NewDomainAliasResource() resource.Resource { return &domainAliasResource{} }

type domainAliasResource struct {
	client *workspace.Client
}

type domainAliasModel struct {
	ID               types.String   `tfsdk:"id"`
	DomainAliasName  types.String   `tfsdk:"domain_alias_name"`
	ParentDomainName types.String   `tfsdk:"parent_domain_name"`
	Verified         types.Bool     `tfsdk:"verified"`
	CreationTime     types.Int64    `tfsdk:"creation_time"`
	Timeouts         timeouts.Value `tfsdk:"timeouts"`
}

func (r *domainAliasResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_domain_alias"
}

func (r *domainAliasResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{
		stringplanmodifier.RequiresReplaceIf(caseInsensitiveChange, "Changing this replaces the domain alias.", "Changing this replaces the domain alias."),
	}
	domain := []validator.String{stringvalidator.RegexMatches(domainRE, "must be a domain name")}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A domain alias: another name for a domain, which gives every user an address in it. Google " +
			"has no update method, so any change replaces the alias. A new alias needs DNS verification in the Admin console.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The alias name.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"domain_alias_name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The alias, such as `example.net`.",
				Validators:          domain,
				PlanModifiers:       replace,
			},
			"parent_domain_name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The domain the alias belongs to.",
				Validators:          domain,
				PlanModifiers:       replace,
			},
			"verified": schema.BoolAttribute{
				Computed:            true,
				MarkdownDescription: "Whether Google has verified ownership of the alias.",
			},
			"creation_time": schema.Int64Attribute{
				Computed:            true,
				MarkdownDescription: "When the alias was added, in milliseconds since the Unix epoch.",
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Read: true, Delete: true}),
		},
	}
}

func (r *domainAliasResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *domainAliasResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	switch {
	case req.Plan.Raw.IsNull():
		checkScopes(ctx, &resp.Diagnostics, r.client, "googleworkspace_domain_alias", workspace.OpDomainAliasDelete)
	case req.State.Raw.IsNull():
		checkScopes(ctx, &resp.Diagnostics, r.client, "googleworkspace_domain_alias", workspace.OpDomainAliasInsert)
	}
}

func (r *domainAliasResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var plan domainAliasModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Create(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	name := plan.DomainAliasName.ValueString()
	label := fmt.Sprintf("domain alias %q", name)
	body := &admin.DomainAlias{DomainAliasName: name, ParentDomainName: plan.ParentDomainName.ValueString()}

	err := c.Call(ctx, workspace.OpDomainAliasInsert, workspace.Insert, func(ctx context.Context) error {
		_, err := c.Directory.DomainAliases.Insert(c.CustomerID, body).Context(ctx).Do()
		return err
	})
	var we *workspace.Error
	if errors.As(err, &we) && we.Ambiguous {
		if a, gerr := getDomainAlias(ctx, c, name); gerr == nil && strings.EqualFold(a.ParentDomainName, body.ParentDomainName) {
			err = nil
		}
	}
	if err != nil {
		if workspace.IsConflict(err) {
			resp.Diagnostics.AddError("Adding "+label+" failed: it already exists",
				importHint("googleworkspace_domain_alias", strings.ToLower(name))+"\n\n"+explain(ctx, c, err))
			return
		}
		addAPIError(ctx, &resp.Diagnostics, c, "Adding "+label+" failed", err)
		return
	}

	final := &admin.DomainAlias{DomainAliasName: name, ParentDomainName: body.ParentDomainName}
	err = c.Poll(ctx, func(ctx context.Context) (bool, error) {
		a, err := getDomainAlias(ctx, c, name)
		if err != nil {
			return false, err
		}
		final = a
		return true, nil
	}, workspace.WriteLag())
	if errors.Is(err, workspace.ErrNotConverged) {
		notConvergedWarning(&resp.Diagnostics, label)
	} else if err != nil {
		addAPIError(ctx, &resp.Diagnostics, c, "Reading "+label+" after adding it failed", err)
		return
	}
	plan.fromAPI(final)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *domainAliasResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state domainAliasModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Read(ctx, defaultReadTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	name := state.ID.ValueString()
	var a *admin.DomainAlias
	gone, err := confirmGone(ctx, r.client, func(ctx context.Context) error {
		var err error
		a, err = getDomainAlias(ctx, r.client, name)
		return err
	})
	if gone {
		removedWarning(&resp.Diagnostics, fmt.Sprintf("Domain alias %q", name))
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, fmt.Sprintf("Reading domain alias %q failed", name), err)
		return
	}
	state.fromAPI(a)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update only records case changes and timeouts; real changes replace.
func (r *domainAliasResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state domainAliasModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state.DomainAliasName = plan.DomainAliasName
	state.ParentDomainName = plan.ParentDomainName
	state.Timeouts = plan.Timeouts
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *domainAliasResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state domainAliasModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Delete(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	name := state.ID.ValueString()

	err := c.Call(ctx, workspace.OpDomainAliasDelete, workspace.Idempotent, func(ctx context.Context) error {
		return c.Directory.DomainAliases.Delete(c.CustomerID, name).Context(ctx).Do()
	})
	if err != nil && !workspace.IsNotFound(err) {
		addAPIError(ctx, &resp.Diagnostics, c, fmt.Sprintf("Removing domain alias %q failed", name), err)
		return
	}
	waitGone(ctx, c, func(ctx context.Context) error { _, err := getDomainAlias(ctx, c, name); return err })
}

func (r *domainAliasResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	name := strings.ToLower(strings.TrimSpace(req.ID))
	if !domainRE.MatchString(name) {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("%q isn't a domain name. Import a domain alias by its name, such as \"example.net\".", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), name)...)
}

func getDomainAlias(ctx context.Context, c *workspace.Client, name string) (*admin.DomainAlias, error) {
	var a *admin.DomainAlias
	err := c.Call(ctx, workspace.OpDomainAliasGet, workspace.Idempotent, func(ctx context.Context) error {
		r, err := c.Directory.DomainAliases.Get(c.CustomerID, name).Context(ctx).Do()
		a = r
		return err
	})
	return a, err
}

func (m *domainAliasModel) fromAPI(a *admin.DomainAlias) {
	name := strings.ToLower(a.DomainAliasName)
	m.ID = types.StringValue(name)
	m.DomainAliasName = keepCase(m.DomainAliasName, name)
	m.ParentDomainName = keepCase(m.ParentDomainName, strings.ToLower(a.ParentDomainName))
	m.Verified = types.BoolValue(a.Verified)
	m.CreationTime = types.Int64Value(a.CreationTime)
}

// keepCase keeps the configured spelling when it matches Google's value
// apart from case.
func keepCase(current types.String, fromAPI string) types.String {
	if !current.IsNull() && !current.IsUnknown() && strings.EqualFold(current.ValueString(), fromAPI) {
		return current
	}
	return types.StringValue(fromAPI)
}
