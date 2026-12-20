// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	admin "google.golang.org/api/admin/directory/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

var (
	_ resource.ResourceWithConfigure      = &schemaResource{}
	_ resource.ResourceWithImportState    = &schemaResource{}
	_ resource.ResourceWithModifyPlan     = &schemaResource{}
	_ resource.ResourceWithValidateConfig = &schemaResource{}
)

var (
	schemaNameRE      = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	schemaFieldTypes  = []string{"BOOL", "DATE", "DOUBLE", "EMAIL", "INT64", "PHONE", "STRING"}
	readAccessTypes   = []string{"ALL_DOMAIN_USERS", "ADMINS_AND_SELF"}
	numericFieldTypes = map[string]bool{"INT64": true, "DOUBLE": true}
)

// NewSchemaResource returns the googleworkspace_schema resource.
func NewSchemaResource() resource.Resource { return &schemaResource{} }

type schemaResource struct {
	client *workspace.Client
}

type schemaModel struct {
	ID          types.String   `tfsdk:"id"`
	SchemaID    types.String   `tfsdk:"schema_id"`
	SchemaName  types.String   `tfsdk:"schema_name"`
	DisplayName types.String   `tfsdk:"display_name"`
	Fields      types.List     `tfsdk:"fields"`
	Timeouts    timeouts.Value `tfsdk:"timeouts"`
}

type schemaFieldModel struct {
	FieldName           types.String `tfsdk:"field_name"`
	FieldType           types.String `tfsdk:"field_type"`
	DisplayName         types.String `tfsdk:"display_name"`
	MultiValued         types.Bool   `tfsdk:"multi_valued"`
	Indexed             types.Bool   `tfsdk:"indexed"`
	ReadAccessType      types.String `tfsdk:"read_access_type"`
	NumericIndexingSpec types.List   `tfsdk:"numeric_indexing_spec"`
	FieldID             types.String `tfsdk:"field_id"`
}

type numericSpecModel struct {
	MinValue types.Float64 `tfsdk:"min_value"`
	MaxValue types.Float64 `tfsdk:"max_value"`
}

var (
	numericSpecType = types.ObjectType{AttrTypes: map[string]attr.Type{
		"min_value": types.Float64Type,
		"max_value": types.Float64Type,
	}}
	schemaFieldType = types.ObjectType{AttrTypes: map[string]attr.Type{
		"field_name":            types.StringType,
		"field_type":            types.StringType,
		"display_name":          types.StringType,
		"multi_valued":          types.BoolType,
		"indexed":               types.BoolType,
		"read_access_type":      types.StringType,
		"numeric_indexing_spec": types.ListType{ElemType: numericSpecType},
		"field_id":              types.StringType,
	}}
)

func (r *schemaResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_schema"
}

