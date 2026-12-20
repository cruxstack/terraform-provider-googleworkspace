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
	_ resource.ResourceWithConfigure   = &groupMemberResource{}
	_ resource.ResourceWithImportState = &groupMemberResource{}
	_ resource.ResourceWithModifyPlan  = &groupMemberResource{}
)

var (
	memberRoles            = []string{"MEMBER", "MANAGER", "OWNER"}
	memberDeliverySettings = []string{"ALL_MAIL", "DAILY", "DIGEST", "DISABLED", "NONE"}
)

// NewGroupMemberResource returns the googleworkspace_group_member resource.
func NewGroupMemberResource() resource.Resource { return &groupMemberResource{} }

type groupMemberResource struct {
	client *workspace.Client
}

type groupMemberModel struct {
	ID               types.String   `tfsdk:"id"`
	GroupID          types.String   `tfsdk:"group_id"`
	Email            fwtypes.Email  `tfsdk:"email"`
	Role             types.String   `tfsdk:"role"`
	Type             types.String   `tfsdk:"type"`
	DeliverySettings types.String   `tfsdk:"delivery_settings"`
	Status           types.String   `tfsdk:"status"`
	MemberID         types.String   `tfsdk:"member_id"`
	Timeouts         timeouts.Value `tfsdk:"timeouts"`
}

func (r *groupMemberResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group_member"
}

func (r *groupMemberResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "One member of a group. Other members are left alone; use `googleworkspace_group_members` " +
			"to manage the whole list. Needs `admin.directory.group.member` or `admin.directory.group`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "`groups/<group ID>/members/<member ID>`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"group_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The group: its ID or email address.",
			},
			"email": schema.StringAttribute{
				Required:            true,
				CustomType:          fwtypes.EmailType{},
				MarkdownDescription: "The member's address: a user, group or external address. An alias works; the member is tracked by ID.",
				Validators:          []validator.String{stringvalidator.RegexMatches(emailRE, "must be an email address")},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIf(caseInsensitiveChange, "Changing the member replaces it.", "Changing the member replaces it."),
				},
			},
			"role": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "`MEMBER` (Google's default), `MANAGER` or `OWNER`.",
				Validators:          []validator.String{stringvalidator.OneOf(memberRoles...)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"type": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "`USER`, `GROUP`, `CUSTOMER` or `EXTERNAL`, as Google works it out from the address.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"delivery_settings": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Email delivery: `ALL_MAIL` (Google's default), `DAILY`, `DIGEST`, `DISABLED` or `NONE`.",
				Validators:          []validator.String{stringvalidator.OneOf(memberDeliverySettings...)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"status": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The member's status, such as `ACTIVE`.",
			},
			"member_id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The member's unique ID.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Read: true, Update: true, Delete: true}),
		},
	}
}

func (r *groupMemberResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *groupMemberResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	const what = "googleworkspace_group_member"
	switch {
	case req.Plan.Raw.IsNull():
		checkScopes(ctx, &resp.Diagnostics, r.client, what, workspace.OpMemberDelete)
		return
	case req.State.Raw.IsNull():
		checkScopes(ctx, &resp.Diagnostics, r.client, what, workspace.OpMemberInsert, workspace.OpMemberGet)
		return
	}
	var plan, state groupMemberModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.GroupID.IsUnknown() {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("group_id"))
	} else if same, err := sameGroupAtPlan(ctx, r.client, plan.GroupID.ValueString(), state.GroupID.ValueString(), groupIDFromMemberID(state.ID.ValueString())); err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, "Checking group "+plan.GroupID.ValueString()+" failed", err)
	} else if !same {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("group_id"))
	}
	if !plan.Role.Equal(state.Role) || !plan.DeliverySettings.Equal(state.DeliverySettings) {
		checkScopes(ctx, &resp.Diagnostics, r.client, what, workspace.OpMemberPatch)
	}
}

func groupIDFromMemberID(id string) string {
	rest, ok := strings.CutPrefix(id, "groups/")
	if !ok {
		return ""
	}
	gid, _, _ := strings.Cut(rest, "/members/")
	return gid
}

func memberResourceID(gid, mid string) string { return "groups/" + gid + "/members/" + mid }

