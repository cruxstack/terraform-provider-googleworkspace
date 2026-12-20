// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	admin "google.golang.org/api/admin/directory/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

// Users that exist in the fake tenant, by email.
var users = map[string]string{
	AdminEmail:               "100000000000000000001",
	"alice@" + PrimaryDomain: "100000000000000000011",
	"bob@" + PrimaryDomain:   "100000000000000000012",
}

// User aliases, which resolve to the primary address.
var userAliases = map[string]string{"alice.alias@" + PrimaryDomain: "alice@" + PrimaryDomain}

func (s *Server) memberRoutes(mux *http.ServeMux) {
	const dir = "/admin/directory/v1"
	mux.HandleFunc("GET "+dir+"/users/{key}", s.handle(workspace.OpUserGet, s.getUser))
	mux.HandleFunc("POST "+dir+"/customer/{customer}/roles", s.handle(workspace.OpRoleInsert, s.insertRole))
	mux.HandleFunc("GET "+dir+"/customer/{customer}/roles/{id}", s.handle(workspace.OpRoleGet, s.getRole))
	mux.HandleFunc("PATCH "+dir+"/customer/{customer}/roles/{id}", s.handle(workspace.OpRolePatch, s.patchRole))
	mux.HandleFunc("DELETE "+dir+"/customer/{customer}/roles/{id}", s.handle(workspace.OpRoleDelete, s.deleteRole))
	mux.HandleFunc("POST "+dir+"/customer/{customer}/roleassignments", s.handle(workspace.OpRoleAssignmentInsert, s.insertRoleAssignment))
	mux.HandleFunc("GET "+dir+"/customer/{customer}/roleassignments/{id}", s.handle(workspace.OpRoleAssignmentGet, s.getRoleAssignment))
	mux.HandleFunc("DELETE "+dir+"/customer/{customer}/roleassignments/{id}", s.handle(workspace.OpRoleAssignmentDelete, s.deleteRoleAssignment))
	mux.HandleFunc("GET "+dir+"/groups/{key}/members", s.handle(workspace.OpMemberList, s.listMembers))
	mux.HandleFunc("POST "+dir+"/groups/{key}/members", s.handle(workspace.OpMemberInsert, s.insertMember))
	mux.HandleFunc("GET "+dir+"/groups/{key}/members/{member}", s.handle(workspace.OpMemberGet, s.getMember))
	mux.HandleFunc("PATCH "+dir+"/groups/{key}/members/{member}", s.handle(workspace.OpMemberPatch, s.patchMember))
	mux.HandleFunc("DELETE "+dir+"/groups/{key}/members/{member}", s.handle(workspace.OpMemberDelete, s.deleteMember))
}

func (s *Server) getUser(w http.ResponseWriter, r *http.Request) *apiError {
	key := strings.ToLower(r.PathValue("key"))
	if primary, ok := userAliases[key]; ok {
		key = primary
	}
	for email, id := range users {
		if key == email || key == id {
			return writeJSON(w, &admin.User{Kind: "admin#directory#user", Id: id, PrimaryEmail: email})
		}
	}
	return notFound("User")
}

// --- roles ---

func (s *Server) findRole(id string) *admin.Role {
	for _, r := range s.roles {
		if strconv.FormatInt(r.RoleId, 10) == id {
			return r
		}
	}
	return nil
}

func (s *Server) privilegeExists(p *admin.RoleRolePrivileges) bool {
	var walk func([]*admin.Privilege) bool
	walk = func(ps []*admin.Privilege) bool {
		for _, x := range ps {
			if x.ServiceId == p.ServiceId && x.PrivilegeName == p.PrivilegeName || walk(x.ChildPrivileges) {
				return true
			}
		}
		return false
	}
	return walk(s.privileges)
}

func (s *Server) insertRole(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	var in admin.Role
	if e := readJSON(r, &in); e != nil {
		return e
	}
	if in.RoleName == "" || len(in.RolePrivileges) == 0 {
		return invalid("Invalid Input: roleName and rolePrivileges are required")
	}
	for _, x := range s.roles {
		if x.RoleName == in.RoleName {
			return duplicate()
		}
	}
	for _, p := range in.RolePrivileges {
		if !s.privilegeExists(p) {
			return invalid("Invalid Input: unknown privilege " + p.PrivilegeName)
		}
	}
	s.nextID++
	role := &admin.Role{Kind: "admin#directory#role", RoleId: int64(5000 + s.nextID), RoleName: in.RoleName,
		RoleDescription: in.RoleDescription, RolePrivileges: in.RolePrivileges, Etag: etag()}
	s.roles = append(s.roles, role)
	return writeJSON(w, role)
}