func (r *schemaResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	nameValidators := []validator.String{
		stringvalidator.LengthBetween(1, 255),
		stringvalidator.RegexMatches(schemaNameRE, "may contain only letters, digits, \"_\" and \"-\""),
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A custom user schema (custom attributes). `fields` is authoritative and kept in the order " +
			"written; Google's own ordering never shows as a diff, because fields are matched by name. Nothing inside " +
			"`fields` replaces the schema: changes Google forbids (a field's type, multi-valued back to single-valued) " +
			"fail at plan time.\n\nDeleting a schema erases every user's values in it. Consider `prevent_destroy`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The schema ID.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"schema_id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The schema ID.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"schema_name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The schema name. Google can't rename a schema, so changing it replaces the schema.",
				Validators:          nameValidators,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"display_name": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Display name. Google requires one, so `schema_name` is sent when it's omitted on create.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
		Blocks: map[string]schema.Block{
			"fields": schema.ListNestedBlock{
				MarkdownDescription: "The schema's fields. Fields not listed are removed from the schema.",
				Validators:          []validator.List{listvalidator.SizeAtLeast(1)},
				NestedObject: schema.NestedBlockObject{
					Attributes: map[string]schema.Attribute{
						"field_name": schema.StringAttribute{
							Required:            true,
							MarkdownDescription: "The field name. Google can't rename a field: a new name removes the old field and adds a new one.",
							Validators:          nameValidators,
						},
						"field_type": schema.StringAttribute{
							Required:            true,
							MarkdownDescription: "One of `" + strings.Join(schemaFieldTypes, "`, `") + "`. Can't change after creation.",
							Validators:          []validator.String{stringvalidator.OneOf(schemaFieldTypes...)},
						},
						"display_name": schema.StringAttribute{
							Optional:            true,
							Computed:            true,
							MarkdownDescription: "Display name. Google requires one, so `field_name` is sent when it's omitted on create.",
						},
						"multi_valued": schema.BoolAttribute{
							Optional:            true,
							Computed:            true,
							MarkdownDescription: "Whether the field holds a list of values. Google's default is `false`. Can't go from `true` back to `false`.",
						},
						"indexed": schema.BoolAttribute{
							Optional:            true,
							Computed:            true,
							MarkdownDescription: "Whether the field is searchable. Google's default is `true`.",
						},
						"read_access_type": schema.StringAttribute{
							Optional:            true,
							Computed:            true,
							MarkdownDescription: "`ALL_DOMAIN_USERS` (Google's default) or `ADMINS_AND_SELF`. Google says a change can take up to 24 hours to apply.",
							Validators:          []validator.String{stringvalidator.OneOf(readAccessTypes...)},
						},
						"field_id": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "The field ID.",
						},
					},
					Blocks: map[string]schema.Block{
						"numeric_indexing_spec": schema.ListNestedBlock{
							MarkdownDescription: "Enables range queries on an `INT64` or `DOUBLE` field. Google treats the bounds as hints, not limits.",
							Validators:          []validator.List{listvalidator.SizeAtMost(1)},
							NestedObject: schema.NestedBlockObject{
								Attributes: map[string]schema.Attribute{
									"min_value": schema.Float64Attribute{Optional: true, MarkdownDescription: "Lower bound."},
									"max_value": schema.Float64Attribute{Optional: true, MarkdownDescription: "Upper bound."},
								},
							},
						},
					},
				},
			},
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Read: true, Update: true, Delete: true}),
		},
	}
}

func (r *schemaResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *schemaResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m schemaModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	fields, ok := fieldsOf(ctx, m.Fields, &resp.Diagnostics)
	if !ok {
		return
	}
	seen := map[string]bool{}
	for i, f := range fields {
		p := path.Root("fields").AtListIndex(i)
		if f.FieldName.IsUnknown() || f.FieldName.IsNull() {
			continue
		}
		key := strings.ToLower(f.FieldName.ValueString())
		if seen[key] {
			resp.Diagnostics.AddAttributeError(p.AtName("field_name"), "Duplicate field name",
				fmt.Sprintf("The field %q is listed more than once.", f.FieldName.ValueString()))
		}
		seen[key] = true
		if !f.FieldType.IsUnknown() && !numericFieldTypes[f.FieldType.ValueString()] &&
			!f.NumericIndexingSpec.IsNull() && !f.NumericIndexingSpec.IsUnknown() && len(f.NumericIndexingSpec.Elements()) > 0 {
			resp.Diagnostics.AddAttributeError(p.AtName("numeric_indexing_spec"), "numeric_indexing_spec needs a numeric field",
				fmt.Sprintf("The field %q is of type %s; numeric_indexing_spec only applies to INT64 and DOUBLE.",
					f.FieldName.ValueString(), f.FieldType.ValueString()))
		}
	}
}

