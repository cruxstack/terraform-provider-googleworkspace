// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	cp "google.golang.org/api/chromepolicy/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/provider/fwtypes"
	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

var (
	_ resource.ResourceWithConfigure   = &chromePolicyResource{}
	_ resource.ResourceWithImportState = &chromePolicyResource{}
	_ resource.ResourceWithModifyPlan  = &chromePolicyResource{}
)

// chromeTarget says which kind of target a resource manages.
type chromeTarget int

const (
	chromeOrgUnit chromeTarget = iota
	chromeGroup
)

// NewChromePolicyResource returns googleworkspace_chrome_policy.
func NewChromePolicyResource() resource.Resource { return &chromePolicyResource{target: chromeOrgUnit} }

// NewChromeGroupPolicyResource returns googleworkspace_chrome_group_policy.
func NewChromeGroupPolicyResource() resource.Resource {
	return &chromePolicyResource{target: chromeGroup}
}

type chromePolicyResource struct {
	client *workspace.Client
	target chromeTarget
}

// chromePolicy is one schema's managed values, as JSON strings.
type chromePolicy struct {
	schema string
	values map[string]string
}

var (
	chromeEntryType = types.ObjectType{AttrTypes: map[string]attr.Type{
		"schema_name":   types.StringType,
		"schema_values": types.MapType{ElemType: types.StringType},
	}}
	chromeTargetKeyType = types.ObjectType{AttrTypes: map[string]attr.Type{
		"target_key":   types.StringType,
		"target_value": types.StringType,
	}}
)

func (r *chromePolicyResource) targetAttr() string {
	if r.target == chromeGroup {
		return "group_id"
	}
	return "org_unit_id"
}

func (r *chromePolicyResource) typeName() string {
	if r.target == chromeGroup {
		return "googleworkspace_chrome_group_policy"
	}
	return "googleworkspace_chrome_policy"
}

func (r *chromePolicyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	if r.target == chromeGroup {
		resp.TypeName = req.ProviderTypeName + "_chrome_group_policy"
	} else {
		resp.TypeName = req.ProviderTypeName + "_chrome_policy"
	}
}

func (r *chromePolicyResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	targetDoc, targetAttr := "the org unit, by ID with or without the `id:` prefix", schema.StringAttribute{
		Required:   true,
		CustomType: fwtypes.OrgUnitIDType{},
	}
	kind := "an org unit"
	if r.target == chromeGroup {
		targetDoc, kind = "the group, by email or ID", "a group"
		targetAttr = schema.StringAttribute{Required: true}
	}
	if r.target == chromeGroup {
		targetAttr.MarkdownDescription = "The target: " + targetDoc + ". Changing it replaces the resource."
	} else {
		targetAttr.MarkdownDescription = "The target: " + targetDoc + ". Changing it replaces the resource."
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Chrome policies set on " + kind + ". Each `policies` block manages one policy schema: " +
			"schemas removed from the configuration revert to inherited (org units) or are deleted (groups), and keys " +
			"removed from `schema_values` stop being managed. Values are JSON (`jsonencode(...)`) and are checked " +
			"against Google's policy schema at plan time. Only values set directly on the target are compared; " +
			"inherited values are not. Needs `chrome.management.policy` and the Chrome Policy API enabled.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The target's ID.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			r.targetAttr(): targetAttr,
		},
		Blocks: map[string]schema.Block{
			"additional_target_keys": schema.ListNestedBlock{
				MarkdownDescription: "Extra keys that narrow the target, such as `app_id` for app policies. Together they form " +
					"one target. Changing them replaces the resource.",
				PlanModifiers: []planmodifier.List{listplanmodifier.RequiresReplaceIf(targetKeysChanged,
					"Changing the target keys replaces the resource.", "Changing the target keys replaces the resource.")},
				NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
					"target_key":   schema.StringAttribute{Required: true, MarkdownDescription: "The key, such as `app_id`."},
					"target_value": schema.StringAttribute{Required: true, MarkdownDescription: "The value, such as `chrome:abcdefghijklmnopabcdefghijklmnop`."},
				}},
			},
			"policies": schema.ListNestedBlock{
				MarkdownDescription: "The policies, one block per schema.",
				Validators:          []validator.List{listvalidator.SizeAtLeast(1)},
				NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
					"schema_name": schema.StringAttribute{
						Required:            true,
						MarkdownDescription: "The policy schema, such as `chrome.users.MaxConnectionsPerProxy`.",
					},
					"schema_values": schema.MapAttribute{
						Required:            true,
						ElementType:         types.StringType,
						Validators:          []validator.Map{mapvalidator.SizeAtLeast(1)},
						MarkdownDescription: "Field values, each JSON-encoded: `{ maxConnectionsPerProxy = jsonencode(34) }`.",
					},
				}},
			},
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Read: true, Update: true, Delete: true}),
		},
	}
}

