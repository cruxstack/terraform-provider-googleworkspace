// Copyright (c) Cruxstack
// SPDX-License-Identifier: MPL-2.0

package fake

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"

	admin "google.golang.org/api/admin/directory/v1"
	"google.golang.org/api/cloudidentity/v1"
	"google.golang.org/api/groupssettings/v1"
)

const (
	labelSecurity   = "cloudidentity.googleapis.com/groups.security"
	labelDiscussion = "cloudidentity.googleapis.com/groups.discussion_forum"
)

func (s *Server) findGroup(key string) *admin.Group {
	if g := s.groups[key]; g != nil {
		return g
	}
	for _, g := range s.groups {
		if strings.EqualFold(g.Email, key) || containsFold(g.Aliases, key) || containsFold(g.NonEditableAliases, key) {
			return g
		}
	}
	return nil
}

func containsFold(list []string, v string) bool {
	return slices.ContainsFunc(list, func(s string) bool { return strings.EqualFold(s, v) })
}

func copyGroup(g *admin.Group) *admin.Group {
	c := *g
	c.Kind = "admin#directory#group"
	c.Aliases = slices.Clone(g.Aliases)
	c.NonEditableAliases = slices.Clone(g.NonEditableAliases)
	return &c
}

func defaultSettings(email string) *groupssettings.Groups {
	return &groupssettings.Groups{
		Kind: "groupsSettings#groups", Email: email,
		WhoCanJoin: "CAN_REQUEST_TO_JOIN", WhoCanViewMembership: "ALL_MEMBERS_CAN_VIEW", WhoCanViewGroup: "ALL_MEMBERS_CAN_VIEW",
		WhoCanPostMessage: "ALL_IN_DOMAIN_CAN_POST", AllowExternalMembers: "false", AllowWebPosting: "true", IsArchived: "false",
		ArchiveOnly: "false", MessageModerationLevel: "MODERATE_NONE", SpamModerationLevel: "MODERATE", ReplyTo: "REPLY_TO_IGNORE",
		IncludeCustomFooter: "false", SendMessageDenyNotification: "false", MembersCanPostAsTheGroup: "false",
		IncludeInGlobalAddressList: "true", WhoCanLeaveGroup: "ALL_MEMBERS_CAN_LEAVE", WhoCanContactOwner: "ANYONE_CAN_CONTACT",
		WhoCanModerateMembers: "OWNERS_AND_MANAGERS", WhoCanModerateContent: "OWNERS_AND_MANAGERS", WhoCanAssistContent: "NONE",
		WhoCanDiscoverGroup: "ALL_IN_DOMAIN_CAN_DISCOVER", EnableCollaborativeInbox: "false", FavoriteRepliesOnTop: "true",
		PrimaryLanguage: "en_US", CustomRolesEnabledForSettingsToBeMerged: "false",
	}
}

// --- Directory groups ---

func (s *Server) listGroups(w http.ResponseWriter, r *http.Request) *apiError {
	q := r.URL.Query()
	var out []*admin.Group
	for _, g := range s.groups {
		if d := q.Get("domain"); d != "" && !strings.HasSuffix(strings.ToLower(g.Email), "@"+strings.ToLower(d)) {
			continue
		}
		if query := q.Get("query"); query != "" && !matchGroupQuery(g, query) {
			continue
		}
		out = append(out, copyGroup(g))
	}
	slices.SortFunc(out, func(a, b *admin.Group) int { return strings.Compare(a.Email, b.Email) })
	page, next := paginate(out, q.Get("pageToken"), q.Get("maxResults"), 200)
	return writeJSON(w, &admin.Groups{Kind: "admin#directory#groups", Groups: page, NextPageToken: next})
}

