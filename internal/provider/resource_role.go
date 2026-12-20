// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	admin "google.golang.org/api/admin/directory/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

var (
	_ resource.ResourceWithConfigure   = &roleResource{}
	_ resource.ResourceWithImportState = &roleResource{}
	_ resource.ResourceWithModifyPlan  = &roleResource{}
)

var numericIDRE = regexp.MustCompile(`^[0-9]+$`)

// NewRoleResource returns the googleworkspace_role resource.
func NewRoleResource() resource.Resource { return &roleResource{} }

type roleResource struct {
	client *workspace.Client
}

type roleResourceModel struct {
	ID               types.String   `tfsdk:"id"`
	Name             types.String   `tfsdk:"name"`
	Description      types.String   `tfsdk:"description"`
	Privileges       types.Set      `tfsdk:"privileges"`
	IsSystemRole     types.Bool     `tfsdk:"is_system_role"`
	IsSuperAdminRole types.Bool     `tfsdk:"is_super_admin_role"`
	Timeouts         timeouts.Value `tfsdk:"timeouts"`
}

type rolePrivilegeModel struct {
	ServiceID     types.String `tfsdk:"service_id"`
	PrivilegeName types.String `tfsdk:"privilege_name"`
}

func (r *roleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_role"
}

func (r *roleResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A custom admin role. `privileges` is authoritative. Privileges are checked against " +
			"Google's privilege list at plan time. System roles can't be changed. Needs " +
			"`admin.directory.rolemanagement`, and Google lets only a Super Admin change most roles.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The role ID.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The role name. Renames in place.",
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 255)},
			},
			"description": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Description. Left as Google has it when omitted; set `\"\"` to clear it.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"is_system_role": schema.BoolAttribute{
				Computed:            true,
				MarkdownDescription: "Whether Google defines the role.",
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"is_super_admin_role": schema.BoolAttribute{
				Computed:            true,
				MarkdownDescription: "Whether the role is Super Admin.",
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
		},
		Blocks: map[string]schema.Block{
			"privileges": schema.SetNestedBlock{
				MarkdownDescription: "The role's privileges. See the `googleworkspace_privileges` data source for names.",
				Validators:          []validator.Set{setvalidator.SizeAtLeast(1)},
				NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
					"service_id":     schema.StringAttribute{Required: true, MarkdownDescription: "ID of the service the privilege belongs to."},
					"privilege_name": schema.StringAttribute{Required: true, MarkdownDescription: "Name of the privilege."},
				}},
			},
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Read: true, Update: true, Delete: true}),
		},
	}
}

func (r *roleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *roleResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	const what = "googleworkspace_role"
	if req.Plan.Raw.IsNull() {
		var state roleResourceModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if state.IsSystemRole.ValueBool() {
			resp.Diagnostics.AddError("System roles can't be deleted",
				fmt.Sprintf("%q is defined by Google. Stop managing it with a removed block and lifecycle { destroy = false }.", state.Name.ValueString()))
			return
		}
		checkScopes(ctx, &resp.Diagnostics, r.client, what, workspace.OpRoleDelete)
		return
	}
	var plan roleResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !req.State.Raw.IsNull() {
		var state roleResourceModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if state.IsSystemRole.ValueBool() && !req.Plan.Raw.Equal(req.State.Raw) {
			resp.Diagnostics.AddError("System roles can't be changed",
				fmt.Sprintf("%q is defined by Google. Remove the changes, or stop managing it with a removed block.", state.Name.ValueString()))
			return
		}
		if req.Plan.Raw.Equal(req.State.Raw) {
			return
		}
		checkScopes(ctx, &resp.Diagnostics, r.client, what, workspace.OpRolePatch)
	} else {
		checkScopes(ctx, &resp.Diagnostics, r.client, what, workspace.OpRoleInsert, workspace.OpRoleGet)
	}
	r.checkPrivileges(ctx, plan.Privileges, &resp.Diagnostics)
}

// checkPrivileges fails the plan for privileges Google doesn't have.
func (r *roleResource) checkPrivileges(ctx context.Context, set types.Set, diags *diag.Diagnostics) {
	if r.client == nil || set.IsUnknown() || set.IsNull() {
		return
	}
	known, err := knownPrivileges(ctx, r.client)
	if err != nil {
		return // the apply reports the API's own error
	}
	var privs []rolePrivilegeModel
	diags.Append(set.ElementsAs(ctx, &privs, false)...)
	for _, p := range privs {
		if p.ServiceID.IsUnknown() || p.PrivilegeName.IsUnknown() {
			continue
		}
		if !known[p.ServiceID.ValueString()+"/"+p.PrivilegeName.ValueString()] {
			diags.AddAttributeError(path.Root("privileges"), "Unknown privilege",
				fmt.Sprintf("Google has no privilege %q in service %q. The googleworkspace_privileges data source lists them.",
					p.PrivilegeName.ValueString(), p.ServiceID.ValueString()))
		}
	}
}

