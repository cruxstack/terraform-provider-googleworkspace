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
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	admin "google.golang.org/api/admin/directory/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/provider/fwtypes"
	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

var (
	_ resource.ResourceWithConfigure   = &orgUnitResource{}
	_ resource.ResourceWithImportState = &orgUnitResource{}
	_ resource.ResourceWithModifyPlan  = &orgUnitResource{}
)

// NewOrgUnitResource returns the googleworkspace_org_unit resource.
func NewOrgUnitResource() resource.Resource { return &orgUnitResource{} }

type orgUnitResource struct {
	client *workspace.Client
}

type orgUnitModel struct {
	ID                types.String        `tfsdk:"id"`
	Name              types.String        `tfsdk:"name"`
	Description       types.String        `tfsdk:"description"`
	ParentOrgUnitPath fwtypes.OrgUnitPath `tfsdk:"parent_org_unit_path"`
	ParentOrgUnitID   fwtypes.OrgUnitID   `tfsdk:"parent_org_unit_id"`
	OrgUnitPath       types.String        `tfsdk:"org_unit_path"`
	OrgUnitID         types.String        `tfsdk:"org_unit_id"`
	Timeouts          timeouts.Value      `tfsdk:"timeouts"`
}

func (r *orgUnitResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_org_unit"
}

func (r *orgUnitResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An organizational unit (OU). Renames and moves happen in place. Optional attributes left " +
			"out of the configuration keep the value Google has.\n\n" +
			"Creating an OU waits, up to the create timeout, for a parent that is being created in the same apply.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The org unit ID, in the `id:XXXX` form.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The OU's name. Unique among its siblings regardless of case; can't contain `/`.",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 255),
					stringvalidator.RegexMatches(noSlashRE, "must not contain \"/\""),
				},
			},
			"description": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Description. Left as Google has it when omitted; set `\"\"` to clear it.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"parent_org_unit_path": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				CustomType:          fwtypes.OrgUnitPathType{},
				MarkdownDescription: "Path of the parent OU, such as `/` for a top-level OU or `/engineering`. Exactly one of `parent_org_unit_path` and `parent_org_unit_id` must be set.",
				Validators: []validator.String{
					stringvalidator.ExactlyOneOf(path.MatchRoot("parent_org_unit_id")),
					stringvalidator.RegexMatches(absolutePathRE, "must be an absolute path starting with \"/\""),
				},
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"parent_org_unit_id": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				CustomType:          fwtypes.OrgUnitIDType{},
				MarkdownDescription: "ID of the parent OU, with or without the `id:` prefix.",
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"org_unit_path": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The OU's full path. Unknown in a plan that renames or moves the OU.",
			},
			"org_unit_id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The org unit ID, in the `id:XXXX` form.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Read: true, Update: true, Delete: true}),
		},
	}
}

func (r *orgUnitResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *orgUnitResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		checkScopes(ctx, &resp.Diagnostics, r.client, "googleworkspace_org_unit", workspace.OpOrgUnitDelete)
		return
	}
	var plan, config orgUnitModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if req.State.Raw.IsNull() {
		checkScopes(ctx, &resp.Diagnostics, r.client, "googleworkspace_org_unit", workspace.OpOrgUnitInsert, workspace.OpOrgUnitGet)
		return
	}
	var state orgUnitModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Only unconfigured attributes may differ from the configuration in a plan.
	changed := !req.Plan.Raw.Equal(req.State.Raw)
	parentChanged := false
	switch {
	case !config.ParentOrgUnitPath.IsNull():
		parentChanged = config.ParentOrgUnitPath.IsUnknown() ||
			!fwtypes.SameOrgUnitPath(config.ParentOrgUnitPath.ValueString(), state.ParentOrgUnitPath.ValueString())
		if parentChanged {
			plan.ParentOrgUnitID = fwtypes.OrgUnitIDUnknown()
		}
	case !config.ParentOrgUnitID.IsNull():
		parentChanged = config.ParentOrgUnitID.IsUnknown() ||
			withIDPrefix(config.ParentOrgUnitID.ValueString()) != withIDPrefix(state.ParentOrgUnitID.ValueString())
		// With the parent given by ID, an ancestor can be renamed in the same
		// apply without this OU's configuration changing, so paths are unknown
		// whenever this OU changes at all.
		if parentChanged || changed {
			plan.ParentOrgUnitPath = fwtypes.OrgUnitPathUnknown()
		}
	}
	nameChanged := !plan.Name.Equal(state.Name)
	if nameChanged || parentChanged || (changed && !config.ParentOrgUnitID.IsNull()) {
		plan.OrgUnitPath = types.StringUnknown()
	} else {
		plan.OrgUnitPath = state.OrgUnitPath
	}
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)

	if nameChanged || parentChanged || !plan.Description.Equal(state.Description) {
		checkScopes(ctx, &resp.Diagnostics, r.client, "googleworkspace_org_unit", workspace.OpOrgUnitPatch)
	}
}

