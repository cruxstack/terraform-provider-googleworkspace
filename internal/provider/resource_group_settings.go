// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"google.golang.org/api/groupssettings/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/provider/fwtypes"
	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

var (
	_ resource.ResourceWithConfigure      = &groupSettingsResource{}
	_ resource.ResourceWithImportState    = &groupSettingsResource{}
	_ resource.ResourceWithModifyPlan     = &groupSettingsResource{}
	_ resource.ResourceWithValidateConfig = &groupSettingsResource{}
)

// groupSetting maps one attribute to a field of the Groups Settings API.
type groupSetting struct {
	attr   string
	field  string
	isBool bool
	values []string
	maxLen int
	desc   string
}

var groupSettings = []groupSetting{
	{attr: "who_can_join", field: "WhoCanJoin", values: []string{"ANYONE_CAN_JOIN", "ALL_IN_DOMAIN_CAN_JOIN", "INVITED_CAN_JOIN", "CAN_REQUEST_TO_JOIN"}, desc: "Who can join the group."},
	{attr: "who_can_view_membership", field: "WhoCanViewMembership", values: []string{"ALL_IN_DOMAIN_CAN_VIEW", "ALL_MEMBERS_CAN_VIEW", "ALL_MANAGERS_CAN_VIEW", "ALL_OWNERS_CAN_VIEW"}, desc: "Who can view the member list."},
	{attr: "who_can_view_group", field: "WhoCanViewGroup", values: []string{"ANYONE_CAN_VIEW", "ALL_IN_DOMAIN_CAN_VIEW", "ALL_MEMBERS_CAN_VIEW", "ALL_MANAGERS_CAN_VIEW", "ALL_OWNERS_CAN_VIEW"}, desc: "Who can view conversations."},
	{attr: "who_can_post_message", field: "WhoCanPostMessage", values: []string{"NONE_CAN_POST", "ALL_MANAGERS_CAN_POST", "ALL_MEMBERS_CAN_POST", "ALL_OWNERS_CAN_POST", "ALL_IN_DOMAIN_CAN_POST", "ANYONE_CAN_POST"}, desc: "Who can post. `NONE_CAN_POST` needs `archive_only = true`, and `archive_only = true` forces `NONE_CAN_POST`."},
	{attr: "who_can_leave_group", field: "WhoCanLeaveGroup", values: []string{"ALL_MANAGERS_CAN_LEAVE", "ALL_MEMBERS_CAN_LEAVE", "ALL_OWNERS_CAN_LEAVE", "NONE_CAN_LEAVE"}, desc: "Who can leave the group."},
	{attr: "who_can_contact_owner", field: "WhoCanContactOwner", values: []string{"ALL_IN_DOMAIN_CAN_CONTACT", "ALL_MANAGERS_CAN_CONTACT", "ALL_MEMBERS_CAN_CONTACT", "ANYONE_CAN_CONTACT", "ALL_OWNERS_CAN_CONTACT"}, desc: "Who can contact the group owners."},
	{attr: "who_can_moderate_members", field: "WhoCanModerateMembers", values: []string{"ALL_MEMBERS", "OWNERS_AND_MANAGERS", "OWNERS_ONLY", "NONE"}, desc: "Who can add, approve, ban and remove members."},
	{attr: "who_can_moderate_content", field: "WhoCanModerateContent", values: []string{"ALL_MEMBERS", "OWNERS_AND_MANAGERS", "OWNERS_ONLY", "NONE"}, desc: "Who can moderate content."},
	{attr: "who_can_assist_content", field: "WhoCanAssistContent", values: []string{"ALL_MEMBERS", "OWNERS_AND_MANAGERS", "MANAGERS_ONLY", "OWNERS_ONLY", "NONE"}, desc: "Who can manage topics and tags."},
	{attr: "who_can_discover_group", field: "WhoCanDiscoverGroup", values: []string{"ANYONE_CAN_DISCOVER", "ALL_IN_DOMAIN_CAN_DISCOVER", "ALL_MEMBERS_CAN_DISCOVER"}, desc: "Who can find the group in the directory."},
	{attr: "allow_external_members", field: "AllowExternalMembers", isBool: true, desc: "Whether people outside the organization can be members."},
	{attr: "allow_web_posting", field: "AllowWebPosting", isBool: true, desc: "Whether members can post from the web."},
	{attr: "archive_only", field: "ArchiveOnly", isBool: true, desc: "Whether the group is an archive that no one can post to."},
	{attr: "is_archived", field: "IsArchived", isBool: true, desc: "Whether messages are archived."},
	{attr: "members_can_post_as_the_group", field: "MembersCanPostAsTheGroup", isBool: true, desc: "Whether members can post as the group."},
	{attr: "include_in_global_address_list", field: "IncludeInGlobalAddressList", isBool: true, desc: "Whether the group appears in the global address list."},
	{attr: "include_custom_footer", field: "IncludeCustomFooter", isBool: true, desc: "Whether messages get `custom_footer_text`."},
	{attr: "custom_footer_text", field: "CustomFooterText", maxLen: 1000, desc: "Footer for messages, up to 1,000 characters. `\"\"` clears it."},
	{attr: "send_message_deny_notification", field: "SendMessageDenyNotification", isBool: true, desc: "Whether a rejected sender is notified."},
	{attr: "default_message_deny_notification_text", field: "DefaultMessageDenyNotificationText", maxLen: 10000, desc: "Rejection notice, up to 10,000 characters. Needs `send_message_deny_notification = true`. `\"\"` clears it."},
	{attr: "enable_collaborative_inbox", field: "EnableCollaborativeInbox", isBool: true, desc: "Whether the collaborative inbox is on."},
	{attr: "favorite_replies_on_top", field: "FavoriteRepliesOnTop", isBool: true, desc: "Whether favourite replies are shown above other replies."},
	{attr: "message_moderation_level", field: "MessageModerationLevel", values: []string{"MODERATE_ALL_MESSAGES", "MODERATE_NON_MEMBERS", "MODERATE_NEW_MEMBERS", "MODERATE_NONE"}, desc: "Which messages are held for moderation."},
	{attr: "spam_moderation_level", field: "SpamModerationLevel", values: []string{"ALLOW", "MODERATE", "SILENTLY_MODERATE", "REJECT"}, desc: "What happens to suspected spam. Google's documented default is `MODERATE`."},
	{attr: "reply_to", field: "ReplyTo", values: []string{"REPLY_TO_CUSTOM", "REPLY_TO_SENDER", "REPLY_TO_LIST", "REPLY_TO_OWNER", "REPLY_TO_IGNORE", "REPLY_TO_MANAGERS"}, desc: "Where replies go. `REPLY_TO_CUSTOM` needs `custom_reply_to`."},
	{attr: "custom_reply_to", field: "CustomReplyTo", desc: "Reply address for `REPLY_TO_CUSTOM`. `\"\"` clears it."},
	{attr: "primary_language", field: "PrimaryLanguage", desc: "Language tag such as `en_US`. Google treats it as case-sensitive."},
}

