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
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	admin "google.golang.org/api/admin/directory/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

var (
	_ resource.ResourceWithConfigure   = &domainResource{}
	_ resource.ResourceWithImportState = &domainResource{}
	_ resource.ResourceWithModifyPlan  = &domainResource{}
)

// NewDomainResource returns the googleworkspace_domain resource.
func NewDomainResource() resource.Resource { return &domainResource{} }

type domainResource struct {
	client *workspace.Client
}

type domainModel struct {
	ID            types.String   `tfsdk:"id"`
	DomainName    types.String   `tfsdk:"domain_name"`
	Verified      types.Bool     `tfsdk:"verified"`
	IsPrimary     types.Bool     `tfsdk:"is_primary"`
	CreationTime  types.Int64    `tfsdk:"creation_time"`
	DomainAliases types.Set      `tfsdk:"domain_aliases"`
	Timeouts      timeouts.Value `tfsdk:"timeouts"`
}

func (r *domainResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_domain"
}

func (r *domainResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A secondary domain. Google has no update method, so changing `domain_name` replaces it. " +
			"A new domain needs DNS verification in the Admin console before it's usable. Google refuses to remove a domain " +
			"that users, groups or aliases still use; consider `prevent_destroy`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The domain name.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"domain_name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The domain name, such as `example.com`.",
				Validators:          []validator.String{stringvalidator.RegexMatches(domainRE, "must be a domain name")},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIf(caseInsensitiveChange, "Changing the domain name replaces the domain.", "Changing the domain name replaces the domain."),
				},
			},
			"verified": schema.BoolAttribute{
				Computed:            true,
				MarkdownDescription: "Whether Google has verified ownership of the domain.",
			},
			"is_primary": schema.BoolAttribute{
				Computed:            true,
				MarkdownDescription: "Whether this is the customer's primary domain.",
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"creation_time": schema.Int64Attribute{
				Computed:            true,
				MarkdownDescription: "When the domain was added, in milliseconds since the Unix epoch.",
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"domain_aliases": schema.SetAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Names of the domain's aliases.",
				PlanModifiers:       []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
			},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Read: true, Delete: true}),
		},
	}
}

func (r *domainResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *domainResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		var state domainModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if state.IsPrimary.ValueBool() {
			resp.Diagnostics.AddError("The primary domain can't be removed",
				fmt.Sprintf("%s is the customer's primary domain, and Google never removes it. Remove it from the state "+
					"with a removed block, or keep it in the configuration.", state.DomainName.ValueString()))
			return
		}
		checkScopes(ctx, &resp.Diagnostics, r.client, "googleworkspace_domain", workspace.OpDomainDelete)
		return
	}
	if req.State.Raw.IsNull() {
		checkScopes(ctx, &resp.Diagnostics, r.client, "googleworkspace_domain", workspace.OpDomainInsert)
	}
}

func (r *domainResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var plan domainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Create(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	name := plan.DomainName.ValueString()
	label := fmt.Sprintf("domain %q", name)

	err := c.Call(ctx, workspace.OpDomainInsert, workspace.Insert, func(ctx context.Context) error {
		_, err := c.Directory.Domains.Insert(c.CustomerID, &admin.Domains{DomainName: name}).Context(ctx).Do()
		return err
	})
	var we *workspace.Error
	if errors.As(err, &we) && we.Ambiguous {
		if _, gerr := getDomain(ctx, c, name); gerr == nil {
			err = nil
		}
	}
	if err != nil {
		if workspace.IsConflict(err) {
			resp.Diagnostics.AddError("Adding "+label+" failed: it already exists",
				importHint("googleworkspace_domain", strings.ToLower(name))+"\n\n"+explain(ctx, c, err))
			return
		}
		addAPIError(ctx, &resp.Diagnostics, c, "Adding "+label+" failed", err)
		return
	}

	var final *admin.Domains
	err = c.Poll(ctx, func(ctx context.Context) (bool, error) {
		dom, err := getDomain(ctx, c, name)
		final = dom
		return err == nil, err
	}, workspace.WriteLag())
	if errors.Is(err, workspace.ErrNotConverged) {
		notConvergedWarning(&resp.Diagnostics, label)
		final = &admin.Domains{DomainName: strings.ToLower(name)}
	} else if err != nil {
		addAPIError(ctx, &resp.Diagnostics, c, "Reading "+label+" after adding it failed", err)
		return
	}
	resp.Diagnostics.Append(plan.fromAPI(ctx, final)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *domainResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state domainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Read(ctx, defaultReadTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	name := state.ID.ValueString()
	var dom *admin.Domains
	gone, err := confirmGone(ctx, r.client, func(ctx context.Context) error {
		var err error
		dom, err = getDomain(ctx, r.client, name)
		return err
	})
	if gone {
		removedWarning(&resp.Diagnostics, fmt.Sprintf("Domain %q", name))
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, fmt.Sprintf("Reading domain %q failed", name), err)
		return
	}
	resp.Diagnostics.Append(state.fromAPI(ctx, dom)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update only records changes Google doesn't see: the case of domain_name
// and timeouts. Any real change plans a replacement.
func (r *domainResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state domainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state.DomainName = plan.DomainName
	state.Timeouts = plan.Timeouts
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *domainResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state domainModel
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

	err := c.Call(ctx, workspace.OpDomainDelete, workspace.Idempotent, func(ctx context.Context) error {
		return c.Directory.Domains.Delete(c.CustomerID, name).Context(ctx).Do()
	})
	if err != nil && !workspace.IsNotFound(err) {
		summary := fmt.Sprintf("Removing domain %q failed", name)
		if workspace.KindOf(err) == workspace.KindInvalid {
			resp.Diagnostics.AddError(summary, "Google removes a domain only when no users, groups or domain aliases use it. "+
				"Rename or remove them first.\n\n"+explain(ctx, c, err))
			return
		}
		addAPIError(ctx, &resp.Diagnostics, c, summary, err)
		return
	}
	waitGone(ctx, c, func(ctx context.Context) error { _, err := getDomain(ctx, c, name); return err })
}

func (r *domainResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	name := strings.ToLower(strings.TrimSpace(req.ID))
	if !domainRE.MatchString(name) {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("%q isn't a domain name. Import a domain by its name, such as \"example.com\".", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), name)...)
}

func getDomain(ctx context.Context, c *workspace.Client, name string) (*admin.Domains, error) {
	var dom *admin.Domains
	err := c.Call(ctx, workspace.OpDomainGet, workspace.Idempotent, func(ctx context.Context) error {
		r, err := c.Directory.Domains.Get(c.CustomerID, name).Context(ctx).Do()
		dom = r
		return err
	})
	return dom, err
}

func (m *domainModel) fromAPI(ctx context.Context, d *admin.Domains) diag.Diagnostics {
	name := strings.ToLower(d.DomainName)
	m.ID = types.StringValue(name)
	if m.DomainName.IsNull() || m.DomainName.IsUnknown() || !strings.EqualFold(m.DomainName.ValueString(), name) {
		m.DomainName = types.StringValue(name)
	}
	m.Verified = types.BoolValue(d.Verified)
	m.IsPrimary = types.BoolValue(d.IsPrimary)
	m.CreationTime = types.Int64Value(d.CreationTime)
	aliases := make([]string, 0, len(d.DomainAliases))
	for _, a := range d.DomainAliases {
		aliases = append(aliases, strings.ToLower(a.DomainAliasName))
	}
	set, ds := types.SetValueFrom(ctx, types.StringType, aliases)
	m.DomainAliases = set
	return ds
}