func (r *orgUnitResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var plan orgUnitModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Create(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client

	body := &admin.OrgUnit{Name: plan.Name.ValueString()}
	if known(plan.Description) {
		body.Description = plan.Description.ValueString()
	}
	parentPath := ""
	if !plan.ParentOrgUnitID.IsUnknown() && !plan.ParentOrgUnitID.IsNull() {
		body.ParentOrgUnitId = withIDPrefix(plan.ParentOrgUnitID.ValueString())
	} else {
		parentPath = fwtypes.NormalizeOrgUnitPath(plan.ParentOrgUnitPath.ValueString())
		if err := r.setParent(ctx, body, parentPath); err != nil {
			addAPIError(ctx, &resp.Diagnostics, c, fmt.Sprintf("Parent org unit %q not found", parentPath), err)
			return
		}
	}
	label := orgUnitLabel(parentPath, body.Name, body.ParentOrgUnitId)

	if err := c.WaitOrgUnitWrite(ctx); err != nil {
		resp.Diagnostics.AddError("Creating "+label+" timed out", err.Error())
		return
	}
	var created *admin.OrgUnit
	err := c.Call(ctx, workspace.OpOrgUnitInsert, workspace.Insert, func(ctx context.Context) error {
		ou, err := c.Directory.Orgunits.Insert(c.CustomerID, body).Context(ctx).Do()
		created = ou
		return err
	})
	if err != nil {
		created, err = r.reconcileInsert(ctx, err, body, parentPath)
	}
	if err != nil {
		if workspace.IsConflict(err) {
			resp.Diagnostics.AddError("Creating "+label+" failed: it already exists",
				importHint("googleworkspace_org_unit", orgUnitImportPath(parentPath, body.Name))+"\n\n"+explain(ctx, c, err))
			return
		}
		addAPIError(ctx, &resp.Diagnostics, c, "Creating "+label+" failed", err)
		return
	}

	id := created.OrgUnitId
	var final *admin.OrgUnit
	err = c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		ou, err := getOrgUnit(ctx, c, id)
		if err != nil {
			return false, err
		}
		final = ou
		return orgUnitReflects(ou, body), nil
	}, workspace.WriteLag())
	switch {
	case errors.Is(err, workspace.ErrNotConverged):
		notConvergedWarning(&resp.Diagnostics, label)
		final = created
	case err != nil:
		addAPIError(ctx, &resp.Diagnostics, c, "Reading "+label+" after creating it failed", err)
		final = created
	}
	plan.fromAPI(final)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// setParent fills the parent of body from a path: the path for the root,