func (r *chromePolicyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

// chromeModel is the part of the configuration both resources share.
type chromeModel struct {
	ID         types.String
	Target     types.String
	TargetKeys map[string]string
	// keyList is additional_target_keys as written, kept in its order.
	keyList  types.List
	dupKey   string
	Policies []chromePolicy
	Timeouts timeouts.Value
	known    bool
}

func (r *chromePolicyResource) load(ctx context.Context, src interface {
	GetAttribute(context.Context, path.Path, any) diag.Diagnostics
}, diags *diag.Diagnostics) chromeModel {
	var m chromeModel
	var target types.String
	if r.target == chromeOrgUnit {
		var ou fwtypes.OrgUnitID
		diags.Append(src.GetAttribute(ctx, path.Root("org_unit_id"), &ou)...)
		target = ou.StringValue
	} else {
		diags.Append(src.GetAttribute(ctx, path.Root("group_id"), &target)...)
	}
	m.Target = target
	diags.Append(src.GetAttribute(ctx, path.Root("id"), &m.ID)...)
	diags.Append(src.GetAttribute(ctx, path.Root("timeouts"), &m.Timeouts)...)
	var keys, pols types.List
	diags.Append(src.GetAttribute(ctx, path.Root("additional_target_keys"), &keys)...)
	diags.Append(src.GetAttribute(ctx, path.Root("policies"), &pols)...)
	// known covers the policies and keys; the target may still be unknown
	// (created in the same apply) without stopping validation.
	m.known = !keys.IsUnknown() && !pols.IsUnknown()
	if !m.known {
		return m
	}
	m.keyList = keys
	m.TargetKeys = map[string]string{}
	for _, e := range keys.Elements() {
		o := e.(types.Object).Attributes()
		k, v := o["target_key"].(types.String), o["target_value"].(types.String)
		if k.IsUnknown() || v.IsUnknown() {
			m.known = false
			return m
		}
		if _, dup := m.TargetKeys[k.ValueString()]; dup {
			m.dupKey = k.ValueString()
		}
		m.TargetKeys[k.ValueString()] = v.ValueString()
	}
	for _, e := range pols.Elements() {
		o := e.(types.Object).Attributes()
		name, vals := o["schema_name"].(types.String), o["schema_values"].(types.Map)
		if name.IsUnknown() || vals.IsUnknown() {
			m.known = false
			return m
		}
		p := chromePolicy{schema: name.ValueString(), values: map[string]string{}}
		for k, v := range vals.Elements() {
			s := v.(types.String)
			if s.IsUnknown() {
				m.known = false
				return m
			}
			p.values[k] = s.ValueString()
		}
		m.Policies = append(m.Policies, p)
	}
	return m
}

// save writes the target, keys and policies into st, keeping other
// attributes.
func (r *chromePolicyResource) save(ctx context.Context, st *tfsdk.State, id string, m chromeModel) diag.Diagnostics {
	var diags diag.Diagnostics
	diags.Append(st.SetAttribute(ctx, path.Root("id"), id)...)
	if r.target == chromeOrgUnit {
		diags.Append(st.SetAttribute(ctx, path.Root("org_unit_id"), fwtypes.OrgUnitIDValue(m.Target.ValueString()))...)
	} else {
		diags.Append(st.SetAttribute(ctx, path.Root("group_id"), m.Target)...)
	}
	keyList := m.keyList
	if keyList.IsNull() || keyList.IsUnknown() {
		var keys []attr.Value
		for _, k := range sortedKeys(m.TargetKeys) {
			keys = append(keys, types.ObjectValueMust(chromeTargetKeyType.AttrTypes, map[string]attr.Value{
				"target_key": types.StringValue(k), "target_value": types.StringValue(m.TargetKeys[k]),
			}))
		}
		keyList = types.ListValueMust(chromeTargetKeyType, emptyIfNil(keys))
	}
	diags.Append(st.SetAttribute(ctx, path.Root("additional_target_keys"), keyList)...)
	var pols []attr.Value
	for _, p := range m.Policies {
		vals := map[string]attr.Value{}
		for k, v := range p.values {
			vals[k] = types.StringValue(v)
		}
		pols = append(pols, types.ObjectValueMust(chromeEntryType.AttrTypes, map[string]attr.Value{
			"schema_name": types.StringValue(p.schema), "schema_values": types.MapValueMust(types.StringType, vals),
		}))
	}
	diags.Append(st.SetAttribute(ctx, path.Root("policies"), types.ListValueMust(chromeEntryType, emptyIfNil(pols)))...)
	return diags
}

func emptyIfNil(v []attr.Value) []attr.Value {
	if v == nil {
		return []attr.Value{}
	}
	return v
}

// resolveTarget returns the API target resource and the ID for state.
func (r *chromePolicyResource) resolveTarget(ctx context.Context, target string) (string, string, error) {
	if r.target == chromeOrgUnit {
		id := strings.TrimPrefix(fwtypes.NormalizeOrgUnitID(target), "id:")
		return "orgunits/" + id, id, nil
	}
	g, err := getGroupAfterWrite(ctx, r.client, target)
	if err != nil {
		return "", "", err
	}
	return "groups/" + g.Id, g.Id, nil
}

// existingTarget finds the target in state by its stored ID, without the
// read-after-write wait, and reports whether it's gone.
func (r *chromePolicyResource) existingTarget(ctx context.Context, state chromeModel) (string, string, bool, error) {
	if r.target == chromeOrgUnit {
		resource, id, err := r.resolveTarget(ctx, state.Target.ValueString())
		return resource, id, false, err
	}
	// An import may store the group's email: the policy target needs its ID.
	id := state.ID.ValueString()
	gone, err := confirmGone(ctx, r.client, func(ctx context.Context) error {
		g, err := getGroup(ctx, r.client, id)
		if err == nil {
			id = g.Id
		}
		return err
	})
	return "groups/" + id, id, gone, err
}

func (r *chromePolicyResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		op := workspace.OpChromeOUInherit
		if r.target == chromeGroup {
			op = workspace.OpChromeGroupDelete
		}
		checkScopes(ctx, &resp.Diagnostics, r.client, r.typeName(), op)
		return
	}
	plan := r.load(ctx, req.Plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !req.State.Raw.IsNull() {
		state := r.load(ctx, req.State, &resp.Diagnostics)
		if plan.Target.IsUnknown() {
			resp.RequiresReplace = append(resp.RequiresReplace, path.Root(r.targetAttr()))
		} else if same, err := r.sameTarget(ctx, plan.Target.ValueString(), state); err != nil {
			addAPIError(ctx, &resp.Diagnostics, r.client, "Checking the target "+plan.Target.ValueString()+" failed", err)
		} else if !same {
			resp.RequiresReplace = append(resp.RequiresReplace, path.Root(r.targetAttr()))
		}
	}
	if req.Plan.Raw.Equal(req.State.Raw) {
		return
	}
	op := workspace.OpChromeOUModify
	if r.target == chromeGroup {
		op = workspace.OpChromeGroupModify
	}
	checkScopes(ctx, &resp.Diagnostics, r.client, r.typeName(), op, workspace.OpChromeResolve, workspace.OpChromeSchemaGet)
	if r.client == nil || !plan.known || resp.Diagnostics.HasError() {
		return
	}
	if plan.dupKey != "" {
		resp.Diagnostics.AddAttributeError(path.Root("additional_target_keys"), "Duplicate target key",
			fmt.Sprintf("%q is listed more than once; a target has one value per key.", plan.dupKey))
	}
	seen := map[string]bool{}
	for i, p := range plan.Policies {
		at := path.Root("policies").AtListIndex(i)
		if seen[p.schema] {
			resp.Diagnostics.AddAttributeError(at, "Duplicate policy schema", p.schema+" is listed more than once.")
			continue
		}
		seen[p.schema] = true
		s, err := loadChromeSchema(ctx, r.client, p.schema)
		if err != nil {
			addAPIError(ctx, &resp.Diagnostics, r.client, "Reading the Chrome policy schema "+p.schema+" failed", err)
			continue
		}
		for _, problem := range s.validate(p.values) {
			resp.Diagnostics.AddAttributeError(at.AtName("schema_values"), "Invalid Chrome policy value", problem)
		}
		if s.deprecated != "" {
			resp.Diagnostics.AddAttributeWarning(at.AtName("schema_name"), "Deprecated Chrome policy schema", p.schema+": "+s.deprecated)
		}
		want := map[string]bool{}
		for _, k := range s.targetKeys {
			want[k] = true
		}
		for k := range plan.TargetKeys {
			if !want[k] {
				resp.Diagnostics.AddAttributeError(path.Root("additional_target_keys"), "Unexpected target key",
					fmt.Sprintf("%s doesn't take the target key %q; it takes %s.", p.schema, k, orNone(s.targetKeys)))
			}
		}
		for _, k := range s.targetKeys {
			if _, ok := plan.TargetKeys[k]; !ok {
				resp.Diagnostics.AddAttributeError(path.Root("additional_target_keys"), "Missing target key",
					fmt.Sprintf("%s needs the target key %q.", p.schema, k))
			}
		}
	}
}

func orNone(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}

// sameTarget reports whether a target written in config is the one in state.
func (r *chromePolicyResource) sameTarget(ctx context.Context, want string, state chromeModel) (bool, error) {
	if r.target == chromeOrgUnit {
		return fwtypes.NormalizeOrgUnitID(want) == fwtypes.NormalizeOrgUnitID(state.Target.ValueString()), nil
	}
	return sameGroupAtPlan(ctx, r.client, want, state.Target.ValueString(), state.ID.ValueString())
}

func (r *chromePolicyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, nil, &resp.State, &resp.Diagnostics, true)
}

