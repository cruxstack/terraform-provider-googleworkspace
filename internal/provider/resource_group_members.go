// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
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
	_ resource.ResourceWithConfigure      = &groupMembersResource{}
	_ resource.ResourceWithImportState    = &groupMembersResource{}
	_ resource.ResourceWithModifyPlan     = &groupMembersResource{}
	_ resource.ResourceWithValidateConfig = &groupMembersResource{}
)

// privateMemberIDs maps each configured address to the member ID it
// resolved to, so aliases and old addresses keep matching their member.
const privateMemberIDs = "member_ids"

// NewGroupMembersResource returns the googleworkspace_group_members resource.
func NewGroupMembersResource() resource.Resource { return &groupMembersResource{} }

type groupMembersResource struct {
	client *workspace.Client
}

type groupMembersModel struct {
	ID       types.String   `tfsdk:"id"`
	GroupID  types.String   `tfsdk:"group_id"`
	Members  types.Set      `tfsdk:"members"`
	Timeouts timeouts.Value `tfsdk:"timeouts"`
}

type memberEntry struct {
	Email            types.String `tfsdk:"email"`
	Role             types.String `tfsdk:"role"`
	DeliverySettings types.String `tfsdk:"delivery_settings"`
}

var memberEntryType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"email":             types.StringType,
	"role":              types.StringType,
	"delivery_settings": types.StringType,
}}

type privateGetter interface {
	GetKey(context.Context, string) ([]byte, diag.Diagnostics)
}

type privateSetter interface {
	SetKey(context.Context, string, []byte) diag.Diagnostics
}

func (r *groupMembersResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group_members"
}

func (r *groupMembersResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Every member of a group. Authoritative: members not listed are removed, including when " +
			"this resource is first created for a group that already has members, so import it first to see them. " +
			"Members are matched by ID, so an alias works. Whole-domain (`CUSTOMER`) members can't be listed and are " +
			"left alone. Needs `admin.directory.group.member` or `admin.directory.group`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The group ID.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"group_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The group: its ID or email address.",
			},
		},
		Blocks: map[string]schema.Block{
			"members": schema.SetNestedBlock{
				MarkdownDescription: "The members.",
				NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
					"email": schema.StringAttribute{
						Required:            true,
						MarkdownDescription: "The member's address, in lowercase. An alias works.",
						Validators: []validator.String{
							stringvalidator.RegexMatches(emailRE, "must be an email address"),
							stringvalidator.RegexMatches(lowercaseRE, "must be lowercase; Google stores addresses in lowercase"),
						},
					},
					"role": schema.StringAttribute{
						Optional:            true,
						MarkdownDescription: "`MANAGER` or `OWNER`. Omit for `MEMBER`.",
						Validators:          []validator.String{stringvalidator.OneOf(memberRoles...)},
					},
					"delivery_settings": schema.StringAttribute{
						Optional: true,
						MarkdownDescription: "Email delivery: `ALL_MAIL`, `DAILY`, `DIGEST`, `DISABLED` or `NONE`. Omit to " +
							"leave it alone; Google's list of members doesn't include it, so it isn't checked for drift.",
						Validators: []validator.String{stringvalidator.OneOf(memberDeliverySettings...)},
					},
				}},
			},
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Read: true, Update: true, Delete: true}),
		},
	}
}

func (r *groupMembersResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *groupMembersResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m groupMembersModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	entries, ok := memberEntries(ctx, m.Members, &resp.Diagnostics)
	if !ok {
		return
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if e.Email.IsUnknown() {
			continue
		}
		if seen[e.Email.ValueString()] {
			resp.Diagnostics.AddAttributeError(path.Root("members"), "Duplicate member",
				fmt.Sprintf("%s is listed more than once.", e.Email.ValueString()))
		}
		seen[e.Email.ValueString()] = true
	}
}

func (r *groupMembersResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	const what = "googleworkspace_group_members"
	switch {
	case req.Plan.Raw.IsNull():
		checkScopes(ctx, &resp.Diagnostics, r.client, what, workspace.OpMemberDelete)
		return
	case req.State.Raw.IsNull():
		checkScopes(ctx, &resp.Diagnostics, r.client, what, workspace.OpMemberList, workspace.OpMemberInsert, workspace.OpMemberDelete)
		return
	}
	var plan, state groupMembersModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.GroupID.IsUnknown() {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("group_id"))
	} else if same, err := sameGroupAtPlan(ctx, r.client, plan.GroupID.ValueString(), state.GroupID.ValueString(), state.ID.ValueString()); err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, "Checking group "+plan.GroupID.ValueString()+" failed", err)
	} else if !same {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("group_id"))
	}
	if !plan.Members.Equal(state.Members) {
		checkScopes(ctx, &resp.Diagnostics, r.client, what, workspace.OpMemberInsert, workspace.OpMemberPatch, workspace.OpMemberDelete)
	}
}

