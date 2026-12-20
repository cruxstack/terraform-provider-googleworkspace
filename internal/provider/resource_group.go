// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	admin "google.golang.org/api/admin/directory/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/provider/fwtypes"
	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

var (
	_ resource.ResourceWithConfigure   = &groupResource{}
	_ resource.ResourceWithImportState = &groupResource{}
	_ resource.ResourceWithModifyPlan  = &groupResource{}
)

const (
	groupTimeout = 10 * time.Minute
	// privateImported marks a group whose security label should be recorded
	// on the first read after import.
	privateImported = "imported"
)

// NewGroupResource returns the googleworkspace_group resource.
func NewGroupResource() resource.Resource { return &groupResource{} }

type groupResource struct {
	client *workspace.Client
}

type groupModel struct {
	ID                 types.String     `tfsdk:"id"`
	Email              fwtypes.Email    `tfsdk:"email"`
	Name               types.String     `tfsdk:"name"`
	Description        types.String     `tfsdk:"description"`
	Aliases            fwtypes.EmailSet `tfsdk:"aliases"`
	NonEditableAliases types.Set        `tfsdk:"non_editable_aliases"`
	AdminCreated       types.Bool       `tfsdk:"admin_created"`
	DirectMembersCount types.Int64      `tfsdk:"direct_members_count"`
	SecurityGroup      types.Bool       `tfsdk:"security_group"`
	Timeouts           timeouts.Value   `tfsdk:"timeouts"`
}

func (r *groupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group"
}

func (r *groupResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A Google group. Changing `email` renames the group in place. Optional attributes left out " +
			"of the configuration keep the value Google has. Membership isn't managed here.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The group ID.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"email": schema.StringAttribute{
				Required:            true,
				CustomType:          fwtypes.EmailType{},
				MarkdownDescription: "The group's address. Google stores it in lowercase and compares it without case.",
				Validators:          []validator.String{stringvalidator.RegexMatches(emailRE, "must be an email address")},
			},
			"name": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Display name. Left as Google has it when omitted.",
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"description": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Description, up to 4,096 characters. Left as Google has it when omitted; set `\"\"` to clear it.",
				Validators:          []validator.String{stringvalidator.LengthAtMost(4096)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"aliases": schema.SetAttribute{
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				CustomType:  fwtypes.NewEmailSetType(),
				MarkdownDescription: "Alias addresses, compared without case. Authoritative once set: aliases not listed are " +
					"removed, including the old address Google keeps after a rename. Omit to leave aliases alone; set `[]` " +
					"to remove them all. At most 30.",
				Validators: []validator.Set{
					setvalidator.SizeAtMost(30),
					setvalidator.ValueStringsAre(stringvalidator.RegexMatches(emailRE, "must be an email address")),
				},
				PlanModifiers: []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
			},
			"non_editable_aliases": schema.SetAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Aliases outside the primary domain and its subdomains, which can't be edited here.",
			},
			"admin_created": schema.BoolAttribute{
				Computed:            true,
				MarkdownDescription: "Whether an administrator, not a user, created the group.",
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"direct_members_count": schema.Int64Attribute{
				Computed:            true,
				MarkdownDescription: "Number of direct members.",
			},
			"security_group": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				MarkdownDescription: "Google's security label. `true` makes the group a security group, which is permanent and " +
					"needs the `cloud-identity.groups` scope and a Super Admin or Groups Admin. `false` asserts the group isn't " +
					"one; `true` to `false` fails at plan time. Omit it to leave the label alone, and the provider never calls " +
					"the Cloud Identity API for this group. Reading the label needs `cloud-identity.groups.readonly` and the " +
					"Cloud Identity API enabled for the OAuth client's project.",
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Read: true, Update: true, Delete: true}),
		},
	}
}