// NewGroupSettingsResource returns the googleworkspace_group_settings resource.
func NewGroupSettingsResource() resource.Resource { return &groupSettingsResource{} }

type groupSettingsResource struct {
	client *workspace.Client
}

func (r *groupSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_group_settings"
}

func (r *groupSettingsResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := map[string]schema.Attribute{
		"id": schema.StringAttribute{
			Computed:            true,
			MarkdownDescription: "The group's email address.",
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"email": schema.StringAttribute{
			Required:            true,
			CustomType:          fwtypes.EmailType{},
			MarkdownDescription: "The group's email address. Changing it updates in place, so a renamed group keeps its settings.",
			Validators:          []validator.String{stringvalidator.RegexMatches(emailRE, "must be an email address")},
		},
		"custom_roles_enabled_for_settings_to_be_merged": schema.BoolAttribute{
			Computed:            true,
			MarkdownDescription: "Read-only: whether the group has custom roles for settings Google is merging.",
			PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
		},
	}
	for _, s := range groupSettings {
		desc := s.desc + " Left as Google has it when omitted."
		if s.isBool {
			attrs[s.attr] = schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: desc,
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			}
			continue
		}
		var vs []validator.String
		if len(s.values) > 0 {
			vs = append(vs, stringvalidator.OneOf(s.values...))
			desc += " One of `" + strings.Join(s.values, "`, `") + "`."
		}
		if s.maxLen > 0 {
			vs = append(vs, stringvalidator.LengthAtMost(s.maxLen))
		}
		attrs[s.attr] = schema.StringAttribute{
			Optional:            true,
			Computed:            true,
			MarkdownDescription: desc,
			Validators:          vs,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A group's Groups Settings record. Google has no create or delete for settings: creating " +
			"this resource changes only the settings in the configuration, and destroying it only removes it from the state. " +
			"Settings left out of the configuration keep the value Google has.",
		Attributes: attrs,
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Read: true, Update: true}),
		},
	}
}