func matchGroupQuery(g *admin.Group, query string) bool {
	for _, term := range strings.Fields(query) {
		k, v, ok := strings.Cut(term, ":")
		if !ok {
			continue
		}
		var field string
		switch k {
		case "email":
			field = g.Email
		case "name":
			field = g.Name
		default:
			continue
		}
		v = strings.Trim(v, "'\"")
		if strings.HasSuffix(v, "*") {
			if !strings.HasPrefix(strings.ToLower(field), strings.ToLower(strings.TrimSuffix(v, "*"))) {
				return false
			}
		} else if !strings.EqualFold(field, v) {
			return false
		}
	}
	return true
}

func paginate[T any](items []T, token, maxResults string, def int) ([]T, string) {
	size, err := strconv.Atoi(maxResults)
	if err != nil || size <= 0 || size > def {
		size = def
	}
	start, _ := strconv.Atoi(token)
	if start > len(items) {
		start = len(items)
	}
	end := min(start+size, len(items))
	next := ""
	if end < len(items) {
		next = strconv.Itoa(end)
	}
	return items[start:end], next
}

func (s *Server) insertGroup(w http.ResponseWriter, r *http.Request) *apiError {
	var in admin.Group
	if e := readJSON(r, &in); e != nil {
		return e
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if !strings.Contains(email, "@") {
		return invalid("Invalid Input: email")
	}
	if s.findGroup(email) != nil {
		return duplicate()
	}
	g := &admin.Group{Id: s.id("01abcd"), Email: email, Name: in.Name, Description: in.Description, AdminCreated: true, Etag: etag()}
	if local, domain, _ := strings.Cut(email, "@"); domain == PrimaryDomain {
		// Google adds a non-editable test-google-a.com address to every group.
		g.NonEditableAliases = []string{local + "@" + PrimaryDomain + ".test-google-a.com"}
	}
	s.groups[g.Id] = g
	s.groupSettings[g.Id] = defaultSettings(email)
	s.groupLabels[g.Id] = map[string]string{labelDiscussion: ""}
	s.lag["group:"+g.Id] = s.Quirks.ReadLag
	s.lag["gs:"+g.Id] = s.Quirks.SettingsLag
	s.lag["ci:"+g.Id] = s.Quirks.CloudIdentityLag
	return writeJSON(w, copyGroup(g))
}

func (s *Server) getGroup(w http.ResponseWriter, r *http.Request) *apiError {
	g := s.findGroup(r.PathValue("key"))
	if g == nil || s.lagged("group:"+g.Id) {
		return notFound("Group")
	}
	if p := s.pendingAlias[g.Id]; p != nil {
		if p.n--; p.n <= 0 {
			g.Aliases = append(g.Aliases, p.v.(string))
			delete(s.pendingAlias, g.Id)
		}
	}
	if old, ok := s.staleFor("group:" + g.Id); ok {
		return writeJSON(w, old)
	}
	return writeJSON(w, copyGroup(g))
}

func (s *Server) patchGroup(w http.ResponseWriter, r *http.Request) *apiError {
	g := s.findGroup(r.PathValue("key"))
	if g == nil {
		return notFound("Group")
	}
	fields, e := rawFields(r)
	if e != nil {
		return e
	}
	s.snapshot("group:"+g.Id, copyGroup(g))
	var in admin.Group
	decodeInto(fields, &in)
	if _, ok := fields["email"]; ok {
		email := strings.ToLower(in.Email)
		if other := s.findGroup(email); other != nil && other.Id != g.Id {
			return duplicate()
		}
		if !strings.EqualFold(email, g.Email) {
			old := g.Email
			g.Email = email
			g.Aliases = slices.DeleteFunc(g.Aliases, func(a string) bool { return strings.EqualFold(a, email) })
			switch {
			case s.Quirks.RenameKeepsAlias && s.Quirks.RenameAliasLag > 0:
				s.pendingAlias[g.Id] = &staleRead{v: old, n: s.Quirks.RenameAliasLag}
			case s.Quirks.RenameKeepsAlias:
				g.Aliases = append(g.Aliases, old)
			}
			s.groupSettings[g.Id].Email = email
			s.lag["gs:"+g.Id] = s.Quirks.SettingsLag
			s.lag["ci:"+g.Id] = s.Quirks.CloudIdentityLag
		}
	}
	if _, ok := fields["name"]; ok {
		g.Name = in.Name
	}
	if _, ok := fields["description"]; ok {
		g.Description = in.Description
	}
	g.Etag = etag()
	return writeJSON(w, copyGroup(g))
}

func (s *Server) deleteGroup(w http.ResponseWriter, r *http.Request) *apiError {
	g := s.findGroup(r.PathValue("key"))
	if g == nil {
		return notFound("Group")
	}
	delete(s.groups, g.Id)
	delete(s.groupSettings, g.Id)
	delete(s.groupLabels, g.Id)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) insertGroupAlias(w http.ResponseWriter, r *http.Request) *apiError {
	g := s.findGroup(r.PathValue("key"))
	if g == nil {
		return notFound("Group")
	}
	var in admin.Alias
	if e := readJSON(r, &in); e != nil {
		return e
	}
	alias := strings.ToLower(in.Alias)
	if !strings.Contains(alias, "@") {
		return invalid("Invalid Input: alias")
	}
	if s.findGroup(alias) != nil {
		return duplicate()
	}
	if len(g.Aliases) >= 30 {
		return invalid("Too many aliases")
	}
	g.Aliases = append(g.Aliases, alias)
	g.Etag = etag()
	return writeJSON(w, &admin.Alias{Kind: "admin#directory#alias", Alias: alias, Id: g.Id, PrimaryEmail: g.Email})
}

func (s *Server) deleteGroupAlias(w http.ResponseWriter, r *http.Request) *apiError {
	g := s.findGroup(r.PathValue("key"))
	if g == nil {
		return notFound("Group")
	}
	alias := r.PathValue("alias")
	if !containsFold(g.Aliases, alias) {
		return notFound("Alias")
	}
	g.Aliases = slices.DeleteFunc(g.Aliases, func(a string) bool { return strings.EqualFold(a, alias) })
	g.Etag = etag()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// --- Groups Settings ---

func (s *Server) settingsFor(email string) (*admin.Group, *groupssettings.Groups) {
	for _, g := range s.groups {
		if strings.EqualFold(g.Email, email) {
			return g, s.groupSettings[g.Id]
		}
	}
	return nil, nil
}

func (s *Server) getGroupSettings(w http.ResponseWriter, r *http.Request) *apiError {
	g, gs := s.settingsFor(r.PathValue("email"))
	if gs == nil || s.lagged("gs:"+g.Id) {
		return notFound("Group")
	}
	if old, ok := s.staleFor("gs:" + g.Id); ok {
		return writeJSON(w, old)
	}
	c := *gs
	return writeJSON(w, &c)
}

var settingsByJSON = func() map[string]int {
	m := map[string]int{}
	t := reflect.TypeOf(groupssettings.Groups{})
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			m[name] = i
		}
	}
	return m
}()