func (r *groupMemberResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var plan groupMemberModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := plan.Timeouts.Create(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	email := strings.ToLower(plan.Email.ValueString())
	label := fmt.Sprintf("member %s of group %s", email, plan.GroupID.ValueString())

	g, err := getGroupAfterWrite(ctx, c, plan.GroupID.ValueString())
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, c, "Finding group "+plan.GroupID.ValueString()+" failed", err)
		return
	}
	body := &admin.Member{Email: email}
	if known(plan.Role) {
		body.Role = plan.Role.ValueString()
	}
	if known(plan.DeliverySettings) {
		body.DeliverySettings = plan.DeliverySettings.ValueString()
	}
	var created *admin.Member
	err = c.Call(ctx, workspace.OpMemberInsert, workspace.Insert, func(ctx context.Context) error {
		m, err := c.Directory.Members.Insert(g.Id, body).Context(ctx).Do()
		created = m
		return err
	})
	var we *workspace.Error
	if errors.As(err, &we) && we.Ambiguous {
		// Adopt only a membership that matches what was sent.
		if m, gerr := getMember(ctx, c, g.Id, email); gerr == nil && memberReflects(m, body) {
			created, err = m, nil
		}
	}
	if err != nil {
		if workspace.IsConflict(err) {
			resp.Diagnostics.AddError("Adding "+label+" failed: already a member",
				importHint("googleworkspace_group_member", g.Email+"/"+email)+"\n\n"+explain(ctx, c, err))
			return
		}
		addAPIError(ctx, &resp.Diagnostics, c, "Adding "+label+" failed", err)
		return
	}
	mid := created.Id
	if mid == "" {
		// Google sometimes answers an insert without the member ID.
		if m, gerr := getMember(ctx, c, g.Id, email); gerr == nil {
			mid = m.Id
		}
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), memberResourceID(g.Id, mid))...)
	final := created
	err = c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		m, err := getMember(ctx, c, g.Id, email)
		if err != nil {
			return false, err
		}
		if memberReflects(m, body) {
			final = m
			return true, nil
		}
		return false, nil
	}, workspace.WriteLag())
	if errors.Is(err, workspace.ErrNotConverged) {
		notConvergedWarning(&resp.Diagnostics, label)
		overlayMember(final, body)
	} else if err != nil {
		addAPIError(ctx, &resp.Diagnostics, c, "Reading "+label+" after adding it failed", err)
		return
	}
	if final.Id == "" {
		final.Id = mid
	}
	plan.fromAPI(g.Id, final)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *groupMemberResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state groupMemberModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Read(ctx, defaultReadTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	gid := groupIDFromMemberID(state.ID.ValueString())
	mid := strings.TrimPrefix(state.ID.ValueString(), "groups/"+gid+"/members/")
	var m *admin.Member
	gone, err := confirmGone(ctx, r.client, func(ctx context.Context) error {
		var err error
		m, err = getMember(ctx, r.client, gid, mid)
		return err
	})
	if gone {
		removedWarning(&resp.Diagnostics, "Group member "+state.Email.ValueString())
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, "Reading group member "+state.Email.ValueString()+" failed", err)
		return
	}
	state.fromAPI(gid, m)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *groupMemberResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var plan, state groupMemberModel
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
	gid := groupIDFromMemberID(state.ID.ValueString())
	mid := strings.TrimPrefix(state.ID.ValueString(), "groups/"+gid+"/members/")
	label := "group member " + state.Email.ValueString()
	if !strings.EqualFold(plan.GroupID.ValueString(), state.GroupID.ValueString()) {
		if err := confirmSameGroup(ctx, c, plan.GroupID.ValueString(), gid); err != nil {
			addAPIError(ctx, &resp.Diagnostics, c, "Checking group "+plan.GroupID.ValueString()+" failed", err)
			return
		}
	}
	body := &admin.Member{}
	if !plan.Role.Equal(state.Role) && known(plan.Role) {
		body.Role = plan.Role.ValueString()
	}
	if !plan.DeliverySettings.Equal(state.DeliverySettings) && known(plan.DeliverySettings) {
		body.DeliverySettings = plan.DeliverySettings.ValueString()
	}
	if body.Role != "" || body.DeliverySettings != "" {
		err := c.Call(ctx, workspace.OpMemberPatch, workspace.Idempotent, func(ctx context.Context) error {
			_, err := c.Directory.Members.Patch(gid, mid, body).Context(ctx).Do()
			return err
		})
		if err != nil {
			addAPIError(ctx, &resp.Diagnostics, c, "Updating "+label+" failed", err)
			return
		}
	}
	var final *admin.Member
	err := c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		m, err := getMember(ctx, c, gid, mid)
		if err != nil {
			return false, err
		}
		final = m
		return memberReflects(m, body), nil
	}, workspace.WriteLag())
	if errors.Is(err, workspace.ErrNotConverged) && final != nil {
		notConvergedWarning(&resp.Diagnostics, label)
		overlayMember(final, body)
	} else if err != nil {
		addAPIError(ctx, &resp.Diagnostics, c, "Reading "+label+" after updating it failed", err)
		return
	}
	plan.fromAPI(gid, final)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *groupMemberResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var state groupMemberModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := state.Timeouts.Delete(ctx, defaultTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	gid := groupIDFromMemberID(state.ID.ValueString())
	mid := strings.TrimPrefix(state.ID.ValueString(), "groups/"+gid+"/members/")
	if err := deleteMember(ctx, c, gid, mid); err != nil {
		addAPIError(ctx, &resp.Diagnostics, c, "Removing group member "+state.Email.ValueString()+" failed", err)
		return
	}
	waitGone(ctx, c, func(ctx context.Context) error { _, err := getMember(ctx, c, gid, mid); return err })
}