func (r *schemaResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		checkScopes(ctx, &resp.Diagnostics, r.client, "googleworkspace_schema", workspace.OpSchemaDelete)
		return
	}
	if req.State.Raw.IsNull() {
		checkScopes(ctx, &resp.Diagnostics, r.client, "googleworkspace_schema", workspace.OpSchemaInsert, workspace.OpSchemaGet)
		return
	}
	var plan, state, config schemaModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	planFields, ok1 := fieldsOf(ctx, plan.Fields, &resp.Diagnostics)
	configFields, ok2 := fieldsOf(ctx, config.Fields, &resp.Diagnostics)
	stateFields, ok3 := fieldsOf(ctx, state.Fields, &resp.Diagnostics)
	if !ok1 || !ok2 || !ok3 || len(planFields) != len(configFields) {
		return
	}
	byName := map[string]schemaFieldModel{}
	for _, f := range stateFields {
		byName[strings.ToLower(f.FieldName.ValueString())] = f
	}

	for i := range planFields {
		pf, cf := &planFields[i], configFields[i]
		p := path.Root("fields").AtListIndex(i)
		if pf.FieldName.IsUnknown() {
			continue
		}
		sf, existed := byName[strings.ToLower(pf.FieldName.ValueString())]
		if !existed {
			pf.FieldID = types.StringUnknown()
			fillUnknown(pf, cf)
			continue
		}
		if !pf.FieldType.IsUnknown() && pf.FieldType.ValueString() != sf.FieldType.ValueString() {
			resp.Diagnostics.AddAttributeError(p.AtName("field_type"), "Google can't change a field's type",
				fmt.Sprintf("The field %q is %s in Google and %s in the configuration. Add a field with a new name "+
					"instead; removing the old field may delete users' values in it.",
					pf.FieldName.ValueString(), sf.FieldType.ValueString(), pf.FieldType.ValueString()))
		}
		if !cf.MultiValued.IsNull() && !cf.MultiValued.IsUnknown() && !cf.MultiValued.ValueBool() && sf.MultiValued.ValueBool() {
			resp.Diagnostics.AddAttributeError(p.AtName("multi_valued"), "Google can't make a field single-valued again",
				fmt.Sprintf("The field %q is multi-valued. Google allows single-valued to multi-valued, not back.", pf.FieldName.ValueString()))
		}
		// Unconfigured attributes come from the field with the same name, not
		// the same index.
		pf.FieldID = sf.FieldID
		if cf.DisplayName.IsNull() {
			pf.DisplayName = sf.DisplayName
		}
		if cf.MultiValued.IsNull() {
			pf.MultiValued = sf.MultiValued
		}
		if cf.Indexed.IsNull() {
			pf.Indexed = sf.Indexed
		}
		if cf.ReadAccessType.IsNull() {
			pf.ReadAccessType = sf.ReadAccessType
		}
	}
	list, d := types.ListValueFrom(ctx, schemaFieldType, planFields)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.Fields = list
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
	if !plan.Fields.Equal(state.Fields) || !plan.DisplayName.Equal(state.DisplayName) {
		checkScopes(ctx, &resp.Diagnostics, r.client, "googleworkspace_schema", workspace.OpSchemaPatch)
	}
}

// fillUnknown marks a new field's unconfigured optional attributes unknown.
func fillUnknown(pf *schemaFieldModel, cf schemaFieldModel) {
	if cf.DisplayName.IsNull() {
		pf.DisplayName = types.StringUnknown()
	}
	if cf.MultiValued.IsNull() {
		pf.MultiValued = types.BoolUnknown()
	}
	if cf.Indexed.IsNull() {
		pf.Indexed = types.BoolUnknown()
	}
	if cf.ReadAccessType.IsNull() {
		pf.ReadAccessType = types.StringUnknown()
	}
}