func (r *chromePolicyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.apply(ctx, req.Plan, &req.State, &resp.State, &resp.Diagnostics, false)
}

func (r *chromePolicyResource) apply(ctx context.Context, planSrc tfsdk.Plan, prior *tfsdk.State, out *tfsdk.State, diags *diag.Diagnostics, create bool) {
	if !requireClient(r.client, diags) {
		return
	}
	plan := r.load(ctx, planSrc, diags)
	var before chromeModel
	if prior != nil {
		before = r.load(ctx, *prior, diags)
	}
	if diags.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Create(ctx, defaultTimeout)
	if !create {
		timeout, d = plan.Timeouts.Update(ctx, defaultTimeout)
	}
	diags.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if r.target == chromeGroup && prior != nil && !strings.EqualFold(plan.Target.ValueString(), before.Target.ValueString()) {
		if err := confirmSameGroup(ctx, r.client, plan.Target.ValueString(), before.ID.ValueString()); err != nil {
			addAPIError(ctx, diags, r.client, "Checking group "+plan.Target.ValueString()+" failed", err)
			return
		}
	}
	resource, id, err := r.resolveTarget(ctx, plan.Target.ValueString())
	if err != nil {
		addAPIError(ctx, diags, r.client, "Finding the target "+plan.Target.ValueString()+" failed", err)
		return
	}
	target := &cp.GoogleChromePolicyVersionsV1PolicyTargetKey{TargetResource: resource, AdditionalTargetKeys: plan.TargetKeys}
	label := "Chrome policies on " + resource

	priorBy := map[string]chromePolicy{}
	for _, p := range before.Policies {
		priorBy[p.schema] = p
	}
	wantBy := map[string]bool{}
	var changed []chromePolicy
	for _, p := range plan.Policies {
		wantBy[p.schema] = true
		if old, ok := priorBy[p.schema]; ok && sameValues(old.values, p.values) {
			continue
		}
		changed = append(changed, p)
	}
	var removed []string
	for _, p := range before.Policies {
		if !wantBy[p.schema] {
			removed = append(removed, p.schema)
		}
	}
	if err := r.remove(ctx, target, removed); err != nil {
		addAPIError(ctx, diags, r.client, "Removing "+label+" failed", err)
		return
	}
	if err := r.modify(ctx, target, changed); err != nil {
		addAPIError(ctx, diags, r.client, "Setting "+label+" failed", err)
		return
	}
	// Google has accepted writes that it didn't apply; confirm each one.
	err = r.client.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		for _, p := range changed {
			v, local, err := resolveLocal(ctx, r.client, target, p.schema)
			if err != nil {
				return false, err
			}
			if !local || !valuesMatch(p.values, v) {
				return false, nil
			}
		}
		return true, nil
	}, workspace.WriteLag())
	if errors.Is(err, workspace.ErrNotConverged) {
		notConvergedWarning(diags, label)
	} else if err != nil {
		addAPIError(ctx, diags, r.client, "Reading "+label+" after setting them failed", err)
		return
	}
	out.Raw = planSrc.Raw
	diags.Append(out.SetAttribute(ctx, path.Root("id"), id)...)
}

