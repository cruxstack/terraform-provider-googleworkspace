// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	admin "google.golang.org/api/admin/directory/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

// --- googleworkspace_group ---

// NewGroupDataSource returns the googleworkspace_group data source.
func NewGroupDataSource() datasource.DataSource { return &groupDataSource{} }

type groupDataSource struct{ dataSourceBase }

type groupDataModel struct {
	ID                   types.String `tfsdk:"id"`
	Email                types.String `tfsdk:"email"`
	IncludeSecurityLabel types.Bool   `tfsdk:"include_security_label"`
	Name                 types.String `tfsdk:"name"`
	Description          types.String `tfsdk:"description"`
	Aliases              types.Set    `tfsdk:"aliases"`
	NonEditableAliases   types.Set    `tfsdk:"non_editable_aliases"`
	AdminCreated         types.Bool   `tfsdk:"admin_created"`
	DirectMembersCount   types.Int64  `tfsdk:"direct_members_count"`
	SecurityGroup        types.Bool   `tfsdk:"security_group"`
}

func (d *groupDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group"
}

func (d *groupDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Looks up a group by email, alias or ID. Needs `admin.directory.group.readonly`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "The group ID. Exactly one of `id` and `email` must be set.",
			},
			"email": schema.StringAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "The group's address or one of its aliases. Returns the primary address.",
			},
			"include_security_label": schema.BoolAttribute{
				Optional: true,
				MarkdownDescription: "Also read Google's security label into `security_group`. Needs " +
					"`cloud-identity.groups.readonly` and the Cloud Identity API enabled for the OAuth client's project.",
			},
			"name":                 schema.StringAttribute{Computed: true, MarkdownDescription: "Display name."},
			"description":          schema.StringAttribute{Computed: true, MarkdownDescription: "Description."},
			"aliases":              schema.SetAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Editable aliases."},
			"non_editable_aliases": schema.SetAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Aliases outside the primary domain and its subdomains."},
			"admin_created":        schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether an administrator created the group."},
			"direct_members_count": schema.Int64Attribute{Computed: true, MarkdownDescription: "Number of direct members."},
			"security_group": schema.BoolAttribute{
				Computed:            true,
				MarkdownDescription: "Whether the group is a security group. Null unless `include_security_label` is true.",
			},
		},
	}
}

func (d *groupDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{datasourcevalidator.ExactlyOneOf(path.MatchRoot("id"), path.MatchRoot("email"))}
}