func (r *schemaResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var plan schemaModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Create(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	name := plan.SchemaName.ValueString()
	label := fmt.Sprintf("schema %q", name)

	body, ok := r.toAPI(ctx, plan, &resp.Diagnostics)
	if !ok {
		return
	}
	var created *admin.Schema
	err := c.Call(ctx, workspace.OpSchemaInsert, workspace.Insert, func(ctx context.Context) error {
		s, err := c.Directory.Schemas.Insert(c.CustomerID, body).Context(ctx).Do()
		created = s
		return err
	})
	var we *workspace.Error
	if errors.As(err, &we) && we.Ambiguous {
		if s, gerr := getSchema(ctx, c, name); gerr == nil && sameFieldNames(s.Fields, body.Fields) {
			created, err = s, nil
		}
	}
	if err != nil {
		if workspace.IsConflict(err) {
			resp.Diagnostics.AddError("Creating "+label+" failed: it already exists",
				importHint("googleworkspace_schema", name)+"\n\n"+explain(ctx, c, err))
			return
		}
		addAPIError(ctx, &resp.Diagnostics, c, "Creating "+label+" failed", err)
		return
	}

	final := created
	err = c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		s, err := getSchema(ctx, c, created.SchemaId)
		if err != nil {
			return false, err
		}
		if schemaReflects(s, body) {
			final = s
			return true, nil
		}
		return false, nil
	}, workspace.WriteLag())
	if errors.Is(err, workspace.ErrNotConverged) {
		notConvergedWarning(&resp.Diagnostics, label)
	} else if err != nil {
		addAPIError(ctx, &resp.Diagnostics, c, "Reading "+label+" after creating it failed", err)
		return
	}
	resp.Diagnostics.Append(plan.fromAPI(ctx, final, plan.Fields)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *schemaResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state schemaModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Read(ctx, defaultReadTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var s *admin.Schema
	gone, err := confirmGone(ctx, r.client, func(ctx context.Context) error {
		var err error
		s, err = getSchema(ctx, r.client, state.ID.ValueString())
		return err
	})
	if gone {
		removedWarning(&resp.Diagnostics, fmt.Sprintf("Schema %q", state.SchemaName.ValueString()))
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, fmt.Sprintf("Reading schema %q failed", state.SchemaName.ValueString()), err)
		return
	}
	resp.Diagnostics.Append(state.fromAPI(ctx, s, state.Fields)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *schemaResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var plan, state schemaModel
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
	label := fmt.Sprintf("schema %q", state.SchemaName.ValueString())

	body, ok := r.toAPI(ctx, plan, &resp.Diagnostics)
	if !ok {
		return
	}
	if !plan.Fields.Equal(state.Fields) || !plan.DisplayName.Equal(state.DisplayName) {
		err := c.Call(ctx, workspace.OpSchemaPatch, workspace.Idempotent, func(ctx context.Context) error {
			_, err := c.Directory.Schemas.Patch(c.CustomerID, id, body).Context(ctx).Do()
			return err
		})
		if err != nil {
			addAPIError(ctx, &resp.Diagnostics, c, "Updating "+label+" failed", err)
			return
		}
	}
	var final *admin.Schema
	err := c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		s, err := getSchema(ctx, c, id)
		if err != nil {
			return false, err
		}
		final = s
		return schemaReflects(s, body), nil
	}, workspace.WriteLag())
	if errors.Is(err, workspace.ErrNotConverged) && final != nil {
		notConvergedWarning(&resp.Diagnostics, label)
		final = overlaySchema(final, body)
	} else if err != nil {
		addAPIError(ctx, &resp.Diagnostics, c, "Reading "+label+" after updating it failed", err)
		return
	}
	resp.Diagnostics.Append(plan.fromAPI(ctx, final, plan.Fields)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *schemaResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state schemaModel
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
	err := c.Call(ctx, workspace.OpSchemaDelete, workspace.Idempotent, func(ctx context.Context) error {
		return c.Directory.Schemas.Delete(c.CustomerID, id).Context(ctx).Do()
	})
	if err != nil && !workspace.IsNotFound(err) {
		addAPIError(ctx, &resp.Diagnostics, c, fmt.Sprintf("Deleting schema %q failed", state.SchemaName.ValueString()), err)
		return
	}
	waitGone(ctx, c, func(ctx context.Context) error { _, err := getSchema(ctx, c, id); return err })
}

func (r *schemaResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	key := strings.TrimSpace(req.ID)
	if key == "" {
		resp.Diagnostics.AddError("Invalid import ID", "Import a schema by its name or ID.")
		return
	}
	s, err := getSchema(ctx, r.client, key)
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, fmt.Sprintf("Importing schema %q failed", key), err)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), s.SchemaId)...)
}

func getSchema(ctx context.Context, c *workspace.Client, key string) (*admin.Schema, error) {
	var s *admin.Schema
	err := c.Call(ctx, workspace.OpSchemaGet, workspace.Idempotent, func(ctx context.Context) error {
		r, err := c.Directory.Schemas.Get(c.CustomerID, key).Context(ctx).Do()
		s = r
		return err
	})
	return s, err
}

func fieldsOf(ctx context.Context, l types.List, diags *diag.Diagnostics) ([]schemaFieldModel, bool) {
	if l.IsNull() || l.IsUnknown() {
		return nil, false
	}
	var out []schemaFieldModel
	d := l.ElementsAs(ctx, &out, false)
	diags.Append(d...)
	return out, !d.HasError()
}

