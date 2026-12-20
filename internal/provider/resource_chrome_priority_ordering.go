// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	cp "google.golang.org/api/chromepolicy/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

var (
	_ resource.ResourceWithConfigure   = &chromePriorityResource{}
	_ resource.ResourceWithImportState = &chromePriorityResource{}
	_ resource.ResourceWithModifyPlan  = &chromePriorityResource{}
)

// NewChromePriorityOrderingResource returns
// googleworkspace_chrome_policy_group_priority_ordering.
func NewChromePriorityOrderingResource() resource.Resource { return &chromePriorityResource{} }

type chromePriorityResource struct {
	client *workspace.Client
}

type chromePriorityModel struct {
	ID              types.String   `tfsdk:"id"`
	PolicySchema    types.String   `tfsdk:"policy_schema"`
	PolicyNamespace types.String   `tfsdk:"policy_namespace"`
	PolicyTargetKey types.List     `tfsdk:"policy_target_key"`
	GroupIDs        types.List     `tfsdk:"group_ids"`
	Timeouts        timeouts.Value `tfsdk:"timeouts"`
}

var chromePriorityTargetType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"target_resource":             types.StringType,
	"additional_target_key_names": types.MapType{ElemType: types.StringType},
}}

// privateGroupForms maps each group as written (email or ID) to its ID.
const privateGroupForms = "group_forms"

func (r *chromePriorityResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_chrome_policy_group_priority_ordering"
}

func (r *chromePriorityResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "The priority of groups that set Chrome policies for the same app: the first group wins. " +
			"Google needs every group with any policy for the app in the list. Google can't clear an ordering, so destroying " +
			"this only removes it from the state. Needs `chrome.management.policy`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "`<policy_schema>:<target_resource>:<key>=<value>[+...]`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"policy_schema": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The policy schema, such as `chrome.users.apps.InstallType`.",
				PlanModifiers:       replace,
			},
			"policy_namespace": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "The schema's namespace, such as `chrome.users.apps`. Derived from `policy_schema` when omitted.",
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplaceIfConfigured()},
			},
			"group_ids": schema.ListAttribute{
				Required:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "The groups in priority order, by email or ID.",
				Validators:          []validator.List{listvalidator.SizeAtLeast(1), listvalidator.UniqueValues()},
			},
		},
		Blocks: map[string]schema.Block{
			"policy_target_key": schema.ListNestedBlock{
				MarkdownDescription: "The app the ordering is for.",
				Validators:          []validator.List{listvalidator.SizeBetween(1, 1)},
				PlanModifiers:       []planmodifier.List{listplanmodifier.RequiresReplace()},
				NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
					"target_resource": schema.StringAttribute{
						Required:            true,
						MarkdownDescription: "Usually empty for app orderings; Google fills it in.",
					},
					"additional_target_key_names": schema.MapAttribute{
						Optional:            true,
						ElementType:         types.StringType,
						MarkdownDescription: "Keys that select the app, such as `{ app_id = \"chrome:...\" }`.",
					},
				}},
			},
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Read: true, Update: true}),
		},
	}
}

func (r *chromePriorityResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *chromePriorityResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan chromePriorityModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.PolicyNamespace.IsUnknown() && !plan.PolicySchema.IsUnknown() {
		plan.PolicyNamespace = types.StringValue(chromeNamespace(plan.PolicySchema.ValueString()))
		resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
	}
	if !req.Plan.Raw.Equal(req.State.Raw) {
		checkScopes(ctx, &resp.Diagnostics, r.client, "googleworkspace_chrome_policy_group_priority_ordering",
			workspace.OpChromeUpdatePriority, workspace.OpChromeListPriority)
	}
}

func (m *chromePriorityModel) targetKey(ctx context.Context, diags *diag.Diagnostics) *cp.GoogleChromePolicyVersionsV1PolicyTargetKey {
	tk := &cp.GoogleChromePolicyVersionsV1PolicyTargetKey{}
	for _, e := range m.PolicyTargetKey.Elements() {
		o := e.(types.Object).Attributes()
		tk.TargetResource = o["target_resource"].(types.String).ValueString()
		keys := map[string]string{}
		diags.Append(o["additional_target_key_names"].(types.Map).ElementsAs(ctx, &keys, false)...)
		if len(keys) > 0 {
			tk.AdditionalTargetKeys = keys
		}
	}
	return tk
}

