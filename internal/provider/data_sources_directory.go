// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/datasourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	admin "google.golang.org/api/admin/directory/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/provider/fwtypes"
	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

// dataSourceBase holds the client every data source needs.
type dataSourceBase struct {
	client *workspace.Client
}

func (d *dataSourceBase) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *dataSourceBase) readContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, defaultReadTimeout)
}

// --- googleworkspace_customer ---

// NewCustomerDataSource returns the googleworkspace_customer data source.
func NewCustomerDataSource() datasource.DataSource { return &customerDataSource{} }

type customerDataSource struct{ dataSourceBase }

type customerModel struct {
	ID             types.String        `tfsdk:"id"`
	CustomerDomain types.String        `tfsdk:"customer_domain"`
	AlternateEmail types.String        `tfsdk:"alternate_email"`
	Language       types.String        `tfsdk:"language"`
	PhoneNumber    types.String        `tfsdk:"phone_number"`
	CreationTime   types.String        `tfsdk:"creation_time"`
	PostalAddress  *postalAddressModel `tfsdk:"postal_address"`
}

type postalAddressModel struct {
	AddressLine1     types.String `tfsdk:"address_line1"`
	AddressLine2     types.String `tfsdk:"address_line2"`
	AddressLine3     types.String `tfsdk:"address_line3"`
	ContactName      types.String `tfsdk:"contact_name"`
	CountryCode      types.String `tfsdk:"country_code"`
	Locality         types.String `tfsdk:"locality"`
	OrganizationName types.String `tfsdk:"organization_name"`
	PostalCode       types.String `tfsdk:"postal_code"`
	Region           types.String `tfsdk:"region"`
}

func (d *customerDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_customer"
}

func (d *customerDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	str := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, MarkdownDescription: desc}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "The Workspace customer the provider is configured for. Needs `admin.directory.customer.readonly`.",
		Attributes: map[string]schema.Attribute{
			"id":              str("The customer ID, such as `C01abc23d`."),
			"customer_domain": str("The primary domain."),
			"alternate_email": str("The secondary contact address."),
			"language":        str("The customer's language."),
			"phone_number":    str("The contact phone number."),
			"creation_time":   str("When the customer was created, in RFC 3339 format."),
			"postal_address": schema.SingleNestedAttribute{
				Computed:            true,
				MarkdownDescription: "The customer's postal address.",
				Attributes: map[string]schema.Attribute{
					"address_line1":     str("Address line 1."),
					"address_line2":     str("Address line 2."),
					"address_line3":     str("Address line 3."),
					"contact_name":      str("Contact name."),
					"country_code":      str("ISO country code."),
					"locality":          str("Town or city."),
					"organization_name": str("Organization name."),
					"postal_code":       str("Postal code."),
					"region":            str("Region or state."),
				},
			},
		},
	}
}

func (d *customerDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !requireClient(d.client, &resp.Diagnostics) {
		return
	}
	ctx, cancel := d.readContext(ctx)
	defer cancel()
	c := d.client
	var cust *admin.Customer
	err := c.Call(ctx, workspace.OpCustomerGet, workspace.Idempotent, func(ctx context.Context) error {
		r, err := c.Directory.Customers.Get(c.CustomerID).Context(ctx).Do()
		cust = r
		return err
	})
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, c, "Reading customer "+c.CustomerID+" failed", err)
		return
	}
	m := customerModel{
		ID:             types.StringValue(cust.Id),
		CustomerDomain: types.StringValue(cust.CustomerDomain),
		AlternateEmail: types.StringValue(cust.AlternateEmail),
		Language:       types.StringValue(cust.Language),
		PhoneNumber:    types.StringValue(cust.PhoneNumber),
		CreationTime:   types.StringValue(cust.CustomerCreationTime),
	}
	if a := cust.PostalAddress; a != nil {
		m.PostalAddress = &postalAddressModel{
			AddressLine1: types.StringValue(a.AddressLine1), AddressLine2: types.StringValue(a.AddressLine2),
			AddressLine3: types.StringValue(a.AddressLine3), ContactName: types.StringValue(a.ContactName),
			CountryCode: types.StringValue(a.CountryCode), Locality: types.StringValue(a.Locality),
			OrganizationName: types.StringValue(a.OrganizationName), PostalCode: types.StringValue(a.PostalCode),
			Region: types.StringValue(a.Region),
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// --- googleworkspace_org_unit ---

// NewOrgUnitDataSource returns the googleworkspace_org_unit data source.
func NewOrgUnitDataSource() datasource.DataSource { return &orgUnitDataSource{} }

type orgUnitDataSource struct{ dataSourceBase }

type orgUnitDataModel struct {
	ID                types.String `tfsdk:"id"`
	Name              types.String `tfsdk:"name"`
	Description       types.String `tfsdk:"description"`
	OrgUnitPath       types.String `tfsdk:"org_unit_path"`
	OrgUnitID         types.String `tfsdk:"org_unit_id"`
	ParentOrgUnitPath types.String `tfsdk:"parent_org_unit_path"`
	ParentOrgUnitID   types.String `tfsdk:"parent_org_unit_id"`
}

func (d *orgUnitDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_org_unit"
}

func (d *orgUnitDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Looks up one organizational unit by path (including the root, `/`) or ID. Needs `admin.directory.orgunit.readonly`.",
		Attributes: map[string]schema.Attribute{
			"org_unit_path": schema.StringAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "The OU's path, such as `/engineering`. Exactly one of `org_unit_path` and `org_unit_id` must be set.",
				Validators:          []validator.String{stringvalidator.RegexMatches(absolutePathRE, "must start with \"/\"")},
			},
			"org_unit_id": schema.StringAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "The OU's ID, with or without the `id:` prefix.",
			},
			"id":                   schema.StringAttribute{Computed: true, MarkdownDescription: "The OU's ID, in the `id:XXXX` form."},
			"name":                 schema.StringAttribute{Computed: true, MarkdownDescription: "The OU's name."},
			"description":          schema.StringAttribute{Computed: true, MarkdownDescription: "Description."},
			"parent_org_unit_path": schema.StringAttribute{Computed: true, MarkdownDescription: "The parent's path; empty for the root."},
			"parent_org_unit_id":   schema.StringAttribute{Computed: true, MarkdownDescription: "The parent's ID; empty for the root."},
		},
	}
}