// toAPI builds the full schema body. Google's PATCH replaces the fields
// array, so every field is always sent.
func (r *schemaResource) toAPI(ctx context.Context, m schemaModel, diags *diag.Diagnostics) (*admin.Schema, bool) {
	fields, ok := fieldsOf(ctx, m.Fields, diags)
	if !ok {
		diags.AddError("Schema fields aren't known", "The fields of a schema must be known at apply time.")
		return nil, false
	}
	s := &admin.Schema{SchemaName: m.SchemaName.ValueString(), DisplayName: m.SchemaName.ValueString()}
	if known(m.DisplayName) {
		s.DisplayName = m.DisplayName.ValueString()
	}
	for _, f := range fields {
		spec := &admin.SchemaFieldSpec{
			FieldName:   f.FieldName.ValueString(),
			FieldType:   f.FieldType.ValueString(),
			DisplayName: f.FieldName.ValueString(),
		}
		if known(f.FieldID) {
			spec.FieldId = f.FieldID.ValueString()
		}
		if known(f.DisplayName) {
			spec.DisplayName = f.DisplayName.ValueString()
		}
		if knownBool(f.MultiValued) {
			spec.MultiValued = f.MultiValued.ValueBool()
			spec.ForceSendFields = append(spec.ForceSendFields, "MultiValued")
		}
		if knownBool(f.Indexed) {
			v := f.Indexed.ValueBool()
			spec.Indexed = &v
		}
		if known(f.ReadAccessType) {
			spec.ReadAccessType = f.ReadAccessType.ValueString()
		}
		if !f.NumericIndexingSpec.IsNull() && !f.NumericIndexingSpec.IsUnknown() {
			var specs []numericSpecModel
			diags.Append(f.NumericIndexingSpec.ElementsAs(ctx, &specs, false)...)
			if len(specs) == 1 {
				ns := &admin.SchemaFieldSpecNumericIndexingSpec{}
				if !specs[0].MinValue.IsNull() {
					ns.MinValue = specs[0].MinValue.ValueFloat64()
					ns.ForceSendFields = append(ns.ForceSendFields, "MinValue")
				}
				if !specs[0].MaxValue.IsNull() {
					ns.MaxValue = specs[0].MaxValue.ValueFloat64()
					ns.ForceSendFields = append(ns.ForceSendFields, "MaxValue")
				}
				spec.NumericIndexingSpec = ns
			}
		}
		s.Fields = append(s.Fields, spec)
	}
	return s, !diags.HasError()
}

// fromAPI sets the model from Google's schema. Fields are put in the order of
// order (prior state or plan), matched by name; fields Google has that order
// lacks are appended.
func (m *schemaModel) fromAPI(ctx context.Context, s *admin.Schema, order types.List) diag.Diagnostics {
	var diags diag.Diagnostics
	m.ID = types.StringValue(s.SchemaId)
	m.SchemaID = types.StringValue(s.SchemaId)
	m.SchemaName = keepCase(m.SchemaName, s.SchemaName)
	m.DisplayName = types.StringValue(s.DisplayName)

	prior := map[string]schemaFieldModel{}
	var names []string
	if fs, ok := fieldsOf(ctx, order, &diags); ok {
		for _, f := range fs {
			k := strings.ToLower(f.FieldName.ValueString())
			prior[k] = f
			names = append(names, k)
		}
	}
	apiByName := map[string]*admin.SchemaFieldSpec{}
	for _, f := range s.Fields {
		apiByName[strings.ToLower(f.FieldName)] = f
	}
	var out []schemaFieldModel
	used := map[string]bool{}
	for _, k := range names {
		if f, ok := apiByName[k]; ok && !used[k] {
			out = append(out, fieldFromAPI(f, prior[k]))
			used[k] = true
		}
	}
	for _, f := range s.Fields {
		k := strings.ToLower(f.FieldName)
		if !used[k] {
			out = append(out, fieldFromAPI(f, schemaFieldModel{}))
			used[k] = true
		}
	}
	list, d := types.ListValueFrom(ctx, schemaFieldType, out)
	diags.Append(d...)
	m.Fields = list
	return diags
}