// modify sets policies: one batch per namespace for org units, one request
// per call for groups, whose multi-request batches have misbehaved.
func (r *chromePolicyResource) modify(ctx context.Context, target *cp.GoogleChromePolicyVersionsV1PolicyTargetKey, pols []chromePolicy) error {
	c := r.client
	byNS := map[string][]chromePolicy{}
	for _, p := range pols {
		byNS[chromeNamespace(p.schema)] = append(byNS[chromeNamespace(p.schema)], p)
	}
	for _, ns := range sortedKeys(byNS) {
		batch := byNS[ns]
		if r.target == chromeGroup {
			for _, p := range batch {
				if err := r.modifyGroup(ctx, target, []chromePolicy{p}); err != nil {
					return err
				}
			}
			continue
		}
		var reqs []*cp.GoogleChromePolicyVersionsV1ModifyOrgUnitPolicyRequest
		for _, p := range batch {
			v, mask, err := chromePolicyValue(p.schema, p.values)
			if err != nil {
				return err
			}
			reqs = append(reqs, &cp.GoogleChromePolicyVersionsV1ModifyOrgUnitPolicyRequest{PolicyTargetKey: target, PolicyValue: v, UpdateMask: mask})
		}
		if err := c.WaitChromeWrite(ctx); err != nil {
			return err
		}
		err := c.Call(ctx, workspace.OpChromeOUModify, workspace.Idempotent, func(ctx context.Context) error {
			_, err := c.ChromePolicy.Customers.Policies.Orgunits.BatchModify(chromeCustomer(c),
				&cp.GoogleChromePolicyVersionsV1BatchModifyOrgUnitPoliciesRequest{Requests: reqs}).Context(ctx).Do()
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *chromePolicyResource) modifyGroup(ctx context.Context, target *cp.GoogleChromePolicyVersionsV1PolicyTargetKey, pols []chromePolicy) error {
	c := r.client
	var reqs []*cp.GoogleChromePolicyVersionsV1ModifyGroupPolicyRequest
	for _, p := range pols {
		v, mask, err := chromePolicyValue(p.schema, p.values)
		if err != nil {
			return err
		}
		reqs = append(reqs, &cp.GoogleChromePolicyVersionsV1ModifyGroupPolicyRequest{PolicyTargetKey: target, PolicyValue: v, UpdateMask: mask})
	}
	if err := c.WaitChromeWrite(ctx); err != nil {
		return err
	}
	return c.Call(ctx, workspace.OpChromeGroupModify, workspace.Idempotent, func(ctx context.Context) error {
		_, err := c.ChromePolicy.Customers.Policies.Groups.BatchModify(chromeCustomer(c),
			&cp.GoogleChromePolicyVersionsV1BatchModifyGroupPoliciesRequest{Requests: reqs}).Context(ctx).Do()
		return err
	})
}

// remove reverts schemas to inherited (org units) or deletes them (groups).
// Google answers 400 when there is nothing to revert, so a failed call is
// checked against what is actually set.
func (r *chromePolicyResource) remove(ctx context.Context, target *cp.GoogleChromePolicyVersionsV1PolicyTargetKey, schemas []string) error {
	c := r.client
	for _, s := range schemas {
		if err := c.WaitChromeWrite(ctx); err != nil {
			return err
		}
		var err error
		if r.target == chromeGroup {
			err = c.Call(ctx, workspace.OpChromeGroupDelete, workspace.Idempotent, func(ctx context.Context) error {
				_, err := c.ChromePolicy.Customers.Policies.Groups.BatchDelete(chromeCustomer(c),
					&cp.GoogleChromePolicyVersionsV1BatchDeleteGroupPoliciesRequest{Requests: []*cp.GoogleChromePolicyVersionsV1DeleteGroupPolicyRequest{
						{PolicyTargetKey: target, PolicySchema: s},
					}}).Context(ctx).Do()
				return err
			})
		} else {
			err = c.Call(ctx, workspace.OpChromeOUInherit, workspace.Idempotent, func(ctx context.Context) error {
				_, err := c.ChromePolicy.Customers.Policies.Orgunits.BatchInherit(chromeCustomer(c),
					&cp.GoogleChromePolicyVersionsV1BatchInheritOrgUnitPoliciesRequest{Requests: []*cp.GoogleChromePolicyVersionsV1InheritOrgUnitPolicyRequest{
						{PolicyTargetKey: target, PolicySchema: s},
					}}).Context(ctx).Do()
				return err
			})
		}
		if k := workspace.KindOf(err); k == workspace.KindInvalid || k == workspace.KindNotFound {
			if _, local, rerr := resolveLocal(ctx, c, target, s); rerr == nil && !local {
				err = nil
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *chromePolicyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	state := r.load(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Read(ctx, defaultReadTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resource, id, gone, err := r.existingTarget(ctx, state)
	if gone {
		removedWarning(&resp.Diagnostics, "The target "+state.Target.ValueString())
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, "Finding the target "+state.Target.ValueString()+" failed", err)
		return
	}
	target := &cp.GoogleChromePolicyVersionsV1PolicyTargetKey{TargetResource: resource, AdditionalTargetKeys: state.TargetKeys}
	var kept []chromePolicy
	for _, p := range state.Policies {
		v, local, err := resolveLocal(ctx, r.client, target, p.schema)
		if workspace.IsNotFound(err) && r.target == chromeOrgUnit {
			removedWarning(&resp.Diagnostics, "The org unit "+state.Target.ValueString())
			resp.State.RemoveResource(ctx)
			return
		}
		if err != nil {
			addAPIError(ctx, &resp.Diagnostics, r.client, "Reading Chrome policy "+p.schema+" on "+resource+" failed", err)
			return
		}
		if !local || v == nil {
			continue // no longer set here: the plan sets it again
		}
		vals := map[string]string{}
		if len(p.values) == 0 {
			// Just imported: take every value set here, encoded the way
			// jsonencode writes it.
			schema, _ := loadChromeSchema(ctx, r.client, p.schema)
			vals = schema.importValues(v)
		}
		for k, prior := range p.values {
			x, ok := v[k]
			if !ok {
				continue
			}
			if enc := canonicalJSON(x); jsonEquivalent(prior, enc) {
				vals[k] = prior
			} else {
				vals[k] = enc
			}
		}
		kept = append(kept, chromePolicy{schema: p.schema, values: vals})
	}
	state.Policies = kept
	resp.Diagnostics.Append(r.save(ctx, &resp.State, id, state)...)
}

func (r *chromePolicyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	state := r.load(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Delete(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resource, _, gone, err := r.existingTarget(ctx, state)
	if gone {
		return
	}
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, "Finding the target "+state.Target.ValueString()+" failed", err)
		return
	}
	target := &cp.GoogleChromePolicyVersionsV1PolicyTargetKey{TargetResource: resource, AdditionalTargetKeys: state.TargetKeys}
	var schemas []string
	for _, p := range state.Policies {
		schemas = append(schemas, p.schema)
	}
	if err := r.remove(ctx, target, schemas); err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, "Removing Chrome policies from "+resource+" failed", err)
	}
}

// ImportState takes "<target>/<schema>[,<schema>...]" or
// "<target>/<key>=<value>[+...]/<schemas>".
func (r *chromePolicyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	// The target comes before the first "/", the schemas after the last, and
	// any keys in between: an app ID such as "web:https://x.com/app" may
	// itself contain "/".
	raw := strings.TrimSpace(req.ID)
	first, last := strings.Index(raw, "/"), strings.LastIndex(raw, "/")
	if first <= 0 || last == len(raw)-1 {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("%q isn't a Chrome policy ID. Use \"<target>/<schema>[,<schema>...]\" "+
			"or \"<target>/<key>=<value>[+<key>=<value>...]/<schemas>\", where the target is %s.", req.ID, map[bool]string{true: "a group email or ID", false: "an org unit ID"}[r.target == chromeGroup]))
		return
	}
	parts := []string{raw[:first], raw[last+1:]}
	m := chromeModel{Target: types.StringValue(raw[:first]), TargetKeys: map[string]string{}}
	if first != last {
		for _, kv := range strings.Split(raw[first+1:last], "+") {
			k, v, ok := strings.Cut(kv, "=")
			if !ok || k == "" {
				resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("%q isn't a key=value pair.", kv))
				return
			}
			m.TargetKeys[k] = v
		}
	}
	for _, s := range strings.Split(parts[len(parts)-1], ",") {
		m.Policies = append(m.Policies, chromePolicy{schema: strings.TrimSpace(s), values: map[string]string{}})
	}
	id := parts[0]
	if r.target == chromeOrgUnit {
		// Store the form googleworkspace_org_unit.x.org_unit_id has.
		m.Target = types.StringValue(fwtypes.NormalizeOrgUnitID(id))
		id = strings.TrimPrefix(fwtypes.NormalizeOrgUnitID(id), "id:")
	}
	resp.Diagnostics.Append(r.save(ctx, &resp.State, id, m)...)
}

func sameValues(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		w, ok := b[k]
		if !ok || !jsonEquivalent(v, w) {
			return false
		}
	}
	return true
}

// valuesMatch reports whether a read shows every configured value.
func valuesMatch(want map[string]string, got map[string]any) bool {
	for k, v := range want {
		x, ok := got[k]
		if !ok || !jsonEquivalent(v, canonicalJSON(x)) {
			return false
		}
	}
	return true
}

// targetKeysChanged compares target keys as a set: their order isn't part of
// the target.
func targetKeysChanged(_ context.Context, req planmodifier.ListRequest, resp *listplanmodifier.RequiresReplaceIfFuncResponse) {
	asMap := func(l types.List) (map[string]string, bool) {
		if l.IsUnknown() {
			return nil, false
		}
		m := map[string]string{}
		for _, e := range l.Elements() {
			o := e.(types.Object).Attributes()
			k, v := o["target_key"].(types.String), o["target_value"].(types.String)
			if k.IsUnknown() || v.IsUnknown() {
				return nil, false
			}
			m[k.ValueString()] = v.ValueString()
		}
		return m, true
	}
	planKeys, ok1 := asMap(req.PlanValue)
	stateKeys, ok2 := asMap(req.StateValue)
	resp.RequiresReplace = !ok1 || !ok2 || !sameTargetKeys(planKeys, stateKeys)
}