// which can't be read by path, and the ID otherwise, waiting for a parent
// that may be created in the same apply.
func (r *orgUnitResource) setParent(ctx context.Context, body *admin.OrgUnit, parentPath string) error {
	if parentPath == "/" {
		body.ParentOrgUnitPath = "/"
		return nil
	}
	c := r.client
	var parent *admin.OrgUnit
	err := c.Poll(ctx, func(ctx context.Context) (bool, error) {
		ou, err := getOrgUnitByPath(ctx, c, parentPath)
		parent = ou
		return err == nil, err
	}, workspace.NotFoundOnly)
	if errors.Is(err, workspace.ErrNotConverged) {
		return fmt.Errorf("the parent org unit %s doesn't exist, and it didn't appear before the timeout; "+
			"check parent_org_unit_path, or create the parent first", parentPath)
	}
	if err != nil {
		return err
	}
	body.ParentOrgUnitId = withIDPrefix(parent.OrgUnitId)
	return nil
}

// reconcileInsert handles an insert that may have succeeded: a retry that
// got a duplicate error, or a timeout after a server error. It looks the OU
// up by path.
func (r *orgUnitResource) reconcileInsert(ctx context.Context, err error, body *admin.OrgUnit, parentPath string) (*admin.OrgUnit, error) {
	var we *workspace.Error
	if !errors.As(err, &we) || !we.Ambiguous {
		return nil, err
	}
	if parentPath == "" || body.ParentOrgUnitId != "" {
		parent, gerr := getOrgUnit(ctx, r.client, body.ParentOrgUnitId)
		if gerr != nil {
			return nil, err
		}
		parentPath = fwtypes.NormalizeOrgUnitPath(parent.OrgUnitPath)
	}
	ou, gerr := getOrgUnitByPath(ctx, r.client, orgUnitImportPath(parentPath, body.Name))
	if gerr != nil || ou.Name != body.Name || ou.Description != body.Description {
		return nil, err
	}
	return ou, nil
}