var settingEnums = map[string][]string{
	"whoCanPostMessage": {"NONE_CAN_POST", "ALL_MANAGERS_CAN_POST", "ALL_MEMBERS_CAN_POST", "ALL_OWNERS_CAN_POST", "ALL_IN_DOMAIN_CAN_POST", "ANYONE_CAN_POST"},
	"whoCanJoin":        {"ANYONE_CAN_JOIN", "ALL_IN_DOMAIN_CAN_JOIN", "INVITED_CAN_JOIN", "CAN_REQUEST_TO_JOIN"},
	"replyTo":           {"REPLY_TO_CUSTOM", "REPLY_TO_SENDER", "REPLY_TO_LIST", "REPLY_TO_OWNER", "REPLY_TO_IGNORE", "REPLY_TO_MANAGERS"},
}

func (s *Server) patchGroupSettings(w http.ResponseWriter, r *http.Request) *apiError {
	g, gs := s.settingsFor(r.PathValue("email"))
	if gs == nil || s.lagged("gs:"+g.Id) {
		return notFound("Group")
	}
	fields, e := rawFields(r)
	if e != nil {
		return e
	}
	if len(fields) == 0 {
		return &apiError{status: 400, reason: "required", message: "Required"}
	}
	next := *gs
	v := reflect.ValueOf(&next).Elem()
	for k, raw := range fields {
		i, ok := settingsByJSON[k]
		if !ok || v.Field(i).Kind() != reflect.String {
			continue
		}
		var str string
		if err := json.Unmarshal(raw, &str); err != nil {
			return invalid("Invalid value for " + k)
		}
		if allowed, ok := settingEnums[k]; ok && !slices.Contains(allowed, str) {
			return invalid("Invalid value for: " + k)
		}
		v.Field(i).SetString(str)
	}
	_, postSent := fields["whoCanPostMessage"]
	switch {
	case next.ArchiveOnly == "true":
		next.WhoCanPostMessage = "NONE_CAN_POST"
	case gs.ArchiveOnly == "true" && next.ArchiveOnly == "false" && !postSent:
		next.WhoCanPostMessage = "ALL_MANAGERS_CAN_POST"
	case next.WhoCanPostMessage == "NONE_CAN_POST":
		return invalid("whoCanPostMessage NONE_CAN_POST requires archiveOnly")
	}
	if next.ReplyTo == "REPLY_TO_CUSTOM" && next.CustomReplyTo == "" {
		return invalid("customReplyTo is required for REPLY_TO_CUSTOM")
	}
	prev := *gs
	s.snapshot("gs:"+g.Id, &prev)
	*gs = next
	c := *gs
	return writeJSON(w, &c)
}