func (r *groupResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *groupResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	const what = "googleworkspace_group"
	if req.Plan.Raw.IsNull() {
		checkScopes(ctx, &resp.Diagnostics, r.client, what, workspace.OpGroupDelete)
		return
	}
	var plan, config groupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if req.State.Raw.IsNull() {
		ops := []workspace.Op{workspace.OpGroupInsert, workspace.OpGroupGet}
		if !config.Aliases.IsNull() {
			ops = append(ops, workspace.OpGroupAliasInsert)
		}
		if config.SecurityGroup.ValueBool() {
			ops = append(ops, workspace.OpCIGroupLookup, workspace.OpCIGroupPatch)
		}
		checkScopes(ctx, &resp.Diagnostics, r.client, what, ops...)
		return
	}
	var state groupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	renamed := !plan.Email.IsUnknown() && !fwtypes.SameEmail(plan.Email.ValueString(), state.Email.ValueString())
	if (renamed || plan.Email.IsUnknown()) && config.Aliases.IsNull() {
		// Google keeps the old address as an alias.
		plan.Aliases = fwtypes.EmailSetUnknown()
	}
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)

	var ops []workspace.Op
	if renamed || !plan.Name.Equal(state.Name) || !plan.Description.Equal(state.Description) {
		ops = append(ops, workspace.OpGroupPatch)
	}
	if !config.Aliases.IsNull() && !fwtypes.SameEmailSet(config.Aliases.Members(), state.Aliases.Members()) {
		ops = append(ops, workspace.OpGroupAliasInsert, workspace.OpGroupAliasDelete)
	}
	checkScopes(ctx, &resp.Diagnostics, r.client, what, ops...)

	r.planSecurityLabel(ctx, config, state, &resp.Diagnostics)
}

// planSecurityLabel checks the label transitions Google can't make, at plan
// time, calling Cloud Identity only when the configuration sets the label.
func (r *groupResource) planSecurityLabel(ctx context.Context, config, state groupModel, diags *diag.Diagnostics) {
	if config.SecurityGroup.IsNull() || config.SecurityGroup.IsUnknown() {
		return
	}
	want := config.SecurityGroup.ValueBool()
	email := state.Email.ValueString()
	switch {
	case !want && state.SecurityGroup.ValueBool():
		diags.AddAttributeError(path.Root("security_group"), "Google can't remove a security label",
			fmt.Sprintf("%s is a security group, and Google never removes the label. Set security_group = true, or "+
				"remove the attribute to stop managing it.", email))
	case want && !state.SecurityGroup.ValueBool():
		checkScopes(ctx, diags, r.client, "security_group = true", workspace.OpCIGroupLookup, workspace.OpCIGroupPatch)
	case !want && state.SecurityGroup.IsNull() && r.client != nil:
		// The refresh just read the group, so a Cloud Identity miss is lag.
		labelled, err := hasSecurityLabelAfterWrite(ctx, r.client, email)
		if err != nil {
			diags.AddAttributeError(path.Root("security_group"), "Checking the security label failed",
				"security_group = false is checked against Google before the group is managed this way.\n\n"+explain(ctx, r.client, err))
			return
		}
		if labelled {
			diags.AddAttributeError(path.Root("security_group"), "Google can't remove a security label",
				fmt.Sprintf("%s is already a security group, and Google never removes the label. Set security_group = true, "+
					"or remove the attribute.", email))
		}
	}
}