func (r *orgUnitResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state orgUnitModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Read(ctx, defaultReadTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var ou *admin.OrgUnit
	gone, err := confirmGone(ctx, r.client, func(ctx context.Context) error {
		var err error
		ou, err = getOrgUnit(ctx, r.client, withIDPrefix(state.ID.ValueString()))
		return err
	})
	if gone {
		removedWarning(&resp.Diagnostics, "Org unit "+state.label())
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, "Reading org unit "+state.label()+" failed", err)
		return
	}
	state.fromAPI(ou)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *orgUnitResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var plan, state, config orgUnitModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Update(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	label := fmt.Sprintf("org unit %s", state.OrgUnitPath.ValueString())
	planned := plan

	body := &admin.OrgUnit{}
	if !plan.Name.Equal(state.Name) {
		body.Name = plan.Name.ValueString()
	}
	if !config.Description.IsNull() && !plan.Description.Equal(state.Description) {
		body.Description = plan.Description.ValueString()
		if body.Description == "" {
			body.ForceSendFields = append(body.ForceSendFields, "Description")
		}
	}
	switch {
	case !config.ParentOrgUnitPath.IsNull() && !fwtypes.SameOrgUnitPath(plan.ParentOrgUnitPath.ValueString(), state.ParentOrgUnitPath.ValueString()):
		p := fwtypes.NormalizeOrgUnitPath(plan.ParentOrgUnitPath.ValueString())
		if err := r.setParent(ctx, body, p); err != nil {
			addAPIError(ctx, &resp.Diagnostics, c, fmt.Sprintf("Parent org unit %q not found", p), err)
			return
		}
	case !config.ParentOrgUnitID.IsNull() && withIDPrefix(plan.ParentOrgUnitID.ValueString()) != withIDPrefix(state.ParentOrgUnitID.ValueString()):
		body.ParentOrgUnitId = withIDPrefix(plan.ParentOrgUnitID.ValueString())
	}

	id := withIDPrefix(state.ID.ValueString())
	if body.Name != "" || body.Description != "" || len(body.ForceSendFields) > 0 || body.ParentOrgUnitPath != "" || body.ParentOrgUnitId != "" {
		if err := c.WaitOrgUnitWrite(ctx); err != nil {
			resp.Diagnostics.AddError("Updating "+label+" timed out", err.Error())
			return
		}
		err := c.Call(ctx, workspace.OpOrgUnitPatch, workspace.Idempotent, func(ctx context.Context) error {
			_, err := c.Directory.Orgunits.Patch(c.CustomerID, id, body).Context(ctx).Do()
			return err
		})
		if err != nil {
			addAPIError(ctx, &resp.Diagnostics, c, "Updating "+label+" failed", err)
			return
		}
	}

	var final *admin.OrgUnit
	err := c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		ou, err := getOrgUnit(ctx, c, id)
		if err != nil {
			return false, err
		}
		final = ou
		return orgUnitReflects(ou, body), nil
	}, workspace.WriteLag())
	notConverged := errors.Is(err, workspace.ErrNotConverged) && final != nil
	switch {
	case notConverged:
		notConvergedWarning(&resp.Diagnostics, label)
		overlayOrgUnit(final, body)
	case err != nil:
		addAPIError(ctx, &resp.Diagnostics, c, "Reading "+label+" after updating it failed", err)
		return
	}
	plan.fromAPI(final)
	if notConverged {
		// Save what was written, not the stale read.
		keepKnown(&plan.Name, planned.Name)
		keepKnown(&plan.Description, planned.Description)
		if !planned.ParentOrgUnitPath.IsUnknown() {
			plan.ParentOrgUnitPath = planned.ParentOrgUnitPath
		}
		if !planned.ParentOrgUnitID.IsUnknown() {
			plan.ParentOrgUnitID = planned.ParentOrgUnitID
		}
	}
	// Paths derive from ancestors, which another resource may rename in the
	// same apply. Keep a known planned path; the next refresh updates it.
	if !planned.OrgUnitPath.IsUnknown() {
		plan.OrgUnitPath = planned.OrgUnitPath
	}
	if !planned.ParentOrgUnitPath.IsUnknown() && config.ParentOrgUnitPath.IsNull() {
		plan.ParentOrgUnitPath = planned.ParentOrgUnitPath
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// overlayOrgUnit applies what was written to a stale read.
func overlayOrgUnit(ou, body *admin.OrgUnit) {
	if body.Name != "" {
		ou.Name = body.Name
	}
	if body.Description != "" || len(body.ForceSendFields) > 0 {
		ou.Description = body.Description
	}
	if body.ParentOrgUnitId != "" {
		ou.ParentOrgUnitId = body.ParentOrgUnitId
	}
}

func orgUnitReflects(ou *admin.OrgUnit, body *admin.OrgUnit) bool {
	switch {
	case body.Name != "" && ou.Name != body.Name:
		return false
	case (body.Description != "" || len(body.ForceSendFields) > 0) && ou.Description != body.Description:
		return false
	case body.ParentOrgUnitPath != "" && !fwtypes.SameOrgUnitPath(ou.ParentOrgUnitPath, body.ParentOrgUnitPath):
		return false
	case body.ParentOrgUnitId != "" && withIDPrefix(ou.ParentOrgUnitId) != body.ParentOrgUnitId:
		return false
	}
	return true
}

func (r *orgUnitResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state orgUnitModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Delete(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	id := withIDPrefix(state.ID.ValueString())
	label := fmt.Sprintf("org unit %s", state.OrgUnitPath.ValueString())

	del := func(ctx context.Context) error {
		err := c.Call(ctx, workspace.OpOrgUnitDelete, workspace.Idempotent, func(ctx context.Context) error {
			return c.Directory.Orgunits.Delete(c.CustomerID, id).Context(ctx).Do()
		})
		if workspace.IsNotFound(err) {
			return nil
		}
		return err
	}
	err := del(ctx)
	if k := workspace.KindOf(err); k == workspace.KindInvalid || k == workspace.KindPrecondition {
		// Child OUs may be deleted in the same apply: Terraform doesn't order
		// instances whose parent is a literal path. Wait for them, then retry.
		waited := false
		perr := c.Poll(ctx, func(ctx context.Context) (bool, error) {
			kids, lerr := listOrgUnits(ctx, c, id, "children")
			if lerr != nil {
				return false, lerr
			}
			if len(kids) > 0 {
				waited = true
				return false, nil
			}
			err = del(ctx)
			return true, nil
		}, nil)
		if errors.Is(perr, workspace.ErrNotConverged) && waited {
			resp.Diagnostics.AddError("Deleting "+label+" failed", "The org unit still has child org units, and they "+
				"weren't removed before the delete timeout. Delete or move them first.")
			return
		}
	}
	if err != nil {
		summary := "Deleting " + label + " failed"
		if k := workspace.KindOf(err); k == workspace.KindInvalid || k == workspace.KindPrecondition {
			resp.Diagnostics.AddError(summary, "Google only deletes an org unit with no users, devices or child org units. "+
				"Move them out first.\n\n"+explain(ctx, c, err))
			return
		}
		addAPIError(ctx, &resp.Diagnostics, c, summary, err)
		return
	}
	if !waitGone(ctx, c, func(ctx context.Context) error { _, err := getOrgUnit(ctx, c, id); return err }) {
		resp.Diagnostics.AddWarning(label+" deletion hasn't settled", "Google accepted the delete, but reads still "+
			"return the org unit. Creating one with the same path right away may fail.")
	}
}

func (r *orgUnitResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	id := strings.TrimSpace(req.ID)
	var ou *admin.OrgUnit
	var err error
	switch {
	case id == "/":
		resp.Diagnostics.AddError("The root org unit can't be imported", "The root org unit isn't a managed object. "+
			"Import a child, such as \"/engineering\".")
		return
	case strings.HasPrefix(id, "/"):
		ou, err = getOrgUnitByPath(ctx, r.client, id)
	case strings.HasPrefix(id, "id:"):
		ou, err = getOrgUnit(ctx, r.client, id)
	default:
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("%q isn't an org unit path or ID. Use the full path, such as \"/engineering/backend\", or the ID with its prefix, such as \"id:03ph8a2z1abcdef\".", id))
		return
	}
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, fmt.Sprintf("Importing org unit %q failed", id), err)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), withIDPrefix(ou.OrgUnitId))...)
}

