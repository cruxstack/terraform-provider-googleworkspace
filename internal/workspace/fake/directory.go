// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"net/http"
	"slices"
	"strings"
	"time"

	admin "google.golang.org/api/admin/directory/v1"
)

// --- org units ---

func (s *Server) findOrgUnit(key string) *admin.OrgUnit {
	if strings.HasPrefix(key, "id:") {
		for _, ou := range s.orgUnits {
			if ou.OrgUnitId == key {
				return ou
			}
		}
		return nil
	}
	p := "/" + strings.Trim(key, "/")
	for _, ou := range s.orgUnits {
		if strings.EqualFold(ou.OrgUnitPath, p) {
			return ou
		}
	}
	return nil
}

func (s *Server) orgUnitKey(ou *admin.OrgUnit) string { return strings.TrimPrefix(ou.OrgUnitId, "id:") }

func (s *Server) children(parentID string) []*admin.OrgUnit {
	var out []*admin.OrgUnit
	for _, ou := range s.orgUnits {
		if ou.ParentOrgUnitId == parentID {
			out = append(out, ou)
		}
	}
	return out
}

func (s *Server) repath(ou *admin.OrgUnit) {
	parent := s.findOrgUnit(ou.ParentOrgUnitId)
	if parent.OrgUnitPath == "/" {
		ou.OrgUnitPath = "/" + ou.Name
	} else {
		ou.OrgUnitPath = parent.OrgUnitPath + "/" + ou.Name
	}
	ou.ParentOrgUnitPath = parent.OrgUnitPath
	for _, c := range s.children(ou.OrgUnitId) {
		s.repath(c)
	}
}

func copyOU(ou *admin.OrgUnit) *admin.OrgUnit {
	c := *ou
	c.Kind = "admin#directory#orgUnit"
	return &c
}

func (s *Server) listOrgUnits(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	q := r.URL.Query()
	parent := s.orgUnits["root"]
	if p := q.Get("orgUnitPath"); p != "" && p != "/" {
		if parent = s.findOrgUnit(p); parent == nil {
			return notFound("Org unit")
		}
	}
	typ := q.Get("type")
	var out []*admin.OrgUnit
	var walk func(id string)
	walk = func(id string) {
		for _, c := range s.children(id) {
			out = append(out, copyOU(c))
			if typ == "all" || typ == "allIncludingParent" {
				walk(c.OrgUnitId)
			}
		}
	}
	if typ == "allIncludingParent" {
		out = append(out, copyOU(parent))
	}
	walk(parent.OrgUnitId)
	return writeJSON(w, &admin.OrgUnits{Kind: "admin#directory#orgUnits", OrganizationUnits: out})
}

func (s *Server) insertOrgUnit(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	var in admin.OrgUnit
	if e := readJSON(r, &in); e != nil {
		return e
	}
	if in.Name == "" || strings.Contains(in.Name, "/") {
		return invalid("Invalid Ou Name")
	}
	var parent *admin.OrgUnit
	switch {
	case in.ParentOrgUnitId != "":
		parent = s.findOrgUnit(in.ParentOrgUnitId)
	case in.ParentOrgUnitPath != "":
		parent = s.findOrgUnit(strings.TrimPrefix(in.ParentOrgUnitPath, "/"))
	}
	if parent == nil {
		return invalid("Invalid Parent Orgunit Id")
	}
	for _, c := range s.children(parent.OrgUnitId) {
		if strings.EqualFold(c.Name, in.Name) {
			return invalid("Invalid Ou Id")
		}
	}
	ou := &admin.OrgUnit{
		OrgUnitId: "id:" + s.id("03ph8a2z"), Name: in.Name, Description: in.Description,
		ParentOrgUnitId: parent.OrgUnitId, Etag: etag(),
	}
	s.orgUnits[s.orgUnitKey(ou)] = ou
	s.repath(ou)
	s.lag["ou:"+ou.OrgUnitId] = s.Quirks.ReadLag
	s.lag["ou-401:"+ou.OrgUnitId] = s.Quirks.OrgUnitLoginRequired
	return writeJSON(w, copyOU(ou))
}

func (s *Server) getOrgUnit(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	ou := s.findOrgUnit(r.PathValue("path"))
	if ou == nil || ou.OrgUnitPath == "/" || s.lagged("ou:"+ou.OrgUnitId) {
		return notFound("Org unit")
	}
	if s.lagged("ou-401:" + ou.OrgUnitId) {
		return &apiError{status: 401, reason: "required", message: "Login Required."}
	}
	if old, ok := s.staleFor("ou:" + ou.OrgUnitId); ok {
		return writeJSON(w, old)
	}
	return writeJSON(w, copyOU(ou))
}