func (r *groupSettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

// settingValue is a setting read from a plan, state or configuration.
type settingValue struct {
	known bool
	null  bool
	s     string
}

func getSettings(ctx context.Context, src interface {
	GetAttribute(context.Context, path.Path, any) diag.Diagnostics
}, diags *diag.Diagnostics) map[string]settingValue {
	out := map[string]settingValue{}
	for _, s := range groupSettings {
		var v settingValue
		if s.isBool {
			var b types.Bool
			diags.Append(src.GetAttribute(ctx, path.Root(s.attr), &b)...)
			v = settingValue{known: !b.IsUnknown(), null: b.IsNull()}
			if !b.IsNull() && !b.IsUnknown() {
				v.s = fmt.Sprint(b.ValueBool())
			}
		} else {
			var str types.String
			diags.Append(src.GetAttribute(ctx, path.Root(s.attr), &str)...)
			v = settingValue{known: !str.IsUnknown(), null: str.IsNull(), s: str.ValueString()}
		}
		out[s.attr] = v
	}
	return out
}

func (r *groupSettingsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	cfg := getSettings(ctx, req.Config, &resp.Diagnostics)
	set := func(a string) bool { v := cfg[a]; return v.known && !v.null }
	if set("archive_only") && set("who_can_post_message") {
		archive, post := cfg["archive_only"].s == "true", cfg["who_can_post_message"].s
		if archive && post != "NONE_CAN_POST" {
			resp.Diagnostics.AddAttributeError(path.Root("who_can_post_message"), "Archive-only groups can't accept posts",
				"With archive_only = true, Google sets who_can_post_message to NONE_CAN_POST. Remove who_can_post_message or set it to NONE_CAN_POST.")
		}
		if !archive && post == "NONE_CAN_POST" {
			resp.Diagnostics.AddAttributeError(path.Root("who_can_post_message"), "NONE_CAN_POST needs archive_only",
				"Google rejects NONE_CAN_POST unless archive_only = true.")
		}
	}
	if set("reply_to") && cfg["reply_to"].s == "REPLY_TO_CUSTOM" && cfg["custom_reply_to"].known &&
		(cfg["custom_reply_to"].null || cfg["custom_reply_to"].s == "") {
		resp.Diagnostics.AddAttributeError(path.Root("custom_reply_to"), "REPLY_TO_CUSTOM needs custom_reply_to",
			"Google rejects reply_to = REPLY_TO_CUSTOM without a custom_reply_to address.")
	}
	if set("default_message_deny_notification_text") && cfg["default_message_deny_notification_text"].s != "" &&
		set("send_message_deny_notification") && cfg["send_message_deny_notification"].s == "false" {
		resp.Diagnostics.AddAttributeError(path.Root("default_message_deny_notification_text"), "Notification text needs notifications on",
			"default_message_deny_notification_text only applies with send_message_deny_notification = true.")
	}
}

func (r *groupSettingsResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var email fwtypes.Email
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("email"), &email)...)
	if email.IsUnknown() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("id"), types.StringUnknown())...)
	} else {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("id"), strings.ToLower(email.ValueString()))...)
	}
	if req.State.Raw.IsNull() {
		checkScopes(ctx, &resp.Diagnostics, r.client, "googleworkspace_group_settings", workspace.OpGroupSettingsGet, workspace.OpGroupSettingsPatch)
		return
	}
	cfg := getSettings(ctx, req.Config, &resp.Diagnostics)
	plan := getSettings(ctx, req.Plan, &resp.Diagnostics)
	state := getSettings(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if cfg["who_can_post_message"].null && (!plan["archive_only"].known || plan["archive_only"].s != state["archive_only"].s) {
		// Google rewrites who_can_post_message when archive_only changes.
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("who_can_post_message"), types.StringUnknown())...)
	}
	// The same rules as ValidateConfig, against values carried from state.
	if post := cfg["who_can_post_message"]; post.known && !post.null && plan["archive_only"].known {
		switch archive := plan["archive_only"].s == "true"; {
		case archive && post.s != "NONE_CAN_POST":
			resp.Diagnostics.AddAttributeError(path.Root("who_can_post_message"), "Archive-only groups can't accept posts",
				"The group is archive-only, so Google keeps who_can_post_message at NONE_CAN_POST. Set archive_only = false "+
					"in the same change, or remove who_can_post_message.")
		case !archive && post.s == "NONE_CAN_POST":
			resp.Diagnostics.AddAttributeError(path.Root("who_can_post_message"), "NONE_CAN_POST needs archive_only",
				"Google rejects NONE_CAN_POST unless archive_only = true.")
		}
	}
	for _, s := range groupSettings {
		if plan[s.attr] != state[s.attr] {
			checkScopes(ctx, &resp.Diagnostics, r.client, "googleworkspace_group_settings", workspace.OpGroupSettingsPatch)
			break
		}
	}
}

