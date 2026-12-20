// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"sort"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/boolvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	admin "google.golang.org/api/admin/directory/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

const roleScopeNote = " Needs `admin.directory.rolemanagement.readonly`."

// --- googleworkspace_privileges ---

// NewPrivilegesDataSource returns the googleworkspace_privileges data source.
func NewPrivilegesDataSource() datasource.DataSource { return &privilegesDataSource{} }

type privilegesDataSource struct{ dataSourceBase }

type privilegesModel struct {
	ID    types.String     `tfsdk:"id"`
	Items []privilegeModel `tfsdk:"items"`
}

type privilegeModel struct {
	ServiceID           types.String `tfsdk:"service_id"`
	ServiceName         types.String `tfsdk:"service_name"`
	PrivilegeName       types.String `tfsdk:"privilege_name"`
	IsOrgUnitScopable   types.Bool   `tfsdk:"is_org_unit_scopable"`
	ParentPrivilegeName types.String `tfsdk:"parent_privilege_name"`
}

func (d *privilegesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_privileges"
}

func (d *privilegesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	str := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, MarkdownDescription: desc}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Every admin privilege the customer can grant, with the tree flattened." + roleScopeNote,
		Attributes: map[string]schema.Attribute{
			"id": str("The customer ID the list was read for."),
			"items": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "The privileges, sorted by service and name.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"service_id":            str("ID of the service the privilege belongs to."),
					"service_name":          str("Name of the service."),
					"privilege_name":        str("Name of the privilege."),
					"is_org_unit_scopable":  schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the privilege can be limited to an org unit."},
					"parent_privilege_name": str("The privilege this one is nested under; empty at the top level."),
				}},
			},
		},
	}
}

func (d *privilegesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !requireClient(d.client, &resp.Diagnostics) {
		return
	}
	ctx, cancel := d.readContext(ctx)
	defer cancel()
	c := d.client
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
		addAPIError(ctx, &resp.Diagnostics, c, "Listing admin privileges failed", err)
		return
	}
	var items []privilegeModel
	seen := map[string]bool{}
	var walk func(ps []*admin.Privilege, parent string)
	walk = func(ps []*admin.Privilege, parent string) {
		for _, p := range ps {
			key := p.ServiceId + "/" + p.PrivilegeName + "/" + parent
			if !seen[key] {
				seen[key] = true
				items = append(items, privilegeModel{
					ServiceID: types.StringValue(p.ServiceId), ServiceName: types.StringValue(p.ServiceName),
					PrivilegeName: types.StringValue(p.PrivilegeName), IsOrgUnitScopable: types.BoolValue(p.IsOuScopable),
					ParentPrivilegeName: types.StringValue(parent),
				})
			}
			walk(p.ChildPrivileges, p.PrivilegeName)
		}
	}
	walk(privs, "")
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.ServiceName.ValueString() != b.ServiceName.ValueString() {
			return a.ServiceName.ValueString() < b.ServiceName.ValueString()
		}
		return a.PrivilegeName.ValueString() < b.PrivilegeName.ValueString()
	})
	m := privilegesModel{ID: types.StringValue(c.CustomerID), Items: items}
	if m.Items == nil {
		m.Items = []privilegeModel{}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// --- googleworkspace_roles ---

// NewRolesDataSource returns the googleworkspace_roles data source.
func NewRolesDataSource() datasource.DataSource { return &rolesDataSource{} }

type rolesDataSource struct{ dataSourceBase }

type rolesModel struct {
	ID    types.String `tfsdk:"id"`
	Roles []roleModel  `tfsdk:"roles"`
}

type roleModel struct {
	ID               types.String `tfsdk:"id"`
	Name             types.String `tfsdk:"name"`
	Description      types.String `tfsdk:"description"`
	IsSystemRole     types.Bool   `tfsdk:"is_system_role"`
	IsSuperAdminRole types.Bool   `tfsdk:"is_super_admin_role"`
	Privileges       types.Set    `tfsdk:"privileges"`
}

var rolePrivilegeType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"service_id":     types.StringType,
	"privilege_name": types.StringType,
}}

func (d *rolesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_roles"
}

func (d *rolesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	str := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, MarkdownDescription: desc}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Every admin role, system and custom." + roleScopeNote,
		Attributes: map[string]schema.Attribute{
			"id": str("The customer ID the list was read for."),
			"roles": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "The roles, sorted by name.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":                  str("Role ID."),
					"name":                str("Role name."),
					"description":         str("Role description."),
					"is_system_role":      schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether Google defines the role."},
					"is_super_admin_role": schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether the role is Super Admin."},
					"privileges": schema.SetNestedAttribute{
						Computed:            true,
						MarkdownDescription: "The role's privileges.",
						NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
							"service_id":     str("Service ID."),
							"privilege_name": str("Privilege name."),
						}},
					},
				}},
			},
		},
	}
}