func (d *groupDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !requireClient(d.client, &resp.Diagnostics) {
		return
	}
	var m groupDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := d.readContext(ctx)
	defer cancel()
	key := m.ID.ValueString()
	if key == "" {
		key = m.Email.ValueString()
	}
	g, err := getGroup(ctx, d.client, key)
	if err != nil {
		summary := fmt.Sprintf("Reading group %q failed", key)
		if workspace.IsNotFound(err) {
			summary = fmt.Sprintf("Group %q not found", key)
		}
		addAPIError(ctx, &resp.Diagnostics, d.client, summary, err)
		return
	}
	m.ID = types.StringValue(g.Id)
	m.Email = types.StringValue(strings.ToLower(g.Email))
	m.Name = types.StringValue(g.Name)
	m.Description = types.StringValue(g.Description)
	m.Aliases, _ = types.SetValueFrom(ctx, types.StringType, lowerSlice(g.Aliases))
	m.NonEditableAliases, _ = types.SetValueFrom(ctx, types.StringType, lowerSlice(g.NonEditableAliases))
	m.AdminCreated = types.BoolValue(g.AdminCreated)
	m.DirectMembersCount = types.Int64Value(g.DirectMembersCount)
	m.SecurityGroup = types.BoolNull()
	if m.IncludeSecurityLabel.ValueBool() {
		labelled, err := hasSecurityLabel(ctx, d.client, g.Email)
		if err != nil {
			addAPIError(ctx, &resp.Diagnostics, d.client, "Reading the security label of group "+g.Email+" failed", err)
			return
		}
		m.SecurityGroup = types.BoolValue(labelled)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// --- googleworkspace_groups ---

// NewGroupsDataSource returns the googleworkspace_groups data source.
func NewGroupsDataSource() datasource.DataSource { return &groupsDataSource{} }

type groupsDataSource struct{ dataSourceBase }

type groupsModel struct {
	ID     types.String     `tfsdk:"id"`
	Domain types.String     `tfsdk:"domain"`
	Query  types.String     `tfsdk:"query"`
	Groups []groupListModel `tfsdk:"groups"`
}

type groupListModel struct {
	ID                 types.String `tfsdk:"id"`
	Email              types.String `tfsdk:"email"`
	Name               types.String `tfsdk:"name"`
	Description        types.String `tfsdk:"description"`
	Aliases            types.Set    `tfsdk:"aliases"`
	NonEditableAliases types.Set    `tfsdk:"non_editable_aliases"`
	AdminCreated       types.Bool   `tfsdk:"admin_created"`
	DirectMembersCount types.Int64  `tfsdk:"direct_members_count"`
}

func (d *groupsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_groups"
}

func (d *groupsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	str := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, MarkdownDescription: desc}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists groups, sorted by email. Google's search results can lag behind changes by up to " +
			"36 hours, so don't rely on this right after creating a group. Needs `admin.directory.group.readonly`.",
		Attributes: map[string]schema.Attribute{
			"id":     str("The filters the list was read with."),
			"domain": schema.StringAttribute{Optional: true, MarkdownDescription: "Only groups in this domain. Defaults to every domain of the customer."},
			"query": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "A Directory API search query, such as `email:eng*`. See Google's " +
					"[group search guide](https://developers.google.com/workspace/admin/directory/v1/guides/search-groups).",
			},
			"groups": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "The groups.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":                   str("Group ID."),
					"email":                str("Primary address."),
					"name":                 str("Display name."),
					"description":          str("Description."),
					"aliases":              schema.SetAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Editable aliases."},
					"non_editable_aliases": schema.SetAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Non-editable aliases."},
					"admin_created":        schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether an administrator created the group."},
					"direct_members_count": schema.Int64Attribute{Computed: true, MarkdownDescription: "Number of direct members."},
				}},
			},
		},
	}
}

func (d *groupsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !requireClient(d.client, &resp.Diagnostics) {
		return
	}
	var m groupsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := d.readContext(ctx)
	defer cancel()
	c := d.client
	var all []*admin.Group
	token := ""
	for {
		var page *admin.Groups
		err := c.Call(ctx, workspace.OpGroupList, workspace.Idempotent, func(ctx context.Context) error {
			call := c.Directory.Groups.List().MaxResults(200).Context(ctx)
			if m.Domain.ValueString() != "" {
				call = call.Domain(m.Domain.ValueString())
			} else {
				call = call.Customer(c.CustomerID)
			}
			if m.Query.ValueString() != "" {
				call = call.Query(m.Query.ValueString())
			}
			if token != "" {
				call = call.PageToken(token)
			}
			r, err := call.Do()
			page = r
			return err
		})
		if err != nil {
			addAPIError(ctx, &resp.Diagnostics, c, "Listing groups failed", err)
			return
		}
		all = append(all, page.Groups...)
		if token = page.NextPageToken; token == "" {
			break
		}
	}
	sort.Slice(all, func(i, j int) bool { return strings.ToLower(all[i].Email) < strings.ToLower(all[j].Email) })
	m.Groups = make([]groupListModel, 0, len(all))
	for _, g := range all {
		aliases, _ := types.SetValueFrom(ctx, types.StringType, lowerSlice(g.Aliases))
		ne, _ := types.SetValueFrom(ctx, types.StringType, lowerSlice(g.NonEditableAliases))
		m.Groups = append(m.Groups, groupListModel{
			ID: types.StringValue(g.Id), Email: types.StringValue(strings.ToLower(g.Email)), Name: types.StringValue(g.Name),
			Description: types.StringValue(g.Description), Aliases: aliases, NonEditableAliases: ne,
			AdminCreated: types.BoolValue(g.AdminCreated), DirectMembersCount: types.Int64Value(g.DirectMembersCount),
		})
	}
	m.ID = types.StringValue(fmt.Sprintf("domain=%s;query=%s", m.Domain.ValueString(), m.Query.ValueString()))
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
