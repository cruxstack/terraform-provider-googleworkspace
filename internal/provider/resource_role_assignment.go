// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	admin "google.golang.org/api/admin/directory/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/provider/fwtypes"
	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

var (
	_ resource.ResourceWithConfigure      = &roleAssignmentResource{}
	_ resource.ResourceWithImportState    = &roleAssignmentResource{}
	_ resource.ResourceWithModifyPlan     = &roleAssignmentResource{}
	_ resource.ResourceWithValidateConfig = &roleAssignmentResource{}
)

// NewRoleAssignmentResource returns the googleworkspace_role_assignment resource.
func NewRoleAssignmentResource() resource.Resource { return &roleAssignmentResource{} }

type roleAssignmentResource struct {
	client *workspace.Client
}

type roleAssignmentResourceModel struct {
	ID           types.String      `tfsdk:"id"`
	RoleID       types.String      `tfsdk:"role_id"`
	AssignedTo   types.String      `tfsdk:"assigned_to"`
	AssigneeID   types.String      `tfsdk:"assignee_id"`
	AssigneeType types.String      `tfsdk:"assignee_type"`
	ScopeType    types.String      `tfsdk:"scope_type"`
	OrgUnitID    fwtypes.OrgUnitID `tfsdk:"org_unit_id"`
	Condition    types.String      `tfsdk:"condition"`
	Timeouts     timeouts.Value    `tfsdk:"timeouts"`
}

func (r *roleAssignmentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_role_assignment"
}

func (r *roleAssignmentResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Assigns an admin role to a user, group or service account. Google has no update for " +
			"assignments, so any change replaces it. Needs `admin.directory.rolemanagement`; an email in `assigned_to` " +
			"also needs `admin.directory.user.readonly` or `admin.directory.group.readonly` to resolve it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The assignment ID.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"role_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The numeric role ID, such as `googleworkspace_role.x.id`.",
				Validators:          []validator.String{stringvalidator.RegexMatches(numericIDRE, "must be a numeric role ID")},
				PlanModifiers:       replace,
			},
			"assigned_to": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "Who gets the role: a user's or security group's email, or the unique ID of a user, " +
					"group or service account. An email is resolved to the ID when the assignment is created.",
			},
			"assignee_id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The assignee's unique ID.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"assignee_type": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "`user` or `group`, as Google reports it.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"scope_type": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "`CUSTOMER` (Google's default) or `ORG_UNIT`, which needs `org_unit_id`.",
				Validators:          []validator.String{stringvalidator.OneOf("CUSTOMER", "ORG_UNIT")},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplaceIfConfigured()},
			},
			"org_unit_id": schema.StringAttribute{
				Optional:            true,
				CustomType:          fwtypes.OrgUnitIDType{},
				MarkdownDescription: "For `ORG_UNIT` scope, the org unit ID, with or without the `id:` prefix.",
				Validators:          []validator.String{stringvalidator.RegexMatches(noSlashRE, "must be an org unit ID, not a path")},
			},
			"condition": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "A condition limiting the assignment, as Google documents it. Google accepts only " +
					"specific conditions, with the Groups Editor and Groups Reader roles, on some editions.",
				PlanModifiers: replace,
			},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Read: true, Delete: true}),
		},
	}
}

func (r *roleAssignmentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *roleAssignmentResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m roleAssignmentResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if m.ScopeType.IsUnknown() || m.OrgUnitID.IsUnknown() {
		return
	}
	orgUnit := m.ScopeType.ValueString() == "ORG_UNIT"
	switch {
	case orgUnit && m.OrgUnitID.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("org_unit_id"), "ORG_UNIT scope needs org_unit_id",
			"Set org_unit_id to the org unit the role applies to.")
	case !orgUnit && !m.OrgUnitID.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("scope_type"), "org_unit_id needs ORG_UNIT scope",
			"Set scope_type = \"ORG_UNIT\" to limit the assignment to an org unit.")
	}
}

func (r *roleAssignmentResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	const what = "googleworkspace_role_assignment"
	switch {
	case req.Plan.Raw.IsNull():
		checkScopes(ctx, &resp.Diagnostics, r.client, what, workspace.OpRoleAssignmentDelete)
		return
	case req.State.Raw.IsNull():
		checkScopes(ctx, &resp.Diagnostics, r.client, what, workspace.OpRoleAssignmentInsert, workspace.OpRoleAssignmentGet)
		return
	}
	// assigned_to and org_unit_id may be written in a different form from the
	// one Google returns (an email for an ID, an ID without its prefix). Only a
	// real difference replaces the assignment.
	var plan, state roleAssignmentResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.OrgUnitID.IsUnknown() || fwtypes.NormalizeOrgUnitID(plan.OrgUnitID.ValueString()) != fwtypes.NormalizeOrgUnitID(state.OrgUnitID.ValueString()) {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("org_unit_id"))
	}
	if plan.AssignedTo.IsUnknown() {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("assigned_to"))
		return
	}
	want, have := plan.AssignedTo.ValueString(), state.AssignedTo.ValueString()
	if strings.EqualFold(want, have) || want == state.AssigneeID.ValueString() {
		return
	}
	if r.client != nil && strings.Contains(want, "@") {
		id, err := resolveAssignee(ctx, r.client, want)
		switch {
		case err == nil && id == state.AssigneeID.ValueString():
			return
		case err == nil:
		case workspace.IsNotFound(err):
			// A group renamed in the same apply doesn't resolve yet. If the
			// assignee in state still exists, the apply checks again.
			if assigneeExists(ctx, r.client, state.AssigneeID.ValueString()) {
				return
			}
		default:
			addAPIError(ctx, &resp.Diagnostics, r.client, "Resolving "+want+" failed", err)
			return
		}
	}
	resp.RequiresReplace = append(resp.RequiresReplace, path.Root("assigned_to"))
}