// privateCreated records when the resource was created, so reads soon after
// tolerate the Groups Settings API's lag.
const privateCreated = "created_at"

func (r *groupSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.write(ctx, req.Plan, nil, &resp.State, &resp.Diagnostics, true)
	if !resp.Diagnostics.HasError() {
		ts, _ := json.Marshal(time.Now().UTC().Format(time.RFC3339))
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, privateCreated, ts)...)
	}
}

func (r *groupSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, req.Plan, &req.State, &resp.State, &resp.Diagnostics, false)
}

// write sends the settings that differ from prior (all known settings on
// create), waits until reads show them, and saves the full record.
func (r *groupSettingsResource) write(ctx context.Context, plan tfsdk.Plan, prior *tfsdk.State, out *tfsdk.State, diags *diag.Diagnostics, create bool) {
	if !requireClient(r.client, diags) {
		return
	}
	var email fwtypes.Email
	var to timeouts.Value
	diags.Append(plan.GetAttribute(ctx, path.Root("email"), &email)...)
	diags.Append(plan.GetAttribute(ctx, path.Root("timeouts"), &to)...)
	want := getSettings(ctx, plan, diags)
	var have map[string]settingValue
	if prior != nil {
		have = getSettings(ctx, *prior, diags)
	}
	if diags.HasError() {
		return
	}
	timeout, d := to.Create(ctx, defaultTimeout)
	if !create {
		timeout, d = to.Update(ctx, defaultTimeout)
	}
	diags.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := r.client
	addr := strings.ToLower(email.ValueString())
	label := "settings of group " + addr

	body := &groupssettings.Groups{}
	sent := map[string]string{}
	for _, s := range groupSettings {
		v := want[s.attr]
		if !v.known || v.null || (have != nil && have[s.attr] == v) {
			continue
		}
		setField(body, s.field, v.s)
		sent[s.field] = v.s
	}

	// A new group or a renamed one reaches the Groups Settings API late.
	var final *groupssettings.Groups
	patched := len(sent) == 0
	err := c.PollConverge(ctx, func(ctx context.Context) (bool, error) {
		if !patched {
			err := c.Call(ctx, workspace.OpGroupSettingsPatch, workspace.Idempotent, func(ctx context.Context) error {
				_, err := c.GroupsSettings.Groups.Patch(addr, body).Context(ctx).Do()
				return err
			})
			if err != nil {
				return false, err
			}
			patched = true
		}
		g, err := getGroupSettings(ctx, c, addr)
		if err != nil {
			return false, err
		}
		final = g
		for f, v := range sent {
			if getField(g, f) != v {
				return false, nil
			}
		}
		return true, nil
	}, workspace.WriteLag())
	if errors.Is(err, workspace.ErrNotConverged) && final != nil && patched {
		notConvergedWarning(diags, label)
		stale := *final
		for f, v := range sent {
			setField(&stale, f, v)
		}
		final = &stale
	} else if err != nil {
		addAPIError(ctx, diags, c, "Updating "+label+" failed", err)
		return
	}
	out.Raw = plan.Raw
	diags.Append(settingsToState(ctx, out, final, addr)...)
}

func (r *groupSettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	var id types.String
	var to timeouts.Value
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("timeouts"), &to)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, d := to.Read(ctx, defaultReadTimeout)
	resp.Diagnostics.Append(d...)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	addr := id.ValueString()

	var g *groupssettings.Groups
	read := func(ctx context.Context) error {
		var err error
		g, err = getGroupSettings(ctx, r.client, addr)
		return err
	}
	if recentlyCreated(ctx, req.Private) && workspace.IsNotFound(read(ctx)) {
		// Right after a create, the Groups Settings API may still answer 404
		// for a group the Directory has. Wait only if the group exists.
		window := r.client.ConvergeWindow()
		if _, derr := getGroup(ctx, r.client, addr); workspace.IsNotFound(derr) {
			window = 0
		} else if derr != nil {
			window = min(30*time.Second, r.client.ConvergeWindow())
		}
		if window > 0 {
			_ = r.client.PollWithin(ctx, window, func(ctx context.Context) (bool, error) {
				err := read(ctx)
				return err == nil, err
			}, workspace.NotFoundOnly)
		}
	}
	gone, err := confirmGone(ctx, r.client, read)
	if gone {
		removedWarning(&resp.Diagnostics, "The group "+addr)
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addAPIError(ctx, &resp.Diagnostics, r.client, "Reading settings of group "+addr+" failed", err)
		return
	}
	resp.Diagnostics.Append(settingsToState(ctx, &resp.State, g, addr)...)
}