func (r *groupMemberResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	id := strings.TrimSpace(req.ID)
	var groupKey, memberKey string
	if gid := groupIDFromMemberID(id); gid != "" {
		groupKey, memberKey = gid, strings.TrimPrefix(id, "groups/"+gid+"/members/")
	} else if g, m, ok := strings.Cut(id, "/"); ok {
		groupKey, memberKey = g, m
	}
	if groupKey == "" || memberKey == "" {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("%q isn't a member ID. Use \"<group>/<member>\", "+
			"such as \"team@example.com/alice@example.com\", or \"groups/<group ID>/members/<member ID>\".", req.ID))
		return
	}
	g, err := getGroup(ctx, r.client, groupKey)
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, fmt.Sprintf("Importing member %q failed", id), err)
		return
	}
	m, err := getMember(ctx, r.client, g.Id, memberKey)
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, fmt.Sprintf("Importing member %q failed", id), err)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), memberResourceID(g.Id, m.Id))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("group_id"), groupKey)...)
}

func getMember(ctx context.Context, c *workspace.Client, gid, key string) (*admin.Member, error) {
	var m *admin.Member
	err := c.Call(ctx, workspace.OpMemberGet, workspace.Idempotent, func(ctx context.Context) error {
		r, err := c.Directory.Members.Get(gid, key).Context(ctx).Do()
		m = r
		return err
	})
	return m, err
}

func deleteMember(ctx context.Context, c *workspace.Client, gid, key string) error {
	err := c.Call(ctx, workspace.OpMemberDelete, workspace.Idempotent, func(ctx context.Context) error {
		return c.Directory.Members.Delete(gid, key).Context(ctx).Do()
	})
	if workspace.IsNotFound(err) {
		return nil
	}
	return err
}

func memberReflects(m, body *admin.Member) bool {
	return (body.Role == "" || m.Role == body.Role) && (body.DeliverySettings == "" || m.DeliverySettings == body.DeliverySettings)
}

func (m *groupMemberModel) fromAPI(gid string, mem *admin.Member) {
	m.ID = types.StringValue(memberResourceID(gid, mem.Id))
	if m.GroupID.IsNull() || m.GroupID.IsUnknown() {
		m.GroupID = types.StringValue(gid)
	}
	// The member is tracked by ID, so an alias or an old address in the
	// configuration stays as written; Google reports the primary address.
	if m.Email.IsNull() || m.Email.IsUnknown() {
		m.Email = fwtypes.EmailValue(strings.ToLower(mem.Email))
	}
	m.Role = types.StringValue(mem.Role)
	m.Type = types.StringValue(mem.Type)
	m.DeliverySettings = types.StringValue(mem.DeliverySettings)
	m.Status = types.StringValue(mem.Status)
	m.MemberID = types.StringValue(mem.Id)
}

// overlayMember applies what was written to a stale read.
func overlayMember(m, body *admin.Member) {
	if body.Role != "" {
		m.Role = body.Role
	}
	if body.DeliverySettings != "" {
		m.DeliverySettings = body.DeliverySettings
	}
}