// knownPrivileges lists every service/privilege pair, once per run.
func knownPrivileges(ctx context.Context, c *workspace.Client) (map[string]bool, error) {
	v, err := c.Memo("privileges", func() (any, error) {
		var privs []*admin.Privilege
		err := c.Call(ctx, workspace.OpPrivilegeList, workspace.Idempotent, func(ctx context.Context) error {
			r, err := c.Directory.Privileges.List(c.CustomerID).Context(ctx).Do()
			if err != nil {
				return err
			}
			privs = r.Items
			return nil
		})
		if err != nil {
			return nil, err
		}
		out := map[string]bool{}
		var walk func([]*admin.Privilege)
		walk = func(ps []*admin.Privilege) {
			for _, p := range ps {
				out[p.ServiceId+"/"+p.PrivilegeName] = true
				walk(p.ChildPrivileges)
			}
		}
		walk(privs)
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(map[string]bool), nil
}

func (r *roleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var plan roleResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Create(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	label := fmt.Sprintf("role %q", plan.Name.ValueString())
	body := plan.toAPI(ctx, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	var created *admin.Role
	err := c.Call(ctx, workspace.OpRoleInsert, workspace.Insert, func(ctx context.Context) error {
		role, err := c.Directory.Roles.Insert(c.CustomerID, body).Context(ctx).Do()
		created = role
		return err
	})
	var we *workspace.Error
	if errors.As(err, &we) && we.Ambiguous {
		// Adopt only a role that matches what was sent: anything else isn't ours.
		if role, gerr := findRoleByName(ctx, c, body.RoleName); gerr == nil && role != nil && roleReflects(role, body) {
			created, err = role, nil
		}
	}
	if err != nil {
		if workspace.IsConflict(err) {
			resp.Diagnostics.AddError("Creating "+label+" failed: the name is taken",
				importHint("googleworkspace_role", body.RoleName)+"\n\n"+explain(ctx, c, err))
			return
		}
		addAPIError(ctx, &resp.Diagnostics, c, "Creating "+label+" failed", err)
		return
	}
	id := strconv.FormatInt(created.RoleId, 10)
	final := created
	err = c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		role, err := getRole(ctx, c, id)
		if err != nil {
			return false, err
		}
		if roleReflects(role, body) {
			final = role
			return true, nil
		}
		return false, nil
	}, workspace.WriteLag())
	if errors.Is(err, workspace.ErrNotConverged) {
		notConvergedWarning(&resp.Diagnostics, label)
	} else if err != nil {
		addAPIError(ctx, &resp.Diagnostics, c, "Reading "+label+" after creating it failed", err)
	}
	resp.Diagnostics.Append(plan.fromAPI(ctx, final)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *roleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state roleResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Read(ctx, defaultReadTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var role *admin.Role
	gone, err := confirmGone(ctx, r.client, func(ctx context.Context) error {
		var err error
		role, err = getRole(ctx, r.client, state.ID.ValueString())
		return err
	})
	if gone {
		removedWarning(&resp.Diagnostics, fmt.Sprintf("Role %q", state.Name.ValueString()))
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, fmt.Sprintf("Reading role %q failed", state.Name.ValueString()), err)
		return
	}
	resp.Diagnostics.Append(state.fromAPI(ctx, role)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *roleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var plan, state roleResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Update(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	id := state.ID.ValueString()
	label := fmt.Sprintf("role %q", state.Name.ValueString())
	body := plan.toAPI(ctx, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if body.RoleDescription == "" {
		body.ForceSendFields = append(body.ForceSendFields, "RoleDescription")
	}
	err := c.Call(ctx, workspace.OpRolePatch, workspace.Idempotent, func(ctx context.Context) error {
		_, err := c.Directory.Roles.Patch(c.CustomerID, id, body).Context(ctx).Do()
		return err
	})
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, c, "Updating "+label+" failed", err)
		return
	}
	var final *admin.Role
	err = c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		role, err := getRole(ctx, c, id)
		if err != nil {
			return false, err
		}
		final = role
		return roleReflects(role, body), nil
	}, workspace.WriteLag())
	if errors.Is(err, workspace.ErrNotConverged) && final != nil {
		notConvergedWarning(&resp.Diagnostics, label)
		final.RoleName, final.RoleDescription, final.RolePrivileges = body.RoleName, body.RoleDescription, body.RolePrivileges
	} else if err != nil {
		addAPIError(ctx, &resp.Diagnostics, c, "Reading "+label+" after updating it failed", err)
		return
	}
	resp.Diagnostics.Append(plan.fromAPI(ctx, final)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *roleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state roleResourceModel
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
	err := c.Call(ctx, workspace.OpRoleDelete, workspace.Idempotent, func(ctx context.Context) error {
		return c.Directory.Roles.Delete(c.CustomerID, id).Context(ctx).Do()
	})
	if err != nil && !workspace.IsNotFound(err) {
		summary := fmt.Sprintf("Deleting role %q failed", state.Name.ValueString())
		if workspace.KindOf(err) == workspace.KindInvalid {
			resp.Diagnostics.AddError(summary, "Google doesn't delete a role that is still assigned. Remove its "+
				"assignments first.\n\n"+explain(ctx, c, err))
			return
		}
		addAPIError(ctx, &resp.Diagnostics, c, summary, err)
		return
	}
	waitGone(ctx, c, func(ctx context.Context) error { _, err := getRole(ctx, c, id); return err })
}

func (r *roleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	key := strings.TrimSpace(req.ID)
	id := key
	if !numericIDRE.MatchString(key) {
		role, err := findRoleByName(ctx, r.client, key)
		if err != nil {
			addAPIError(ctx, &resp.Diagnostics, r.client, fmt.Sprintf("Importing role %q failed", key), err)
			return
		}
		if role == nil {
			resp.Diagnostics.AddError("Role not found", fmt.Sprintf("No role is named %q. Import a role by its name or numeric ID.", key))
			return
		}
		id = strconv.FormatInt(role.RoleId, 10)
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

func getRole(ctx context.Context, c *workspace.Client, id string) (*admin.Role, error) {
	var role *admin.Role
	err := c.Call(ctx, workspace.OpRoleGet, workspace.Idempotent, func(ctx context.Context) error {
		r, err := c.Directory.Roles.Get(c.CustomerID, id).Context(ctx).Do()
		role = r
		return err
	})
	return role, err
}

func findRoleByName(ctx context.Context, c *workspace.Client, name string) (*admin.Role, error) {
	token := ""
	for {
		var page *admin.Roles
		err := c.Call(ctx, workspace.OpRoleList, workspace.Idempotent, func(ctx context.Context) error {
			call := c.Directory.Roles.List(c.CustomerID).MaxResults(100).Context(ctx)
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
		for _, role := range page.Items {
			if role.RoleName == name {
				return role, nil
			}
		}
		if token = page.NextPageToken; token == "" {
			return nil, nil
		}
	}
}

func (m *roleResourceModel) toAPI(ctx context.Context, diags *diag.Diagnostics) *admin.Role {
	var privs []rolePrivilegeModel
	diags.Append(m.Privileges.ElementsAs(ctx, &privs, false)...)
	role := &admin.Role{RoleName: m.Name.ValueString()}
	if known(m.Description) {
		role.RoleDescription = m.Description.ValueString()
	}
	for _, p := range privs {
		role.RolePrivileges = append(role.RolePrivileges, &admin.RoleRolePrivileges{
			ServiceId: p.ServiceID.ValueString(), PrivilegeName: p.PrivilegeName.ValueString(),
		})
	}
	return role
}

func (m *roleResourceModel) fromAPI(ctx context.Context, role *admin.Role) diag.Diagnostics {
	m.ID = types.StringValue(strconv.FormatInt(role.RoleId, 10))
	m.Name = types.StringValue(role.RoleName)
	m.Description = types.StringValue(role.RoleDescription)
	m.IsSystemRole = types.BoolValue(role.IsSystemRole)
	m.IsSuperAdminRole = types.BoolValue(role.IsSuperAdminRole)
	elems := make([]attr.Value, 0, len(role.RolePrivileges))
	for _, p := range role.RolePrivileges {
		elems = append(elems, types.ObjectValueMust(rolePrivilegeType.AttrTypes, map[string]attr.Value{
			"service_id": types.StringValue(p.ServiceId), "privilege_name": types.StringValue(p.PrivilegeName),
		}))
	}
	set, d := types.SetValue(rolePrivilegeType, dedupe(elems))
	m.Privileges = set
	return d
}

func roleReflects(role, body *admin.Role) bool {
	descSent := body.RoleDescription != "" || hasForceSend(body.ForceSendFields, "RoleDescription")
	if role.RoleName != body.RoleName || (descSent && role.RoleDescription != body.RoleDescription) {
		return false
	}
	key := func(ps []*admin.RoleRolePrivileges) string {
		var ks []string
		for _, p := range ps {
			ks = append(ks, p.ServiceId+"/"+p.PrivilegeName)
		}
		sort.Strings(ks)
		return strings.Join(ks, ",")
	}
	return key(role.RolePrivileges) == key(body.RolePrivileges)
}