func (r *groupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var plan, config groupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Create(ctx, groupTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	email := strings.ToLower(plan.Email.ValueString())
	label := fmt.Sprintf("group %s", email)

	body := &admin.Group{Email: email}
	if known(plan.Name) {
		body.Name = plan.Name.ValueString()
	}
	if known(plan.Description) {
		body.Description = plan.Description.ValueString()
	}
	var created *admin.Group
	err := c.Call(ctx, workspace.OpGroupInsert, workspace.Insert, func(ctx context.Context) error {
		g, err := c.Directory.Groups.Insert(body).Context(ctx).Do()
		created = g
		return err
	})
	var we *workspace.Error
	if errors.As(err, &we) && we.Ambiguous {
		if g, gerr := getGroup(ctx, c, email); gerr == nil && (body.Name == "" || g.Name == body.Name) {
			created, err = g, nil
		}
	}
	if err != nil {
		if workspace.IsConflict(err) {
			resp.Diagnostics.AddError("Creating "+label+" failed: the address is in use",
				"A group, user or alias already uses this address. If it's a group, "+
					importHint("googleworkspace_group", email)+"\n\n"+explain(ctx, c, err))
			return
		}
		addAPIError(ctx, &resp.Diagnostics, c, "Creating "+label+" failed", err)
		return
	}
	// Save the ID now, so a later failure leaves a tainted resource that the
	// next apply replaces, rather than an orphan.
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), created.Id)...)

	final := created
	err = c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		g, err := getGroup(ctx, c, created.Id)
		if err != nil {
			return false, err
		}
		if fwtypes.SameEmail(g.Email, email) {
			final = g
			return true, nil
		}
		return false, nil
	}, workspace.WriteLag())
	converged := true
	if errors.Is(err, workspace.ErrNotConverged) {
		converged = false
	} else if err != nil {
		addAPIError(ctx, &resp.Diagnostics, c, "Reading "+label+" after creating it failed", err)
		return
	}

	wanted := config.Aliases.Members()
	aliasesConverged := true
	if !config.Aliases.IsNull() {
		g, err := reconcileAliases(ctx, c, created.Id, wanted, "")
		if err != nil && !errors.Is(err, workspace.ErrNotConverged) {
			addAPIError(ctx, &resp.Diagnostics, c, "Adding aliases to "+label+" failed", err)
			return
		}
		if err != nil {
			converged, aliasesConverged = false, false
		}
		if g != nil && fwtypes.SameEmail(g.Email, email) {
			final = g
		}
	}

	if config.SecurityGroup.ValueBool() {
		if err := addSecurityLabel(ctx, c, email); err != nil {
			addAPIError(ctx, &resp.Diagnostics, c, "Adding the security label to "+label+" failed", err)
			return
		}
	}
	if !converged {
		notConvergedWarning(&resp.Diagnostics, label)
	}
	planned := plan
	resp.Diagnostics.Append(plan.fromAPI(ctx, final, wanted)...)
	if !converged {
		keepKnown(&plan.Name, planned.Name)
		keepKnown(&plan.Description, planned.Description)
	}
	if !aliasesConverged {
		plan.Aliases = planned.Aliases
	}
	if config.SecurityGroup.IsNull() {
		plan.SecurityGroup = types.BoolNull()
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *groupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state groupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Read(ctx, defaultReadTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client

	var g *admin.Group
	gone, err := confirmGone(ctx, c, func(ctx context.Context) error {
		var err error
		g, err = getGroup(ctx, c, state.ID.ValueString())
		return err
	})
	if gone {
		removedWarning(&resp.Diagnostics, "Group "+state.label())
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, c, "Reading group "+state.label()+" failed", err)
		return
	}
	resp.Diagnostics.Append(state.fromAPI(ctx, g, state.Aliases.Members())...)

	// After an import, record the label if the token can read it. A token
	// that can't leaves it null; a configured value is then checked at plan.
	if flag, d := req.Private.GetKey(ctx, privateImported); !d.HasError() && len(flag) > 0 {
		if labelled, err := hasSecurityLabel(ctx, c, g.Email); err == nil {
			state.SecurityGroup = types.BoolValue(labelled)
		}
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, privateImported, nil)...)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *groupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var plan, state, config groupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Update(ctx, groupTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	id := state.ID.ValueString()
	email := strings.ToLower(plan.Email.ValueString())
	label := "group " + state.label()

	body := &admin.Group{}
	renamed := !fwtypes.SameEmail(email, state.Email.ValueString())
	if renamed {
		body.Email = email
	}
	if !config.Name.IsNull() && !plan.Name.Equal(state.Name) {
		body.Name = plan.Name.ValueString()
	}
	if !config.Description.IsNull() && !plan.Description.Equal(state.Description) {
		body.Description = plan.Description.ValueString()
		if body.Description == "" {
			body.ForceSendFields = append(body.ForceSendFields, "Description")
		}
	}
	final := (*admin.Group)(nil)
	converged := true
	if body.Email != "" || body.Name != "" || body.Description != "" || len(body.ForceSendFields) > 0 {
		err := c.Call(ctx, workspace.OpGroupPatch, workspace.Idempotent, func(ctx context.Context) error {
			_, err := c.Directory.Groups.Patch(id, body).Context(ctx).Do()
			return err
		})
		if err != nil {
			addAPIError(ctx, &resp.Diagnostics, c, "Updating "+label+" failed", err)
			return
		}
		err = c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
			g, err := getGroup(ctx, c, id)
			if err != nil {
				return false, err
			}
			final = g
			return (body.Email == "" || fwtypes.SameEmail(g.Email, body.Email)) &&
				(body.Name == "" || g.Name == body.Name) &&
				(body.Description == "" && len(body.ForceSendFields) == 0 || g.Description == body.Description), nil
		}, workspace.WriteLag())
		if errors.Is(err, workspace.ErrNotConverged) {
			converged = false
		} else if err != nil {
			addAPIError(ctx, &resp.Diagnostics, c, "Reading "+label+" after updating it failed", err)
			return
		}
	}

	// Unmanaged aliases still keep any non-editable ones the state lists.
	wanted := config.Aliases.Members()
	if config.Aliases.IsNull() {
		wanted = state.Aliases.Members()
	}
	aliasesConverged := true
	if !config.Aliases.IsNull() {
		oldEmail := ""
		if renamed {
			oldEmail = state.Email.ValueString()
		}
		g, err := reconcileAliases(ctx, c, id, wanted, oldEmail)
		if err != nil && !errors.Is(err, workspace.ErrNotConverged) {
			addAPIError(ctx, &resp.Diagnostics, c, "Updating the aliases of "+label+" failed", err)
			return
		}
		if err != nil {
			converged, aliasesConverged = false, false
		}
		if g != nil {
			final = g
		}
	}

	want := config.SecurityGroup
	switch {
	case want.ValueBool() && !state.SecurityGroup.ValueBool():
		if err := addSecurityLabel(ctx, c, email); err != nil {
			addAPIError(ctx, &resp.Diagnostics, c, "Adding the security label to "+label+" failed", err)
			return
		}
	case !want.IsNull() && !want.ValueBool() && state.SecurityGroup.IsNull():
		labelled, err := hasSecurityLabelAfterWrite(ctx, c, email)
		if err != nil {
			addAPIError(ctx, &resp.Diagnostics, c, "Checking the security label of "+label+" failed", err)
			return
		}
		if labelled {
			resp.Diagnostics.AddAttributeError(path.Root("security_group"), "Google can't remove a security label",
				email+" is a security group, and Google never removes the label. Set security_group = true, or remove the attribute.")
			return
		}
	}

	if final == nil {
		g, err := getGroup(ctx, c, id)
		if err != nil {
			addAPIError(ctx, &resp.Diagnostics, c, "Reading "+label+" failed", err)
			return
		}
		final = g
	}
	if !converged {
		notConvergedWarning(&resp.Diagnostics, label)
	}
	planned := plan
	resp.Diagnostics.Append(plan.fromAPI(ctx, final, wanted)...)
	if !converged {
		// Save what was written, not the stale read.
		if !planned.Email.IsUnknown() {
			plan.Email = planned.Email
		}
		keepKnown(&plan.Name, planned.Name)
		keepKnown(&plan.Description, planned.Description)
	}
	if !aliasesConverged {
		plan.Aliases = planned.Aliases
	}
	if config.SecurityGroup.IsNull() {
		plan.SecurityGroup = state.SecurityGroup
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *groupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state groupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Delete(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	id := state.ID.ValueString()
	err := c.Call(ctx, workspace.OpGroupDelete, workspace.Idempotent, func(ctx context.Context) error {
		return c.Directory.Groups.Delete(id).Context(ctx).Do()
	})
	if err != nil && !workspace.IsNotFound(err) {
		addAPIError(ctx, &resp.Diagnostics, c, "Deleting group "+state.label()+" failed", err)
		return
	}
	waitGone(ctx, c, func(ctx context.Context) error { _, err := getGroup(ctx, c, id); return err })
}

func (r *groupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	key := strings.TrimSpace(req.ID)
	if key == "" {
		resp.Diagnostics.AddError("Invalid import ID", "Import a group by its email address, an alias, or its ID.")
		return
	}
	g, err := getGroup(ctx, r.client, key)
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, fmt.Sprintf("Importing group %q failed", key), err)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), g.Id)...)
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, privateImported, []byte(`true`))...)
}