// --- Cloud Identity ---

func (s *Server) ciGroup(g *admin.Group) *cloudidentity.Group {
	labels := map[string]string{}
	for k, v := range s.groupLabels[g.Id] {
		labels[k] = v
	}
	return &cloudidentity.Group{
		Name: "groups/" + g.Id, GroupKey: &cloudidentity.EntityKey{Id: g.Email}, DisplayName: g.Name,
		Parent: "customers/" + CustomerID, Labels: labels,
	}
}

func ciMissing(name string) *apiError {
	return &apiError{status: 403, reason: "forbidden", message: "Error(2028): Permission denied for resource " + name + " (or it may not exist)."}
}

func (s *Server) lookupCIGroup(w http.ResponseWriter, r *http.Request) *apiError {
	email := r.URL.Query().Get("groupKey.id")
	var g *admin.Group
	for _, cand := range s.groups {
		if strings.EqualFold(cand.Email, email) {
			g = cand
		}
	}
	if g == nil {
		return notFound("Group")
	}
	if s.lagged("ci:" + g.Id) {
		return ciMissing("groups/" + g.Id)
	}
	return writeJSON(w, &cloudidentity.LookupGroupNameResponse{Name: "groups/" + g.Id})
}

func (s *Server) getCIGroup(w http.ResponseWriter, r *http.Request) *apiError {
	g := s.groups[r.PathValue("id")]
	if g == nil {
		return ciMissing("groups/" + r.PathValue("id"))
	}
	return writeJSON(w, s.ciGroup(g))
}

func (s *Server) patchCIGroup(w http.ResponseWriter, r *http.Request) *apiError {
	g := s.groups[r.PathValue("id")]
	if g == nil {
		return ciMissing("groups/" + r.PathValue("id"))
	}
	if r.URL.Query().Get("updateMask") != "labels" {
		return invalid("updateMask must be labels")
	}
	var in cloudidentity.Group
	if e := readJSON(r, &in); e != nil {
		return e
	}
	if _, had := s.groupLabels[g.Id][labelSecurity]; had {
		if _, keeps := in.Labels[labelSecurity]; !keeps {
			return invalid("The security label is immutable and can't be removed.")
		}
	}
	s.groupLabels[g.Id] = in.Labels
	resp, _ := json.Marshal(s.ciGroup(g))
	return writeJSON(w, &cloudidentity.Operation{Done: true, Response: resp})
}

// AddSecurityLabel labels a group out of band, as an admin would in the
// console.
func (s *Server) AddSecurityLabel(email string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g, _ := s.settingsFor(email); g != nil {
		s.groupLabels[g.Id][labelSecurity] = ""
	}
}