func (r *chromePriorityResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan chromePriorityModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	timeout, d := plan.Timeouts.Create(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	r.write(ctx, timeout, &plan, &resp.Diagnostics, func(forms []byte) {
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, privateGroupForms, forms)...)
	})
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	}
}

func (r *chromePriorityResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan chromePriorityModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	timeout, d := plan.Timeouts.Update(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	r.write(ctx, timeout, &plan, &resp.Diagnostics, func(forms []byte) {
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, privateGroupForms, forms)...)
	})
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	}
}

func (r *chromePriorityResource) write(ctx context.Context, timeout time.Duration, plan *chromePriorityModel,
	diags *diag.Diagnostics, saveForms func([]byte)) {
	if diags.HasError() || !requireClient(r.client, diags) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	var groups []string
	diags.Append(plan.GroupIDs.ElementsAs(ctx, &groups, false)...)
	ids := make([]string, len(groups))
	forms := map[string]string{}
	seen := map[string]string{}
	for i, g := range groups {
		grp, err := getGroupAfterWrite(ctx, c, g)
		if err != nil {
			addAPIError(ctx, diags, c, "Finding group "+g+" failed", err)
			return
		}
		if other, dup := seen[grp.Id]; dup {
			diags.AddAttributeError(path.Root("group_ids"), "Duplicate group",
				fmt.Sprintf("%s and %s are the same group.", other, g))
			return
		}
		seen[grp.Id] = g
		ids[i], forms[g] = grp.Id, grp.Id
	}
	tk := plan.targetKey(ctx, diags)
	schemaName := plan.PolicySchema.ValueString()
	ns := plan.PolicyNamespace.ValueString()
	if ns == "" {
		ns = chromeNamespace(schemaName)
	}
	label := "the group priority ordering for " + schemaName
	// After an import with emails, the order may already be right.
	if current, err := listPriority(ctx, c, schemaName, ns, tk); err == nil && strings.Join(current, ",") == strings.Join(ids, ",") {
		b, _ := json.Marshal(forms)
		saveForms(b)
		plan.PolicyNamespace = types.StringValue(ns)
		plan.ID = types.StringValue(priorityID(schemaName, tk))
		return
	}
	if err := c.WaitChromeWrite(ctx); err != nil {
		diags.AddError("Setting "+label+" timed out", err.Error())
		return
	}
	err := c.Call(ctx, workspace.OpChromeUpdatePriority, workspace.Idempotent, func(ctx context.Context) error {
		_, err := c.ChromePolicy.Customers.Policies.Groups.UpdateGroupPriorityOrdering(chromeCustomer(c),
			&cp.GoogleChromePolicyVersionsV1UpdateGroupPriorityOrderingRequest{
				PolicySchema: schemaName, PolicyNamespace: ns, PolicyTargetKey: tk, GroupIds: ids,
			}).Context(ctx).Do()
		return err
	})
	if err != nil {
		if workspace.KindOf(err) == workspace.KindInvalid {
			diags.AddError("Setting "+label+" failed", "Google needs every group that sets this policy for the app in "+
				"group_ids, and no others.\n\n"+explain(ctx, c, err))
			return
		}
		addAPIError(ctx, diags, c, "Setting "+label+" failed", err)
		return
	}
	err = c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		got, err := listPriority(ctx, c, schemaName, ns, tk)
		if err != nil {
			return false, err
		}
		return strings.Join(got, ",") == strings.Join(ids, ","), nil
	}, workspace.WriteLag())
	if errors.Is(err, workspace.ErrNotConverged) {
		notConvergedWarning(diags, label)
	} else if err != nil {
		addAPIError(ctx, diags, c, "Reading "+label+" after setting it failed", err)
		return
	}
	b, _ := json.Marshal(forms)
	saveForms(b)
	plan.PolicyNamespace = types.StringValue(ns)
	plan.ID = types.StringValue(priorityID(schemaName, tk))
}