func (m *orgUnitModel) fromAPI(ou *admin.OrgUnit) {
	id := withIDPrefix(ou.OrgUnitId)
	m.ID = types.StringValue(id)
	m.OrgUnitID = types.StringValue(id)
	m.Name = types.StringValue(ou.Name)
	m.Description = types.StringValue(ou.Description)
	m.OrgUnitPath = types.StringValue(fwtypes.NormalizeOrgUnitPath(ou.OrgUnitPath))
	m.ParentOrgUnitPath = fwtypes.OrgUnitPathValue(fwtypes.NormalizeOrgUnitPath(ou.ParentOrgUnitPath))
	m.ParentOrgUnitID = fwtypes.OrgUnitIDValue(withIDPrefix(ou.ParentOrgUnitId))
}

func (m *orgUnitModel) label() string {
	if p := m.OrgUnitPath.ValueString(); p != "" {
		return p
	}
	return m.ID.ValueString()
}

func orgUnitImportPath(parent, name string) string {
	if parent == "/" {
		return "/" + name
	}
	return parent + "/" + name
}

func orgUnitLabel(parentPath, name, parentID string) string {
	if parentPath != "" {
		return fmt.Sprintf("org unit %q", orgUnitImportPath(parentPath, name))
	}
	return fmt.Sprintf("org unit %q under %s", name, parentID)
}

// keepKnown restores a planned value when it is known.
func keepKnown(dst *types.String, planned types.String) {
	if !planned.IsUnknown() {
		*dst = planned
	}
}