func (d *orgUnitDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{
		datasourcevalidator.ExactlyOneOf(path.MatchRoot("org_unit_path"), path.MatchRoot("org_unit_id")),
	}
}

func (d *orgUnitDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !requireClient(d.client, &resp.Diagnostics) {
		return
	}
	var m orgUnitDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := d.readContext(ctx)
	defer cancel()
	var ou *admin.OrgUnit
	var err error
	key := m.OrgUnitPath.ValueString()
	if !m.OrgUnitPath.IsNull() {
		ou, err = getOrgUnitByPath(ctx, d.client, key)
	} else {
		key = withIDPrefix(m.OrgUnitID.ValueString())
		ou, err = getOrgUnit(ctx, d.client, key)
	}
	if err != nil {
		summary := fmt.Sprintf("Reading org unit %q failed", key)
		if workspace.IsNotFound(err) {
			summary = fmt.Sprintf("Org unit %q not found", key)
		}
		addAPIError(ctx, &resp.Diagnostics, d.client, summary, err)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, orgUnitData(ou))...)
}

func orgUnitData(ou *admin.OrgUnit) *orgUnitDataModel {
	parent := ""
	if ou.ParentOrgUnitPath != "" || ou.ParentOrgUnitId != "" {
		parent = fwtypes.NormalizeOrgUnitPath(ou.ParentOrgUnitPath)
	}
	return &orgUnitDataModel{
		ID:                types.StringValue(withIDPrefix(ou.OrgUnitId)),
		OrgUnitID:         types.StringValue(withIDPrefix(ou.OrgUnitId)),
		Name:              types.StringValue(ou.Name),
		Description:       types.StringValue(ou.Description),
		OrgUnitPath:       types.StringValue(fwtypes.NormalizeOrgUnitPath(ou.OrgUnitPath)),
		ParentOrgUnitPath: types.StringValue(parent),
		ParentOrgUnitID:   types.StringValue(withIDPrefix(ou.ParentOrgUnitId)),
	}
}

// --- googleworkspace_org_units ---

// NewOrgUnitsDataSource returns the googleworkspace_org_units data source.
func NewOrgUnitsDataSource() datasource.DataSource { return &orgUnitsDataSource{} }

type orgUnitsDataSource struct{ dataSourceBase }

type orgUnitsModel struct {
	ID                types.String       `tfsdk:"id"`
	ParentOrgUnitPath types.String       `tfsdk:"parent_org_unit_path"`
	ParentOrgUnitID   types.String       `tfsdk:"parent_org_unit_id"`
	Type              types.String       `tfsdk:"type"`
	OrgUnits          []orgUnitListModel `tfsdk:"org_units"`
}

type orgUnitListModel struct {
	OrgUnitID         types.String `tfsdk:"org_unit_id"`
	OrgUnitPath       types.String `tfsdk:"org_unit_path"`
	Name              types.String `tfsdk:"name"`
	Description       types.String `tfsdk:"description"`
	ParentOrgUnitID   types.String `tfsdk:"parent_org_unit_id"`
	ParentOrgUnitPath types.String `tfsdk:"parent_org_unit_path"`
}

var orgUnitListTypes = map[string]string{"children": "children", "all": "all", "all_including_parent": "allIncludingParent"}

func (d *orgUnitsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_org_units"
}