func (r *groupSettingsResource) Delete(_ context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.Diagnostics.AddWarning("Group settings stay on the group",
		"Google has no way to delete a group's settings, so this only removes them from the Terraform state.")
}

func (r *groupSettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !requireClient(r.client, &resp.Diagnostics) {
		return
	}
	key := strings.TrimSpace(req.ID)
	if key == "" {
		resp.Diagnostics.AddError("Invalid import ID", "Import group settings by the group's email address, an alias, or the group ID.")
		return
	}
	// The Groups Settings API only takes the primary address; resolve aliases
	// and IDs through the Directory.
	addr := strings.ToLower(key)
	g, err := getGroup(ctx, r.client, key)
	switch {
	case err == nil:
		addr = strings.ToLower(g.Email)
	case !strings.Contains(key, "@") || workspace.IsNotFound(err):
		addAPIError(ctx, &resp.Diagnostics, r.client, fmt.Sprintf("Importing settings of group %q failed", key), err)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), addr)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("email"), fwtypes.EmailValue(addr))...)
}

func getGroupSettings(ctx context.Context, c *workspace.Client, email string) (*groupssettings.Groups, error) {
	var g *groupssettings.Groups
	err := c.Call(ctx, workspace.OpGroupSettingsGet, workspace.Idempotent, func(ctx context.Context) error {
		r, err := c.GroupsSettings.Groups.Get(email).Context(ctx).Do()
		g = r
		return err
	})
	return g, err
}

// settingsToState writes every setting from g into st, keeping the
// configured spelling of the email.
func settingsToState(ctx context.Context, st *tfsdk.State, g *groupssettings.Groups, addr string) diag.Diagnostics {
	var diags diag.Diagnostics
	var email fwtypes.Email
	diags.Append(st.GetAttribute(ctx, path.Root("email"), &email)...)
	if email.IsNull() || email.IsUnknown() || !fwtypes.SameEmail(email.ValueString(), addr) {
		email = fwtypes.EmailValue(addr)
	}
	diags.Append(st.SetAttribute(ctx, path.Root("email"), email)...)
	diags.Append(st.SetAttribute(ctx, path.Root("id"), strings.ToLower(addr))...)
	diags.Append(st.SetAttribute(ctx, path.Root("custom_roles_enabled_for_settings_to_be_merged"), boolFromAPI(g.CustomRolesEnabledForSettingsToBeMerged))...)
	for _, s := range groupSettings {
		v := getField(g, s.field)
		if s.isBool {
			diags.Append(st.SetAttribute(ctx, path.Root(s.attr), boolFromAPI(v))...)
		} else {
			diags.Append(st.SetAttribute(ctx, path.Root(s.attr), types.StringValue(v))...)
		}
	}
	return diags
}

func boolFromAPI(v string) types.Bool {
	switch strings.ToLower(v) {
	case "true":
		return types.BoolValue(true)
	case "false":
		return types.BoolValue(false)
	}
	return types.BoolNull()
}

func setField(g *groupssettings.Groups, field, v string) {
	reflect.ValueOf(g).Elem().FieldByName(field).SetString(v)
	if v == "" {
		g.ForceSendFields = append(g.ForceSendFields, field)
	}
}

func getField(g *groupssettings.Groups, field string) string {
	return reflect.ValueOf(g).Elem().FieldByName(field).String()
}

// recentlyCreated reports whether the resource was created in the last ten
// minutes.
func recentlyCreated(ctx context.Context, private interface {
	GetKey(context.Context, string) ([]byte, diag.Diagnostics)
}) bool {
	b, d := private.GetKey(ctx, privateCreated)
	if d.HasError() || len(b) == 0 {
		return false
	}
	var s string
	if json.Unmarshal(b, &s) != nil {
		return false
	}
	t, err := time.Parse(time.RFC3339, s)
	return err == nil && time.Since(t) < 10*time.Minute
}