func (d *rolesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !requireClient(d.client, &resp.Diagnostics) {
		return
	}
	ctx, cancel := d.readContext(ctx)
	defer cancel()
	c := d.client
	var all []*admin.Role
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
			addAPIError(ctx, &resp.Diagnostics, c, "Listing admin roles failed", err)
			return
		}
		all = append(all, page.Items...)
		if token = page.NextPageToken; token == "" {
			break
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].RoleName < all[j].RoleName })
	m := rolesModel{ID: types.StringValue(c.CustomerID), Roles: []roleModel{}}
	for _, r := range all {
		privs := make([]attr.Value, 0, len(r.RolePrivileges))
		for _, p := range r.RolePrivileges {
			privs = append(privs, types.ObjectValueMust(rolePrivilegeType.AttrTypes, map[string]attr.Value{
				"service_id": types.StringValue(p.ServiceId), "privilege_name": types.StringValue(p.PrivilegeName),
			}))
		}
		set, d := types.SetValue(rolePrivilegeType, dedupe(privs))
		resp.Diagnostics.Append(d...)
		m.Roles = append(m.Roles, roleModel{
			ID: types.StringValue(strconv.FormatInt(r.RoleId, 10)), Name: types.StringValue(r.RoleName),
			Description: types.StringValue(r.RoleDescription), IsSystemRole: types.BoolValue(r.IsSystemRole),
			IsSuperAdminRole: types.BoolValue(r.IsSuperAdminRole), Privileges: set,
		})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

func dedupe(vals []attr.Value) []attr.Value {
	var out []attr.Value
	for _, v := range vals {
		dup := false
		for _, o := range out {
			if o.Equal(v) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, v)
		}
	}
	return out
}

// --- googleworkspace_role_assignments ---

// NewRoleAssignmentsDataSource returns the googleworkspace_role_assignments data source.
func NewRoleAssignmentsDataSource() datasource.DataSource { return &roleAssignmentsDataSource{} }

type roleAssignmentsDataSource struct{ dataSourceBase }

type roleAssignmentsModel struct {
	ID              types.String          `tfsdk:"id"`
	RoleID          types.String          `tfsdk:"role_id"`
	UserKey         types.String          `tfsdk:"user_key"`
	IncludeIndirect types.Bool            `tfsdk:"include_indirect"`
	RoleAssignments []roleAssignmentModel `tfsdk:"role_assignments"`
}

type roleAssignmentModel struct {
	ID           types.String `tfsdk:"id"`
	RoleID       types.String `tfsdk:"role_id"`
	AssignedTo   types.String `tfsdk:"assigned_to"`
	AssigneeType types.String `tfsdk:"assignee_type"`
	ScopeType    types.String `tfsdk:"scope_type"`
	OrgUnitID    types.String `tfsdk:"org_unit_id"`
	Condition    types.String `tfsdk:"condition"`
}

func (d *roleAssignmentsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_role_assignments"
}

func (d *roleAssignmentsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	str := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, MarkdownDescription: desc}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Admin role assignments, optionally filtered by role or by user." + roleScopeNote,
		Attributes: map[string]schema.Attribute{
			"id":      str("The filters the list was read with."),
			"role_id": schema.StringAttribute{Optional: true, MarkdownDescription: "Only assignments of this role ID."},
			"user_key": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Only assignments to this user, by email or ID.",
			},
			"include_indirect": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Also return assignments the user gets through group membership. Needs `user_key`.",
				Validators:          []validator.Bool{boolvalidator.AlsoRequires(path.MatchRoot("user_key"))},
			},
			"role_assignments": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "The assignments, sorted by role ID and assignee.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":            str("Assignment ID."),
					"role_id":       str("Role ID."),
					"assigned_to":   str("Unique ID of the user, group or service account."),
					"assignee_type": str("`USER` or `GROUP`."),
					"scope_type":    str("`CUSTOMER` or `ORG_UNIT`."),
					"org_unit_id":   str("For `ORG_UNIT` scope, the org unit ID without the `id:` prefix."),
					"condition":     str("The assignment's condition, if any."),
				}},
			},
		},
	}
}

func (d *roleAssignmentsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !requireClient(d.client, &resp.Diagnostics) {
		return
	}
	var m roleAssignmentsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := d.readContext(ctx)
	defer cancel()
	c := d.client
	var all []*admin.RoleAssignment
	token := ""
	// Google can return empty pages that still carry a token, so paging
	// stops only when the token runs out.
	for {
		var page *admin.RoleAssignments
		err := c.Call(ctx, workspace.OpRoleAssignmentList, workspace.Idempotent, func(ctx context.Context) error {
			call := c.Directory.RoleAssignments.List(c.CustomerID).MaxResults(200).Context(ctx)
			if v := m.RoleID.ValueString(); v != "" {
				call = call.RoleId(v)
			}
			if v := m.UserKey.ValueString(); v != "" {
				call = call.UserKey(v)
			}
			if m.IncludeIndirect.ValueBool() {
				call = call.IncludeIndirectRoleAssignments(true)
			}
			if token != "" {
				call = call.PageToken(token)
			}
			r, err := call.Do()
			page = r
			return err
		})
		if err != nil {
			addAPIError(ctx, &resp.Diagnostics, c, "Listing admin role assignments failed", err)
			return
		}
		all = append(all, page.Items...)
		if token = page.NextPageToken; token == "" {
			break
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].RoleId != all[j].RoleId {
			return all[i].RoleId < all[j].RoleId
		}
		return all[i].AssignedTo < all[j].AssignedTo
	})
	m.RoleAssignments = make([]roleAssignmentModel, 0, len(all))
	for _, a := range all {
		m.RoleAssignments = append(m.RoleAssignments, roleAssignmentModel{
			ID: types.StringValue(strconv.FormatInt(a.RoleAssignmentId, 10)), RoleID: types.StringValue(strconv.FormatInt(a.RoleId, 10)),
			AssignedTo: types.StringValue(a.AssignedTo), AssigneeType: types.StringValue(a.AssigneeType),
			ScopeType: types.StringValue(a.ScopeType), OrgUnitID: types.StringValue(a.OrgUnitId), Condition: types.StringValue(a.Condition),
		})
	}
	m.ID = types.StringValue(fmt.Sprintf("role_id=%s;user_key=%s", m.RoleID.ValueString(), m.UserKey.ValueString()))
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