func (s *Server) getRole(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	role := s.findRole(r.PathValue("id"))
	if role == nil {
		return notFound("Role")
	}
	if old, ok := s.staleFor("role:" + r.PathValue("id")); ok {
		return writeJSON(w, old)
	}
	return writeJSON(w, role)
}

func (s *Server) patchRole(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	role := s.findRole(r.PathValue("id"))
	if role == nil {
		return notFound("Role")
	}
	if role.IsSystemRole {
		return &apiError{status: 403, reason: "forbidden", message: "System roles can't be modified."}
	}
	var in admin.Role
	if e := readJSON(r, &in); e != nil {
		return e
	}
	for _, p := range in.RolePrivileges {
		if !s.privilegeExists(p) {
			return invalid("Invalid Input: unknown privilege " + p.PrivilegeName)
		}
	}
	snap := *role
	s.snapshot("role:"+r.PathValue("id"), &snap)
	if in.RoleName != "" {
		role.RoleName = in.RoleName
	}
	role.RoleDescription = in.RoleDescription
	if in.RolePrivileges != nil {
		role.RolePrivileges = in.RolePrivileges
	}
	role.Etag = etag()
	return writeJSON(w, role)
}

func (s *Server) deleteRole(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	id := r.PathValue("id")
	role := s.findRole(id)
	if role == nil {
		return notFound("Role")
	}
	for _, a := range s.roleAssignments {
		if strconv.FormatInt(a.RoleId, 10) == id {
			return invalid("Cannot delete a role that is assigned")
		}
	}
	s.roles = slices.DeleteFunc(s.roles, func(x *admin.Role) bool { return x == role })
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// --- role assignments ---

func (s *Server) findAssignment(id string) *admin.RoleAssignment {
	for _, a := range s.roleAssignments {
		if strconv.FormatInt(a.RoleAssignmentId, 10) == id {
			return a
		}
	}
	return nil
}

func (s *Server) insertRoleAssignment(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	var in admin.RoleAssignment
	if e := readJSON(r, &in); e != nil {
		return e
	}
	if s.findRole(strconv.FormatInt(in.RoleId, 10)) == nil {
		return invalid("Invalid Input: roleId")
	}
	assigneeType := ""
	for _, id := range users {
		if id == in.AssignedTo {
			assigneeType = "user"
		}
	}
	if g := s.groups[in.AssignedTo]; g != nil {
		assigneeType = "group"
	}
	if assigneeType == "" {
		return invalid("Invalid Input: assignedTo")
	}
	if in.ScopeType == "" {
		in.ScopeType = "CUSTOMER"
	}
	if in.ScopeType == "ORG_UNIT" && (in.OrgUnitId == "" || strings.HasPrefix(in.OrgUnitId, "id:")) {
		return invalid("Invalid Input: orgUnitId")
	}
	for _, a := range s.roleAssignments {
		if a.RoleId == in.RoleId && a.AssignedTo == in.AssignedTo && a.ScopeType == in.ScopeType && a.OrgUnitId == in.OrgUnitId {
			return duplicate()
		}
	}
	s.nextID++
	a := &admin.RoleAssignment{Kind: "admin#directory#roleAssignment", RoleAssignmentId: int64(9000 + s.nextID), RoleId: in.RoleId,
		AssignedTo: in.AssignedTo, AssigneeType: assigneeType, ScopeType: in.ScopeType, OrgUnitId: in.OrgUnitId,
		Condition: in.Condition, Etag: etag()}
	s.roleAssignments = append(s.roleAssignments, a)
	return writeJSON(w, a)
}

func (s *Server) getRoleAssignment(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	a := s.findAssignment(r.PathValue("id"))
	if a == nil {
		return notFound("Role assignment")
	}
	return writeJSON(w, a)
}

func (s *Server) deleteRoleAssignment(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	a := s.findAssignment(r.PathValue("id"))
	if a == nil {
		return notFound("Role assignment")
	}
	s.roleAssignments = slices.DeleteFunc(s.roleAssignments, func(x *admin.RoleAssignment) bool { return x == a })
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// --- members ---

func (s *Server) memberKey(addr string) (id, typ string, ok bool) {
	addr = strings.ToLower(addr)
	if primary, found := userAliases[addr]; found {
		addr = primary
	}
	if uid, found := users[addr]; found {
		return uid, "USER", true
	}
	for _, g := range s.groups {
		if strings.EqualFold(g.Email, addr) {
			return g.Id, "GROUP", true
		}
	}
	if strings.Contains(addr, "@") && !strings.HasSuffix(addr, "@"+PrimaryDomain) {
		return "ext-" + addr, "USER", true
	}
	return "", "", false
}

func (s *Server) findMember(g *admin.Group, key string) *admin.Member {
	id, _, _ := s.memberKey(key)
	for _, m := range s.members[g.Id] {
		if m.Id == key || m.Id == id || strings.EqualFold(m.Email, key) {
			return m
		}
	}
	return nil
}

func (s *Server) listMembers(w http.ResponseWriter, r *http.Request) *apiError {
	g := s.findGroup(r.PathValue("key"))
	if g == nil {
		return notFound("Group")
	}
	var out []*admin.Member
	for _, m := range s.members[g.Id] {
		c := *m
		c.DeliverySettings = "" // not returned by list
		out = append(out, &c)
	}
	q := r.URL.Query()
	page, next := paginate(out, q.Get("pageToken"), q.Get("maxResults"), 200)
	return writeJSON(w, &admin.Members{Kind: "admin#directory#members", Members: page, NextPageToken: next})
}

func (s *Server) insertMember(w http.ResponseWriter, r *http.Request) *apiError {
	g := s.findGroup(r.PathValue("key"))
	if g == nil {
		return notFound("Group")
	}
	var in admin.Member
	if e := readJSON(r, &in); e != nil {
		return e
	}
	if s.findMember(g, in.Email) != nil {
		return &apiError{status: 409, reason: "duplicate", message: "Member already exists."}
	}
	id, typ, ok := s.memberKey(in.Email)
	if !ok {
		return &apiError{status: 404, reason: "notFound", message: "Resource Not Found: memberKey"}
	}
	email := strings.ToLower(in.Email)
	if primary, found := userAliases[email]; found {
		email = primary // Google records the primary address
	}
	m := &admin.Member{Kind: "admin#directory#member", Id: id, Email: email, Role: in.Role, Type: typ,
		Status: "ACTIVE", DeliverySettings: in.DeliverySettings, Etag: etag()}
	if m.Role == "" {
		m.Role = "MEMBER"
	}
	if m.DeliverySettings == "" {
		m.DeliverySettings = "ALL_MAIL"
	}
	if s.members == nil {
		s.members = map[string][]*admin.Member{}
	}
	s.members[g.Id] = append(s.members[g.Id], m)
	g.DirectMembersCount++
	c := *m
	return writeJSON(w, &c)
}

func (s *Server) getMember(w http.ResponseWriter, r *http.Request) *apiError {
	g := s.findGroup(r.PathValue("key"))
	if g == nil {
		return notFound("Group")
	}
	m := s.findMember(g, r.PathValue("member"))
	if m == nil {
		return notFound("Member")
	}
	if old, ok := s.staleFor("member:" + g.Id + "/" + m.Id); ok {
		return writeJSON(w, old)
	}
	c := *m
	return writeJSON(w, &c)
}

func (s *Server) patchMember(w http.ResponseWriter, r *http.Request) *apiError {
	g := s.findGroup(r.PathValue("key"))
	if g == nil {
		return notFound("Group")
	}
	m := s.findMember(g, r.PathValue("member"))
	if m == nil {
		return notFound("Member")
	}
	var in admin.Member
	if e := readJSON(r, &in); e != nil {
		return e
	}
	snap := *m
	s.snapshot("member:"+g.Id+"/"+m.Id, &snap)
	if in.Role != "" {
		m.Role = in.Role
	}
	if in.DeliverySettings != "" {
		m.DeliverySettings = in.DeliverySettings
	}
	m.Etag = etag()
	c := *m
	return writeJSON(w, &c)
}

func (s *Server) deleteMember(w http.ResponseWriter, r *http.Request) *apiError {
	g := s.findGroup(r.PathValue("key"))
	if g == nil {
		return notFound("Group")
	}
	m := s.findMember(g, r.PathValue("member"))
	if m == nil {
		return notFound("Member")
	}
	s.members[g.Id] = slices.DeleteFunc(s.members[g.Id], func(x *admin.Member) bool { return x == m })
	g.DirectMembersCount--
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// AddMember adds a member out of band, as an admin would in the console.
func (s *Server) AddMember(group, email, role string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g := s.findGroup(group); g != nil {
		id, typ, _ := s.memberKey(email)
		if s.members == nil {
			s.members = map[string][]*admin.Member{}
		}
		s.members[g.Id] = append(s.members[g.Id], &admin.Member{Id: id, Email: strings.ToLower(email), Role: role, Type: typ, Status: "ACTIVE", DeliverySettings: "ALL_MAIL"})
	}
}