func (r *groupMembersResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan groupMembersModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Create(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	r.sync(ctx, timeout, &plan, nil, nil, "", &resp.State, resp.Private, &resp.Diagnostics)
}

func (r *groupMembersResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state groupMembersModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Update(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	prior, _ := memberEntries(ctx, state.Members, &resp.Diagnostics)
	ids := loadMemberIDs(ctx, req.Private)
	stateGroup := ""
	if !strings.EqualFold(plan.GroupID.ValueString(), state.GroupID.ValueString()) {
		stateGroup = state.ID.ValueString()
	}
	r.sync(ctx, timeout, &plan, prior, ids, stateGroup, &resp.State, resp.Private, &resp.Diagnostics)
}

func loadMemberIDs(ctx context.Context, p privateGetter) map[string]string {
	ids := map[string]string{}
	if b, d := p.GetKey(ctx, privateMemberIDs); !d.HasError() && len(b) > 0 {
		_ = json.Unmarshal(b, &ids)
	}
	return ids
}

// sync makes the group's members match plan, matching members by ID.
func (r *groupMembersResource) sync(ctx context.Context, timeout time.Duration, plan *groupMembersModel, prior []memberEntry,
	ids map[string]string, confirmGroup string, out interface {
		Set(context.Context, any) diag.Diagnostics
	}, private privateSetter, diags *diag.Diagnostics) {
	if !requireClient(r.client, diags) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	if confirmGroup != "" {
		if err := confirmSameGroup(ctx, c, plan.GroupID.ValueString(), confirmGroup); err != nil {
			addAPIError(ctx, diags, c, "Checking group "+plan.GroupID.ValueString()+" failed", err)
			return
		}
	}
	g, err := getGroupAfterWrite(ctx, c, plan.GroupID.ValueString())
	if err != nil {
		addAPIError(ctx, diags, c, "Finding group "+plan.GroupID.ValueString()+" failed", err)
		return
	}
	label := "members of group " + g.Email
	want, ok := memberEntries(ctx, plan.Members, diags)
	if !ok {
		diags.AddError("Members aren't known", "The members of a group must be known at apply time.")
		return
	}
	priorDelivery := map[string]string{}
	for _, p := range prior {
		priorDelivery[p.Email.ValueString()] = p.DeliverySettings.ValueString()
	}
	have, err := listMembers(ctx, c, g.Id)
	if err != nil {
		addAPIError(ctx, diags, c, "Listing "+label+" failed", err)
		return
	}
	haveByID, haveByEmail := map[string]*admin.Member{}, map[string]*admin.Member{}
	for _, m := range have {
		haveByID[m.Id] = m
		haveByEmail[strings.ToLower(m.Email)] = m
	}

	// Resolve each configured address to the member it is, or add it.
	newIDs := map[string]string{}
	wantRole := map[string]string{}
	for _, w := range want {
		email := w.Email.ValueString()
		role := w.Role.ValueString()
		if role == "" {
			role = "MEMBER"
		}
		delivery := w.DeliverySettings.ValueString()
		m := haveByEmail[email]
		if m == nil && ids[email] != "" {
			m = haveByID[ids[email]]
		}
		if m == nil {
			// An alias of an existing member, or a member the list hasn't
			// caught up with.
			if found, gerr := getMember(ctx, c, g.Id, email); gerr == nil {
				m = found
			}
		}
		if m == nil {
			var created *admin.Member
			err := c.Call(ctx, workspace.OpMemberInsert, workspace.Insert, func(ctx context.Context) error {
				res, err := c.Directory.Members.Insert(g.Id, &admin.Member{Email: email, Role: role, DeliverySettings: delivery}).Context(ctx).Do()
				created = res
				return err
			})
			if workspace.IsConflict(err) {
				if found, gerr := getMember(ctx, c, g.Id, email); gerr == nil {
					m, err = found, nil
				}
			}
			if err != nil {
				addAPIError(ctx, diags, c, "Adding "+email+" to group "+g.Email+" failed", err)
				return
			}
			if m == nil {
				if created.Id == "" {
					if found, gerr := getMember(ctx, c, g.Id, email); gerr == nil {
						created = found
					}
				}
				newIDs[email], wantRole[created.Id] = created.Id, role
				continue
			}
		}
		newIDs[email], wantRole[m.Id] = m.Id, role
		patch := &admin.Member{}
		if m.Role != role {
			patch.Role = role
		}
		if delivery != "" && delivery != priorDelivery[email] {
			patch.DeliverySettings = delivery
		}
		if patch.Role != "" || patch.DeliverySettings != "" {
			err := c.Call(ctx, workspace.OpMemberPatch, workspace.Idempotent, func(ctx context.Context) error {
				_, err := c.Directory.Members.Patch(g.Id, m.Id, patch).Context(ctx).Do()
				return err
			})
			if err != nil {
				addAPIError(ctx, diags, c, "Updating "+email+" in group "+g.Email+" failed", err)
				return
			}
		}
	}
	for id, m := range haveByID {
		if _, keep := wantRole[id]; keep || m.Type == "CUSTOMER" {
			continue
		}
		if err := deleteMember(ctx, c, g.Id, id); err != nil {
			addAPIError(ctx, diags, c, "Removing "+m.Email+" from group "+g.Email+" failed", err)
			return
		}
	}

	err = c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		ms, err := listMembers(ctx, c, g.Id)
		if err != nil {
			return false, err
		}
		n := 0
		for _, m := range ms {
			if m.Type == "CUSTOMER" {
				continue
			}
			n++
			if role, ok := wantRole[m.Id]; !ok || m.Role != role {
				return false, nil
			}
		}
		return n == len(wantRole), nil
	}, workspace.WriteLag())
	if errors.Is(err, workspace.ErrNotConverged) {
		notConvergedWarning(diags, label)
	} else if err != nil {
		addAPIError(ctx, diags, c, "Reading "+label+" after updating them failed", err)
		return
	}
	b, _ := json.Marshal(newIDs)
	diags.Append(private.SetKey(ctx, privateMemberIDs, b)...)
	plan.ID = types.StringValue(g.Id)
	diags.Append(out.Set(ctx, plan)...)
}