func (d *orgUnitsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	str := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{Computed: true, MarkdownDescription: desc}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists organizational units under a parent, sorted by path. Needs `admin.directory.orgunit.readonly`.",
		Attributes: map[string]schema.Attribute{
			"id": str("The parent and type the list was read for."),
			"parent_org_unit_path": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "List under this path. Defaults to the root. Conflicts with `parent_org_unit_id`.",
				Validators:          []validator.String{stringvalidator.RegexMatches(absolutePathRE, "must start with \"/\"")},
			},
			"parent_org_unit_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "List under this OU ID.",
			},
			"type": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "`children` (Google's default: direct children only), `all` (every descendant) or " +
					"`all_including_parent` (the parent too).",
				Validators: []validator.String{stringvalidator.OneOf("children", "all", "all_including_parent")},
			},
			"org_units": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "The org units, sorted by path.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"org_unit_id":          str("ID, in the `id:XXXX` form."),
					"org_unit_path":        str("Full path."),
					"name":                 str("Name."),
					"description":          str("Description."),
					"parent_org_unit_id":   str("Parent ID."),
					"parent_org_unit_path": str("Parent path."),
				}},
			},
		},
	}
}

func (d *orgUnitsDataSource) ConfigValidators(context.Context) []datasource.ConfigValidator {
	return []datasource.ConfigValidator{
		datasourcevalidator.Conflicting(path.MatchRoot("parent_org_unit_path"), path.MatchRoot("parent_org_unit_id")),
	}
}

func (d *orgUnitsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !requireClient(d.client, &resp.Diagnostics) {
		return
	}
	var m orgUnitsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := d.readContext(ctx)
	defer cancel()
	parent := ""
	switch {
	case !m.ParentOrgUnitID.IsNull():
		parent = withIDPrefix(m.ParentOrgUnitID.ValueString())
	case !m.ParentOrgUnitPath.IsNull() && fwtypes.NormalizeOrgUnitPath(m.ParentOrgUnitPath.ValueString()) != "/":
		parent = strings.TrimPrefix(fwtypes.NormalizeOrgUnitPath(m.ParentOrgUnitPath.ValueString()), "/")
	}
	typ := orgUnitListTypes[m.Type.ValueString()]
	ous, err := listOrgUnits(ctx, d.client, parent, typ)
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, d.client, "Listing org units failed", err)
		return
	}
	sort.Slice(ous, func(i, j int) bool { return ous[i].OrgUnitPath < ous[j].OrgUnitPath })
	m.OrgUnits = make([]orgUnitListModel, 0, len(ous))
	for _, ou := range ous {
		v := orgUnitData(ou)
		m.OrgUnits = append(m.OrgUnits, orgUnitListModel{
			OrgUnitID: v.OrgUnitID, OrgUnitPath: v.OrgUnitPath, Name: v.Name, Description: v.Description,
			ParentOrgUnitID: v.ParentOrgUnitID, ParentOrgUnitPath: v.ParentOrgUnitPath,
		})
	}
	m.ID = types.StringValue(fmt.Sprintf("%s:%s", "/"+parent, m.Type.ValueString()))
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// --- googleworkspace_domain ---

// NewDomainDataSource returns the googleworkspace_domain data source.
func NewDomainDataSource() datasource.DataSource { return &domainDataSource{} }

type domainDataSource struct{ dataSourceBase }

type domainDataModel struct {
	ID            types.String `tfsdk:"id"`
	DomainName    types.String `tfsdk:"domain_name"`
	Verified      types.Bool   `tfsdk:"verified"`
	IsPrimary     types.Bool   `tfsdk:"is_primary"`
	CreationTime  types.Int64  `tfsdk:"creation_time"`
	DomainAliases types.Set    `tfsdk:"domain_aliases"`
}

func (d *domainDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_domain"
}

func (d *domainDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Looks up a domain by name. Needs `admin.directory.domain.readonly`.",
		Attributes: map[string]schema.Attribute{
			"domain_name": schema.StringAttribute{
				Required: true, MarkdownDescription: "The domain name.",
				Validators: []validator.String{stringvalidator.RegexMatches(domainRE, "must be a domain name")},
			},
			"id":             schema.StringAttribute{Computed: true, MarkdownDescription: "The domain name."},
			"verified":       schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether Google has verified the domain."},
			"is_primary":     schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether this is the primary domain."},
			"creation_time":  schema.Int64Attribute{Computed: true, MarkdownDescription: "When the domain was added, in milliseconds since the Unix epoch."},
			"domain_aliases": schema.SetAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Names of the domain's aliases."},
		},
	}
}

func (d *domainDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !requireClient(d.client, &resp.Diagnostics) {
		return
	}
	var m domainDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := d.readContext(ctx)
	defer cancel()
	name := m.DomainName.ValueString()
	dom, err := getDomain(ctx, d.client, name)
	if err != nil {
		summary := fmt.Sprintf("Reading domain %q failed", name)
		if workspace.IsNotFound(err) {
			summary = fmt.Sprintf("Domain %q not found", name)
		}
		addAPIError(ctx, &resp.Diagnostics, d.client, summary, err)
		return
	}
	var rm domainModel
	resp.Diagnostics.Append(rm.fromAPI(ctx, dom)...)
	m.ID, m.Verified, m.IsPrimary, m.CreationTime, m.DomainAliases = rm.ID, rm.Verified, rm.IsPrimary, rm.CreationTime, rm.DomainAliases
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