func (s *Server) patchOrgUnit(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	ou := s.findOrgUnit(r.PathValue("path"))
	if ou == nil || ou.OrgUnitPath == "/" {
		return notFound("Org unit")
	}
	fields, e := rawFields(r)
	if e != nil {
		return e
	}
	s.snapshot("ou:"+ou.OrgUnitId, copyOU(ou))
	var in admin.OrgUnit
	decodeInto(fields, &in)
	if _, ok := fields["name"]; ok {
		if in.Name == "" || strings.Contains(in.Name, "/") {
			return invalid("Invalid Ou Name")
		}
		ou.Name = in.Name
	}
	if _, ok := fields["description"]; ok {
		ou.Description = in.Description
	}
	var parent *admin.OrgUnit
	if in.ParentOrgUnitId != "" {
		parent = s.findOrgUnit(in.ParentOrgUnitId)
	} else if in.ParentOrgUnitPath != "" {
		parent = s.findOrgUnit(strings.TrimPrefix(in.ParentOrgUnitPath, "/"))
	}
	if in.ParentOrgUnitId != "" || in.ParentOrgUnitPath != "" {
		if parent == nil {
			return invalid("Invalid Parent Orgunit Id")
		}
		ou.ParentOrgUnitId = parent.OrgUnitId
	}
	ou.Etag = etag()
	s.repath(ou)
	return writeJSON(w, copyOU(ou))
}