func assigneeExists(ctx context.Context, c *workspace.Client, id string) bool {
	if _, err := getGroup(ctx, c, id); err == nil {
		return true
	}
	err := c.Call(ctx, workspace.OpUserGet, workspace.Idempotent, func(ctx context.Context) error {
		_, err := c.Directory.Users.Get(id).Context(ctx).Do()
		return err
	})
	return err == nil
}

func (r *roleAssignmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var plan roleAssignmentResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Create(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	label := fmt.Sprintf("role %s assignment to %s", plan.RoleID.ValueString(), plan.AssignedTo.ValueString())

	assignee, err := resolveAssignee(ctx, c, plan.AssignedTo.ValueString())
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, c, "Resolving "+plan.AssignedTo.ValueString()+" failed", err)
		return
	}
	roleID, _ := strconv.ParseInt(plan.RoleID.ValueString(), 10, 64)
	body := &admin.RoleAssignment{RoleId: roleID, AssignedTo: assignee}
	if known(plan.ScopeType) {
		body.ScopeType = plan.ScopeType.ValueString()
	}
	if !plan.OrgUnitID.IsNull() {
		body.OrgUnitId = strings.TrimPrefix(fwtypes.NormalizeOrgUnitID(plan.OrgUnitID.ValueString()), "id:")
	}
	if known(plan.Condition) {
		body.Condition = plan.Condition.ValueString()
	}
	var created *admin.RoleAssignment
	err = c.Call(ctx, workspace.OpRoleAssignmentInsert, workspace.Insert, func(ctx context.Context) error {
		a, err := c.Directory.RoleAssignments.Insert(c.CustomerID, body).Context(ctx).Do()
		created = a
		return err
	})
	var we *workspace.Error
	if errors.As(err, &we) && we.Ambiguous {
		if a, gerr := findAssignment(ctx, c, body); gerr == nil && a != nil {
			created, err = a, nil
		}
	}
	if err != nil {
		if workspace.IsConflict(err) {
			if a, gerr := findAssignment(ctx, c, body); gerr == nil && a != nil {
				resp.Diagnostics.AddError("Creating "+label+" failed: it already exists",
					importHint("googleworkspace_role_assignment", strconv.FormatInt(a.RoleAssignmentId, 10))+"\n\n"+explain(ctx, c, err))
				return
			}
		}
		addAPIError(ctx, &resp.Diagnostics, c, "Creating "+label+" failed", err)
		return
	}
	id := strconv.FormatInt(created.RoleAssignmentId, 10)
	final := created
	err = c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		a, err := getRoleAssignment(ctx, c, id)
		if err != nil {
			return false, err
		}
		final = a
		return true, nil
	}, workspace.WriteLag())
	if errors.Is(err, workspace.ErrNotConverged) {
		notConvergedWarning(&resp.Diagnostics, label)
	} else if err != nil {
		addAPIError(ctx, &resp.Diagnostics, c, "Reading "+label+" after creating it failed", err)
	}
	plan.fromAPI(final)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *roleAssignmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state roleAssignmentResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Read(ctx, defaultReadTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var a *admin.RoleAssignment
	gone, err := confirmGone(ctx, r.client, func(ctx context.Context) error {
		var err error
		a, err = getRoleAssignment(ctx, r.client, state.ID.ValueString())
		return err
	})
	if gone {
		removedWarning(&resp.Diagnostics, "Role assignment "+state.ID.ValueString())
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, "Reading role assignment "+state.ID.ValueString()+" failed", err)
		return
	}
	state.fromAPI(a)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update only records changes Google doesn't see (timeouts, the form of