// --- roles ---

func (s *Server) seedRoles() {
	const svc = "00haapch16h1ysv"
	s.privileges = []*admin.Privilege{
		{ServiceId: svc, ServiceName: "admin_directory", PrivilegeName: "GROUPS_ALL", ChildPrivileges: []*admin.Privilege{
			{ServiceId: svc, ServiceName: "admin_directory", PrivilegeName: "GROUPS_RETRIEVE"},
			{ServiceId: svc, ServiceName: "admin_directory", PrivilegeName: "GROUPS_UPDATE"},
		}},
		{ServiceId: svc, ServiceName: "admin_directory", PrivilegeName: "ORGANIZATION_UNITS_ALL", IsOuScopable: true, ChildPrivileges: []*admin.Privilege{
			{ServiceId: svc, ServiceName: "admin_directory", PrivilegeName: "ORGANIZATION_UNITS_RETRIEVE", IsOuScopable: true},
		}},
	}
	s.roles = []*admin.Role{
		{RoleId: 1001, RoleName: "_SEED_ADMIN_ROLE", RoleDescription: "Super Admin", IsSystemRole: true, IsSuperAdminRole: true},
		{RoleId: 1002, RoleName: "_GROUPS_ADMIN_ROLE", RoleDescription: "Groups Administrator", IsSystemRole: true,
			RolePrivileges: []*admin.RoleRolePrivileges{{ServiceId: svc, PrivilegeName: "GROUPS_ALL"}}},
		{RoleId: 1003, RoleName: "Help Desk", RoleDescription: "Custom role",
			RolePrivileges: []*admin.RoleRolePrivileges{{ServiceId: svc, PrivilegeName: "ORGANIZATION_UNITS_RETRIEVE"}}},
	}
	s.roleAssignments = []*admin.RoleAssignment{
		{RoleAssignmentId: 2001, RoleId: 1001, AssignedTo: "100000000000000000001", AssigneeType: "user", ScopeType: "CUSTOMER"},
		{RoleAssignmentId: 2002, RoleId: 1002, AssignedTo: "100000000000000000002", AssigneeType: "user", ScopeType: "CUSTOMER"},
		{RoleAssignmentId: 2003, RoleId: 1003, AssignedTo: "100000000000000000003", AssigneeType: "group", ScopeType: "ORG_UNIT", OrgUnitId: "root"},
		{RoleAssignmentId: 2004, RoleId: 1003, AssignedTo: "100000000000000000001", AssigneeType: "user", ScopeType: "ORG_UNIT", OrgUnitId: "root"},
	}
}

var userIDs = map[string]string{AdminEmail: "100000000000000000001"}

func (s *Server) listPrivileges(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	return writeJSON(w, &admin.Privileges{Kind: "admin#directory#privileges", Items: s.privileges})
}

func (s *Server) listRoles(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	q := r.URL.Query()
	page, next := paginate(s.roles, q.Get("pageToken"), "2", 100)
	return writeJSON(w, &admin.Roles{Kind: "admin#directory#roles", Items: page, NextPageToken: next})
}

// listRoleAssignments pages before filtering, as Google appears to, so a
// filtered page can be empty and still carry a token.
func (s *Server) listRoleAssignments(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	q := r.URL.Query()
	page, next := paginate(s.roleAssignments, q.Get("pageToken"), "2", 200)
	user := q.Get("userKey")
	if id, ok := userIDs[strings.ToLower(user)]; ok {
		user = id
	}
	var out []*admin.RoleAssignment
	for _, a := range page {
		if v := q.Get("roleId"); v != "" && strconv.FormatInt(a.RoleId, 10) != v {
			continue
		}
		if user != "" && a.AssignedTo != user {
			continue
		}
		out = append(out, a)
	}
	return writeJSON(w, &admin.RoleAssignments{Kind: "admin#directory#roleAssignments", Items: out, NextPageToken: next})
}