func (s *Server) deleteOrgUnit(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	ou := s.findOrgUnit(r.PathValue("path"))
	if ou == nil || ou.OrgUnitPath == "/" {
		return notFound("Org unit")
	}
	if len(s.children(ou.OrgUnitId)) > 0 {
		return &apiError{status: 400, reason: "failedPrecondition", message: "Org unit contains children; move or delete them first."}
	}
	delete(s.orgUnits, s.orgUnitKey(ou))
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// --- domains ---

func (s *Server) domainWithAliases(d *admin.Domains) *admin.Domains {
	c := *d
	c.DomainAliases = nil
	for _, a := range s.domainAliases {
		if strings.EqualFold(a.ParentDomainName, d.DomainName) {
			ac := *a
			c.DomainAliases = append(c.DomainAliases, &ac)
		}
	}
	slices.SortFunc(c.DomainAliases, func(a, b *admin.DomainAlias) int { return strings.Compare(a.DomainAliasName, b.DomainAliasName) })
	return &c
}

func (s *Server) insertDomain(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	var in admin.Domains
	if e := readJSON(r, &in); e != nil {
		return e
	}
	name := strings.ToLower(in.DomainName)
	if name == "" {
		return invalid("Invalid Input: domainName")
	}
	if s.domains[name] != nil || s.domainAliases[name] != nil {
		return duplicate()
	}
	d := &admin.Domains{Kind: "admin#directory#domain", DomainName: name, CreationTime: time.Now().UnixMilli(), Etag: etag()}
	s.domains[name] = d
	s.lag["domain:"+name] = s.Quirks.ReadLag
	return writeJSON(w, s.domainWithAliases(d))
}

func (s *Server) getDomain(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	name := strings.ToLower(r.PathValue("name"))
	d := s.domains[name]
	if d == nil || s.lagged("domain:"+name) {
		return notFound("Domain")
	}
	return writeJSON(w, s.domainWithAliases(d))
}

func (s *Server) deleteDomain(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	name := strings.ToLower(r.PathValue("name"))
	d := s.domains[name]
	if d == nil {
		return notFound("Domain")
	}
	if d.IsPrimary {
		return invalid("Cannot delete primary domain")
	}
	if len(s.domainWithAliases(d).DomainAliases) > 0 {
		return invalid("Domain has domain aliases")
	}
	delete(s.domains, name)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) insertDomainAlias(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	var in admin.DomainAlias
	if e := readJSON(r, &in); e != nil {
		return e
	}
	name := strings.ToLower(in.DomainAliasName)
	parent := strings.ToLower(in.ParentDomainName)
	if s.domains[parent] == nil {
		return invalid("Invalid Input: parentDomainName")
	}
	if s.domains[name] != nil || s.domainAliases[name] != nil {
		return duplicate()
	}
	a := &admin.DomainAlias{Kind: "admin#directory#domainAlias", DomainAliasName: name, ParentDomainName: parent, CreationTime: time.Now().UnixMilli(), Etag: etag()}
	s.domainAliases[name] = a
	s.lag["alias:"+name] = s.Quirks.ReadLag
	return writeJSON(w, a)
}

func (s *Server) getDomainAlias(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	name := strings.ToLower(r.PathValue("name"))
	a := s.domainAliases[name]
	if a == nil || s.lagged("alias:"+name) {
		return notFound("Domain alias")
	}
	return writeJSON(w, a)
}

func (s *Server) deleteDomainAlias(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	name := strings.ToLower(r.PathValue("name"))
	if s.domainAliases[name] == nil {
		return notFound("Domain alias")
	}
	delete(s.domainAliases, name)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// --- schemas ---

func (s *Server) findSchema(key string) *admin.Schema {
	if sc := s.schemas[key]; sc != nil {
		return sc
	}
	for _, sc := range s.schemas {
		if sc.SchemaName == key {
			return sc
		}
	}
	return nil
}

func (s *Server) schemaOut(sc *admin.Schema) *admin.Schema {
	c := *sc
	c.Kind = "admin#directory#schema"
	c.Fields = nil
	for _, f := range sc.Fields {
		fc := *f
		fc.Kind = "admin#directory#schema#fieldspec"
		c.Fields = append(c.Fields, &fc)
	}
	if s.Quirks.ReverseSchemaFields {
		slices.Reverse(c.Fields)
	}
	return &c
}

func (s *Server) normalizeFields(in []*admin.SchemaFieldSpec, prior []*admin.SchemaFieldSpec) ([]*admin.SchemaFieldSpec, *apiError) {
	if len(in) == 0 {
		return nil, invalid("Invalid Input: fields")
	}
	byName := map[string]*admin.SchemaFieldSpec{}
	for _, f := range prior {
		byName[f.FieldName] = f
	}
	var out []*admin.SchemaFieldSpec
	for _, f := range in {
		if f.FieldName == "" || f.FieldType == "" || f.DisplayName == "" {
			return nil, invalid("Invalid Input: field name, type and display name are required")
		}
		c := *f
		c.ForceSendFields, c.NullFields = nil, nil
		if c.Indexed == nil {
			t := true
			c.Indexed = &t
		}
		if c.ReadAccessType == "" {
			c.ReadAccessType = "ALL_DOMAIN_USERS"
		}
		if p := byName[f.FieldName]; p != nil {
			if p.FieldType != c.FieldType {
				return nil, invalid("Invalid Input: cannot change the type of field " + f.FieldName)
			}
			if p.MultiValued && !c.MultiValued {
				return nil, invalid("Invalid Input: cannot make field " + f.FieldName + " single-valued")
			}
			c.FieldId = p.FieldId
		} else {
			c.FieldId = s.id("fld")
		}
		c.Etag = etag()
		out = append(out, &c)
	}
	return out, nil
}

func (s *Server) insertSchema(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	var in admin.Schema
	if e := readJSON(r, &in); e != nil {
		return e
	}
	if in.SchemaName == "" || in.DisplayName == "" {
		return invalid("Invalid Input: schemaName and displayName are required")
	}
	if s.findSchema(in.SchemaName) != nil {
		return duplicate()
	}
	fields, e := s.normalizeFields(in.Fields, nil)
	if e != nil {
		return e
	}
	sc := &admin.Schema{SchemaId: s.id("sch"), SchemaName: in.SchemaName, DisplayName: in.DisplayName, Fields: fields, Etag: etag()}
	s.schemas[sc.SchemaId] = sc
	s.lag["schema:"+sc.SchemaId] = s.Quirks.ReadLag
	return writeJSON(w, s.schemaOut(sc))
}

func (s *Server) getSchema(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	sc := s.findSchema(r.PathValue("key"))
	if sc == nil || s.lagged("schema:"+sc.SchemaId) {
		return notFound("Schema")
	}
	if old, ok := s.staleFor("schema:" + sc.SchemaId); ok {
		return writeJSON(w, old)
	}
	return writeJSON(w, s.schemaOut(sc))
}

func (s *Server) patchSchema(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	sc := s.findSchema(r.PathValue("key"))
	if sc == nil {
		return notFound("Schema")
	}
	var in admin.Schema
	if e := readJSON(r, &in); e != nil {
		return e
	}
	if in.SchemaName != "" && in.SchemaName != sc.SchemaName {
		return invalid("Invalid Input: schemas can't be renamed")
	}
	s.snapshot("schema:"+sc.SchemaId, s.schemaOut(sc))
	if in.Fields != nil {
		fields, e := s.normalizeFields(in.Fields, sc.Fields)
		if e != nil {
			return e
		}
		sc.Fields = fields
	}
	if in.DisplayName != "" {
		sc.DisplayName = in.DisplayName
	}
	sc.Etag = etag()
	return writeJSON(w, s.schemaOut(sc))
}

func (s *Server) deleteSchema(w http.ResponseWriter, r *http.Request) *apiError {
	if e := s.checkCustomer(r); e != nil {
		return e
	}
	sc := s.findSchema(r.PathValue("key"))
	if sc == nil {
		return notFound("Schema")
	}
	delete(s.schemas, sc.SchemaId)
	w.WriteHeader(http.StatusNoContent)
	return nil
}