// assigned_to and org_unit_id); real changes replace the assignment.
func (r *roleAssignmentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state roleAssignmentResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	want := plan.AssignedTo.ValueString()
	if r.client != nil && !strings.EqualFold(want, state.AssignedTo.ValueString()) && want != state.AssigneeID.ValueString() {
		var id string
		err := r.client.PollConverge(ctx, func(ctx context.Context) (bool, error) {
			var err error
			id, err = resolveAssignee(ctx, r.client, want)
			return err == nil, err
		}, workspace.WriteLag())
		if err == nil && id != state.AssigneeID.ValueString() {
			err = &workspace.Error{Op: workspace.OpUserGet, Kind: workspace.KindInvalid,
				Message: want + " is a different assignee from the one in the state; run plan again, which replaces the assignment."}
		}
		if err != nil {
			addAPIError(ctx, &resp.Diagnostics, r.client, "Checking "+want+" failed", err)
			return
		}
	}
	state.Timeouts = plan.Timeouts
	state.AssignedTo = plan.AssignedTo
	state.OrgUnitID = plan.OrgUnitID
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *roleAssignmentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state roleAssignmentResourceModel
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
	err := c.Call(ctx, workspace.OpRoleAssignmentDelete, workspace.Idempotent, func(ctx context.Context) error {
		return c.Directory.RoleAssignments.Delete(c.CustomerID, id).Context(ctx).Do()
	})
	if err != nil && !workspace.IsNotFound(err) {
		addAPIError(ctx, &resp.Diagnostics, c, "Deleting role assignment "+id+" failed", err)
		return
	}
	waitGone(ctx, c, func(ctx context.Context) error { _, err := getRoleAssignment(ctx, c, id); return err })
}

func (r *roleAssignmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id := strings.TrimSpace(req.ID)
	if !numericIDRE.MatchString(id) {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("%q isn't a role assignment ID. The "+
			"googleworkspace_role_assignments data source lists them.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

// resolveAssignee turns an email into a user's or group's unique ID.
func resolveAssignee(ctx context.Context, c *workspace.Client, v string) (string, error) {
	if !strings.Contains(v, "@") {
		return v, nil
	}
	var id string
	uerr := c.Call(ctx, workspace.OpUserGet, workspace.Idempotent, func(ctx context.Context) error {
		u, err := c.Directory.Users.Get(v).Context(ctx).Do()
		if err == nil {
			id = u.Id
		}
		return err
	})
	if uerr == nil {
		return id, nil
	}
	g, gerr := getGroup(ctx, c, v)
	if gerr == nil {
		return g.Id, nil
	}
	if workspace.IsNotFound(uerr) && workspace.IsNotFound(gerr) {
		return "", &workspace.Error{Op: workspace.OpUserGet, Kind: workspace.KindNotFound, Status: 404,
			Message: "No user or group has the address " + v + "."}
	}
	if !workspace.IsNotFound(uerr) {
		return "", uerr
	}
	return "", gerr
}

func getRoleAssignment(ctx context.Context, c *workspace.Client, id string) (*admin.RoleAssignment, error) {
	var a *admin.RoleAssignment
	err := c.Call(ctx, workspace.OpRoleAssignmentGet, workspace.Idempotent, func(ctx context.Context) error {
		r, err := c.Directory.RoleAssignments.Get(c.CustomerID, id).Context(ctx).Do()
		a = r
		return err
	})
	return a, err
}

// findAssignment looks for an existing assignment matching body.
func findAssignment(ctx context.Context, c *workspace.Client, body *admin.RoleAssignment) (*admin.RoleAssignment, error) {
	token := ""
	for {
		var page *admin.RoleAssignments
		err := c.Call(ctx, workspace.OpRoleAssignmentList, workspace.Idempotent, func(ctx context.Context) error {
			call := c.Directory.RoleAssignments.List(c.CustomerID).RoleId(strconv.FormatInt(body.RoleId, 10)).Context(ctx)
			if token != "" {
				call = call.PageToken(token)
			}
			r, err := call.Do()
			page = r
			return err
		})
		if err != nil {
			return nil, err
		}
		for _, a := range page.Items {
			if a.AssignedTo == body.AssignedTo && (body.ScopeType == "" || a.ScopeType == body.ScopeType) &&
				strings.TrimPrefix(a.OrgUnitId, "id:") == body.OrgUnitId {
				return a, nil
			}
		}
		if token = page.NextPageToken; token == "" {
			return nil, nil
		}
	}
}

func (m *roleAssignmentResourceModel) fromAPI(a *admin.RoleAssignment) {
	m.ID = types.StringValue(strconv.FormatInt(a.RoleAssignmentId, 10))
	if m.RoleID.IsNull() || m.RoleID.IsUnknown() {
		m.RoleID = types.StringValue(strconv.FormatInt(a.RoleId, 10))
	}
	if m.AssignedTo.IsNull() || m.AssignedTo.IsUnknown() {
		m.AssignedTo = types.StringValue(a.AssignedTo)
	}
	m.AssigneeID = types.StringValue(a.AssignedTo)
	m.AssigneeType = types.StringValue(strings.ToLower(a.AssigneeType))
	m.ScopeType = types.StringValue(a.ScopeType)
	if a.OrgUnitId != "" {
		m.OrgUnitID = fwtypes.OrgUnitIDValue(fwtypes.NormalizeOrgUnitID(a.OrgUnitId))
	} else {
		m.OrgUnitID = fwtypes.OrgUnitID{StringValue: types.StringNull()}
	}
	if a.Condition != "" {
		m.Condition = types.StringValue(a.Condition)
	} else {
		m.Condition = types.StringNull()
	}
}