func (r *groupMembersResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state groupMembersModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Read(ctx, defaultReadTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	gid := state.ID.ValueString()
	var ms []*admin.Member
	gone, err := confirmGone(ctx, c, func(ctx context.Context) error {
		var err error
		ms, err = listMembers(ctx, c, gid)
		return err
	})
	if gone {
		removedWarning(&resp.Diagnostics, "The group "+state.GroupID.ValueString())
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, c, "Listing members of group "+state.GroupID.ValueString()+" failed", err)
		return
	}
	prior, _ := memberEntries(ctx, state.Members, &resp.Diagnostics)
	priorBy := map[string]memberEntry{}
	for _, p := range prior {
		priorBy[p.Email.ValueString()] = p
	}
	emailByID := map[string]string{}
	for email, id := range loadMemberIDs(ctx, req.Private) {
		emailByID[id] = email
	}
	var entries []attr.Value
	for _, m := range ms {
		if m.Type == "CUSTOMER" {
			continue
		}
		email := strings.ToLower(m.Email)
		if configured, ok := emailByID[m.Id]; ok {
			email = configured
		}
		p, known := priorBy[email]
		role := types.StringValue(m.Role)
		if m.Role == "MEMBER" && (!known || p.Role.IsNull()) {
			role = types.StringNull()
		}
		delivery := types.StringNull()
		if known {
			delivery = p.DeliverySettings
		}
		entries = append(entries, types.ObjectValueMust(memberEntryType.AttrTypes, map[string]attr.Value{
			"email": types.StringValue(email), "role": role, "delivery_settings": delivery,
		}))
	}
	set, d := types.SetValue(memberEntryType, entries)
	resp.Diagnostics.Append(d...)
	state.Members = set
	if state.GroupID.IsNull() {
		state.GroupID = types.StringValue(gid)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *groupMembersResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state groupMembersModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Delete(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ids := loadMemberIDs(ctx, req.Private)
	entries, _ := memberEntries(ctx, state.Members, &resp.Diagnostics)
	var keys []string
	for _, e := range entries {
		key := e.Email.ValueString()
		if id := ids[key]; id != "" {
			key = id
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if err := deleteMember(ctx, r.client, state.ID.ValueString(), key); err != nil {
			addAPIError(ctx, &resp.Diagnostics, r.client, "Removing member "+key+" failed", err)
			return
		}
	}
}

func (r *groupMembersResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	key := strings.TrimPrefix(strings.TrimSpace(req.ID), "groups/")
	g, err := getGroup(ctx, r.client, key)
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, fmt.Sprintf("Importing members of group %q failed", key), err)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), g.Id)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("group_id"), key)...)
}

func listMembers(ctx context.Context, c *workspace.Client, gid string) ([]*admin.Member, error) {
	var out []*admin.Member
	token := ""
	for {
		var page *admin.Members
		err := c.Call(ctx, workspace.OpMemberList, workspace.Idempotent, func(ctx context.Context) error {
			call := c.Directory.Members.List(gid).MaxResults(200).Context(ctx)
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
		out = append(out, page.Members...)
		if token = page.NextPageToken; token == "" {
			return out, nil
		}
	}
}

func memberEntries(ctx context.Context, s types.Set, diags *diag.Diagnostics) ([]memberEntry, bool) {
	if s.IsNull() {
		return nil, true
	}
	if s.IsUnknown() {
		return nil, false
	}
	var out []memberEntry
	d := s.ElementsAs(ctx, &out, false)
	diags.Append(d...)
	return out, !d.HasError()
}

// getGroupAfterWrite reads a group that may have been created in this apply.
func getGroupAfterWrite(ctx context.Context, c *workspace.Client, key string) (*admin.Group, error) {
	var g *admin.Group
	err := c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		var err error
		g, err = getGroup(ctx, c, key)
		return err == nil, err
	}, workspace.WriteLag())
	return g, err
}