func (m *groupModel) fromAPI(ctx context.Context, g *admin.Group, wantedAliases []string) diag.Diagnostics {
	var diags diag.Diagnostics
	m.ID = types.StringValue(g.Id)
	if m.Email.IsNull() || m.Email.IsUnknown() || !fwtypes.SameEmail(m.Email.ValueString(), g.Email) {
		m.Email = fwtypes.EmailValue(g.Email)
	}
	m.Name = types.StringValue(g.Name)
	m.Description = types.StringValue(g.Description)
	aliases := groupAliases(g, wantedAliases)
	if !m.Aliases.IsNull() && !m.Aliases.IsUnknown() && fwtypes.SameEmailSet(m.Aliases.Members(), aliases) {
		// keep the configured spelling
	} else {
		m.Aliases = fwtypes.EmailSetValue(aliases)
	}
	ne, d := types.SetValueFrom(ctx, types.StringType, lowerSlice(g.NonEditableAliases))
	diags.Append(d...)
	m.NonEditableAliases = ne
	m.AdminCreated = types.BoolValue(g.AdminCreated)
	m.DirectMembersCount = types.Int64Value(g.DirectMembersCount)
	if m.SecurityGroup.IsUnknown() {
		m.SecurityGroup = types.BoolNull()
	}
	return diags
}

func (m *groupModel) label() string {
	if e := m.Email.ValueString(); e != "" {
		return e
	}
	return m.ID.ValueString()
}

func lowerSlice(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.ToLower(s)
	}
	return out
}