func fieldFromAPI(f *admin.SchemaFieldSpec, prior schemaFieldModel) schemaFieldModel {
	indexed := true
	if f.Indexed != nil {
		indexed = *f.Indexed
	}
	readAccess := f.ReadAccessType
	if readAccess == "" {
		readAccess = "ALL_DOMAIN_USERS"
	}
	out := schemaFieldModel{
		FieldName:      keepCase(prior.FieldName, f.FieldName),
		FieldType:      types.StringValue(f.FieldType),
		DisplayName:    types.StringValue(f.DisplayName),
		MultiValued:    types.BoolValue(f.MultiValued),
		Indexed:        types.BoolValue(indexed),
		ReadAccessType: types.StringValue(readAccess),
		FieldID:        types.StringValue(f.FieldId),
	}
	if f.NumericIndexingSpec != nil && (f.NumericIndexingSpec.MinValue != 0 || f.NumericIndexingSpec.MaxValue != 0 ||
		(!prior.NumericIndexingSpec.IsNull() && len(prior.NumericIndexingSpec.Elements()) > 0)) {
		ns := numericSpecModel{MinValue: types.Float64Null(), MaxValue: types.Float64Null()}
		var priorSpec []numericSpecModel
		if !prior.NumericIndexingSpec.IsNull() && !prior.NumericIndexingSpec.IsUnknown() {
			_ = prior.NumericIndexingSpec.ElementsAs(context.Background(), &priorSpec, false)
		}
		if f.NumericIndexingSpec.MinValue != 0 || (len(priorSpec) == 1 && !priorSpec[0].MinValue.IsNull()) {
			ns.MinValue = types.Float64Value(f.NumericIndexingSpec.MinValue)
		}
		if f.NumericIndexingSpec.MaxValue != 0 || (len(priorSpec) == 1 && !priorSpec[0].MaxValue.IsNull()) {
			ns.MaxValue = types.Float64Value(f.NumericIndexingSpec.MaxValue)
		}
		out.NumericIndexingSpec, _ = types.ListValueFrom(context.Background(), numericSpecType, []numericSpecModel{ns})
	} else {
		out.NumericIndexingSpec = types.ListValueMust(numericSpecType, []attr.Value{})
	}
	return out
}

func sameFieldNames(a, b []*admin.SchemaFieldSpec) bool {
	if len(a) != len(b) {
		return false
	}
	names := map[string]bool{}
	for _, f := range a {
		names[strings.ToLower(f.FieldName)] = true
	}
	for _, f := range b {
		if !names[strings.ToLower(f.FieldName)] {
			return false
		}
	}
	return true
}

func known(v types.String) bool   { return !v.IsNull() && !v.IsUnknown() }
func knownBool(v types.Bool) bool { return !v.IsNull() && !v.IsUnknown() }

// schemaReflects reports whether a read shows everything that was sent.
func schemaReflects(s, body *admin.Schema) bool {
	if !sameFieldNames(s.Fields, body.Fields) || (body.DisplayName != "" && s.DisplayName != body.DisplayName) {
		return false
	}
	got := map[string]*admin.SchemaFieldSpec{}
	for _, f := range s.Fields {
		got[strings.ToLower(f.FieldName)] = f
	}
	for _, want := range body.Fields {
		f := got[strings.ToLower(want.FieldName)]
		switch {
		case f.FieldType != want.FieldType,
			want.DisplayName != "" && f.DisplayName != want.DisplayName,
			want.ReadAccessType != "" && f.ReadAccessType != want.ReadAccessType,
			want.Indexed != nil && (f.Indexed == nil || *f.Indexed != *want.Indexed),
			hasForceSend(want.ForceSendFields, "MultiValued") && f.MultiValued != want.MultiValued:
			return false
		}
	}
	return true
}

// overlaySchema applies what was written to a stale read, keeping field IDs
// Google already assigned.
func overlaySchema(s, body *admin.Schema) *admin.Schema {
	ids := map[string]string{}
	for _, f := range s.Fields {
		ids[strings.ToLower(f.FieldName)] = f.FieldId
	}
	out := *body
	out.SchemaId = s.SchemaId
	out.Fields = nil
	for _, f := range body.Fields {
		c := *f
		if c.FieldId == "" {
			c.FieldId = ids[strings.ToLower(f.FieldName)]
		}
		out.Fields = append(out.Fields, &c)
	}
	return &out
}

func hasForceSend(fields []string, name string) bool {
	for _, f := range fields {
		if f == name {
			return true
		}
	}
	return false
}