func priorityID(schemaName string, tk *cp.GoogleChromePolicyVersionsV1PolicyTargetKey) string {
	id := schemaName + ":" + tk.TargetResource
	if len(tk.AdditionalTargetKeys) > 0 {
		var kv []string
		for _, k := range sortedKeys(tk.AdditionalTargetKeys) {
			kv = append(kv, k+"="+tk.AdditionalTargetKeys[k])
		}
		id += ":" + strings.Join(kv, "+")
	}
	return id
}

func listPriority(ctx context.Context, c *workspace.Client, schemaName, ns string, tk *cp.GoogleChromePolicyVersionsV1PolicyTargetKey) ([]string, error) {
	var ids []string
	err := c.Call(ctx, workspace.OpChromeListPriority, workspace.Idempotent, func(ctx context.Context) error {
		r, err := c.ChromePolicy.Customers.Policies.Groups.ListGroupPriorityOrdering(chromeCustomer(c),
			&cp.GoogleChromePolicyVersionsV1ListGroupPriorityOrderingRequest{
				PolicySchema: schemaName, PolicyNamespace: ns, PolicyTargetKey: tk,
			}).Context(ctx).Do()
		if err != nil {
			return err
		}
		ids = r.GroupIds
		return nil
	})
	return ids, err
}

func (r *chromePriorityResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state chromePriorityModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Read(ctx, defaultReadTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	tk := state.targetKey(ctx, &resp.Diagnostics)
	ids, err := listPriority(ctx, r.client, state.PolicySchema.ValueString(), state.PolicyNamespace.ValueString(), tk)
	if k := workspace.KindOf(err); k == workspace.KindNotFound ||
		(k == workspace.KindInvalid && strings.Contains(strings.ToLower(err.Error()), "not configured")) {
		// Google answers 400 "not configured on any Groups" when no group
		// sets a policy for the app any more.
		removedWarning(&resp.Diagnostics, "The group priority ordering for "+state.PolicySchema.ValueString())
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, "Reading the group priority ordering for "+state.PolicySchema.ValueString()+" failed", err)
		return
	}
	// Keep each group in the form it was written.
	forms := map[string]string{}
	if b, d := req.Private.GetKey(ctx, privateGroupForms); !d.HasError() && len(b) > 0 {
		_ = json.Unmarshal(b, &forms)
	}
	byID := map[string]string{}
	for form, id := range forms {
		byID[id] = form
	}
	out := make([]string, len(ids))
	for i, id := range ids {
		if form, ok := byID[id]; ok {
			out[i] = form
		} else {
			out[i] = id
		}
	}
	list, d := types.ListValueFrom(ctx, types.StringType, out)
	resp.Diagnostics.Append(d...)
	state.GroupIDs = list
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Delete only forgets the ordering; Google can't clear one.
func (r *chromePriorityResource) Delete(_ context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.Diagnostics.AddWarning("The group priority ordering stays in Google",
		"Google can't clear an ordering, so this only removes it from the Terraform state.")
}

// ImportState takes "<policy_schema>:<target_resource>[:<key>=<value>[+...]]".
func (r *chromePriorityResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.SplitN(strings.TrimSpace(req.ID), ":", 3)
	if len(parts) < 2 || parts[0] == "" {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("%q isn't an ordering ID. Use \"<policy_schema>:<target_resource>\" "+
			"or \"<policy_schema>:<target_resource>:app_id=<app>\".", req.ID))
		return
	}
	keys := map[string]attr.Value{}
	if len(parts) == 3 {
		for _, kv := range strings.Split(parts[2], "+") {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("%q isn't a key=value pair.", kv))
				return
			}
			keys[k] = types.StringValue(v)
		}
	}
	tk := types.ObjectValueMust(chromePriorityTargetType.AttrTypes, map[string]attr.Value{
		"target_resource": types.StringValue(parts[1]), "additional_target_key_names": types.MapValueMust(types.StringType, keys),
	})
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), strings.TrimSpace(req.ID))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("policy_schema"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("policy_namespace"), chromeNamespace(parts[0]))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("policy_target_key"), types.ListValueMust(chromePriorityTargetType, []attr.Value{tk}))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("group_ids"), types.ListValueMust(types.StringType, []attr.Value{}))...)
}
