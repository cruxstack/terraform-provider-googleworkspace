// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

// Package fake is an in-memory fake of the Google Workspace APIs the provider
// calls: Directory, Groups Settings, Cloud Identity groups and tokeninfo. It
// is written from Google's discovery documents and reference pages, enforces
// OAuth scopes per method, and can reproduce Google's quirks on demand.
package fake

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	admin "google.golang.org/api/admin/directory/v1"
	"google.golang.org/api/groupssettings/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

// Defaults for a new fake tenant.
const (
	CustomerID    = "C0fake123"
	PrimaryDomain = "example.com"
	AdminEmail    = "admin@example.com"
	// AdminToken carries every scope the provider uses.
	AdminToken = "fake-admin-token"
)

// Quirks switches on Google behaviours the provider must cope with.
type Quirks struct {
	// ReadLag makes the first N reads of a newly created object return 404.
	ReadLag int
	// OrgUnitLoginRequired makes the first N reads of a new org unit return
	// 401 "Login Required".
	OrgUnitLoginRequired int
	// SettingsLag makes the first N Groups Settings calls for a new or
	// renamed group return 404.
	SettingsLag int
	// CloudIdentityLag makes the first N Cloud Identity lookups of a new
	// group return 403 "(or it may not exist)".
	CloudIdentityLag int
	// RenameKeepsAlias adds a group's old address as an alias on rename.
	RenameKeepsAlias bool
	// ReverseSchemaFields returns schema fields in reverse order.
	ReverseSchemaFields bool
	// DisabledAPIs lists APIs that answer 403 SERVICE_DISABLED, by service
	// name such as "cloudidentity.googleapis.com".
	DisabledAPIs map[string]bool
	// StaleReads makes the next N reads after an update of an org unit,
	// group, schema or group settings return the object as it was before.
	StaleReads int
	// RenameAliasLag delays the old-address alias of a renamed group by N
	// reads of the group (needs RenameKeepsAlias).
	RenameAliasLag int
}

// Failure is an error the fake returns for one call.
type Failure struct {
	Status  int
	Reason  string
	Message string
	// Commit applies the request before failing, like a server error after
	// the write landed.
	Commit bool
}

// Server is a running fake.
type Server struct {
	*httptest.Server

	mu     sync.Mutex
	Quirks Quirks
	// Inject, when set, is asked before every call with the method name
	// (such as "orgunits.insert") and can make it fail.
	Inject func(method string, r *http.Request) *Failure

	tokens map[string]token
	nextID int

	orgUnits        map[string]*admin.OrgUnit
	domains         map[string]*admin.Domains
	domainAliases   map[string]*admin.DomainAlias
	schemas         map[string]*admin.Schema
	groups          map[string]*admin.Group
	groupSettings   map[string]*groupssettings.Groups
	groupLabels     map[string]map[string]string
	members         map[string][]*admin.Member
	chrome          *chromeState
	privileges      []*admin.Privilege
	roles           []*admin.Role
	roleAssignments []*admin.RoleAssignment

	lag          map[string]int
	calls        map[string]int
	stale        map[string]*staleRead
	pendingAlias map[string]*staleRead
}

// staleRead is an old copy served for n more reads.
type staleRead struct {
	v any
	n int
}

// staleFor returns the old copy for key while it lasts.
func (s *Server) staleFor(key string) (any, bool) {
	e := s.stale[key]
	if e == nil || e.n <= 0 {
		return nil, false
	}
	e.n--
	return e.v, true
}

func (s *Server) snapshot(key string, v any) {
	if s.Quirks.StaleReads > 0 {
		s.stale[key] = &staleRead{v: v, n: s.Quirks.StaleReads}
	}
}

type token struct {
	email  string
	scopes []string
	expiry time.Time
}

// New starts a fake tenant with a root org unit, a primary domain and a
// token, AdminToken, that has every scope the provider uses.
func New() *Server {
	s := &Server{
		tokens:        map[string]token{},
		orgUnits:      map[string]*admin.OrgUnit{},
		domains:       map[string]*admin.Domains{},
		domainAliases: map[string]*admin.DomainAlias{},
		schemas:       map[string]*admin.Schema{},
		groups:        map[string]*admin.Group{},
		groupSettings: map[string]*groupssettings.Groups{},
		groupLabels:   map[string]map[string]string{},
		lag:           map[string]int{},
		calls:         map[string]int{},
		stale:         map[string]*staleRead{},
		pendingAlias:  map[string]*staleRead{},
		chrome:        newChromeState(),
	}
	s.AddToken(AdminToken, AdminEmail, allScopes()...)
	s.orgUnits["root"] = &admin.OrgUnit{Kind: "admin#directory#orgUnit", OrgUnitId: "id:root", Name: "Example Org", OrgUnitPath: "/"}
	s.domains[PrimaryDomain] = &admin.Domains{Kind: "admin#directory#domain", DomainName: PrimaryDomain, IsPrimary: true, Verified: true, CreationTime: 1700000000000}
	s.seedRoles()

	mux := http.NewServeMux()
	s.routes(mux)
	s.Server = httptest.NewServer(mux)
	return s
}

// AddToken registers an access token with the given scopes, which may be
// short names such as "admin.directory.group".
func (s *Server) AddToken(tok, email string, scopes ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	full := make([]string, len(scopes))
	for i, sc := range scopes {
		if !strings.HasPrefix(sc, "https://") {
			sc = "https://www.googleapis.com/auth/" + sc
		}
		full[i] = sc
	}
	s.tokens[tok] = token{email: email, scopes: full, expiry: time.Now().Add(time.Hour)}
}

// SetStaleReads changes Quirks.StaleReads and forgets pending stale copies.
func (s *Server) SetStaleReads(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Quirks.StaleReads = n
	s.stale = map[string]*staleRead{}
}

// SetInject replaces the failure injector.
func (s *Server) SetInject(f func(method string, r *http.Request) *Failure) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Inject = f
}

// Calls returns how many times a method was called.
func (s *Server) Calls(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[method]
}

func allScopes() []string {
	seen := map[string]bool{}
	var out []string
	for _, op := range workspace.AllOps() {
		for _, sc := range op.Scopes {
			if !seen[sc] && sc != workspace.ScopeCloudPlatform {
				seen[sc] = true
				out = append(out, sc)
			}
		}
	}
	return out
}

func (s *Server) id(prefix string) string {
	s.nextID++
	return fmt.Sprintf("%s%04d", prefix, s.nextID)
}

func etag() string { return fmt.Sprintf("\"%d\"", time.Now().UnixNano()) }

// lagged reports whether a read of key should still miss, and counts it.
func (s *Server) lagged(key string) bool {
	if s.lag[key] > 0 {
		s.lag[key]--
		return true
	}
	return false
}

// --- request plumbing ---

type apiError struct {
	status  int
	reason  string
	message string
	details []map[string]any
}

func (e *apiError) write(w http.ResponseWriter) {
	errs := []map[string]string{{"message": e.message, "domain": "global", "reason": e.reason}}
	body := map[string]any{"error": map[string]any{
		"code": e.status, "message": e.message, "errors": errs, "details": e.details,
	}}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.status)
	_ = json.NewEncoder(w).Encode(body)
}

func notFound(what string) *apiError {
	return &apiError{status: 404, reason: "notFound", message: what + " not found"}
}

func invalid(msg string) *apiError { return &apiError{status: 400, reason: "invalid", message: msg} }

func duplicate() *apiError {
	return &apiError{status: 409, reason: "duplicate", message: "Entity already exists."}
}

type handler func(w http.ResponseWriter, r *http.Request) *apiError

// handle wraps an API method with auth, scope, API enablement and failure
// injection.
func (s *Server) handle(op workspace.Op, h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.calls[op.Method]++
		tok, ok := s.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if !ok || time.Now().After(tok.expiry) {
			(&apiError{status: 401, reason: "authError", message: "Request had invalid authentication credentials."}).write(w)
			return
		}
		if !hasAny(tok.scopes, op.Scopes) {
			(&apiError{status: 403, reason: "insufficientPermissions", message: "Request had insufficient authentication scopes.",
				details: []map[string]any{{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": "ACCESS_TOKEN_SCOPE_INSUFFICIENT", "domain": "googleapis.com"}}}).write(w)
			return
		}
		if s.Quirks.DisabledAPIs[op.API.Service()] {
			(&apiError{status: 403, reason: "accessNotConfigured",
				message: op.API.Title() + " has not been used in project 123456 before or it is disabled.",
				details: []map[string]any{{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": "SERVICE_DISABLED",
					"domain": "googleapis.com", "metadata": map[string]any{"consumer": "projects/123456", "service": op.API.Service()}}}}).write(w)
			return
		}
		var f *Failure
		if s.Inject != nil {
			f = s.Inject(op.Method, r)
		}
		if f != nil && !f.Commit {
			(&apiError{status: f.Status, reason: f.Reason, message: f.Message}).write(w)
			return
		}
		rec := httptest.NewRecorder()
		if e := h(rec, r); e != nil {
			e.write(w)
			return
		}
		if f != nil {
			(&apiError{status: f.Status, reason: f.Reason, message: f.Message}).write(w)
			return
		}
		for k, v := range rec.Header() {
			w.Header()[k] = v
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	}
}

func hasAny(have, want []string) bool {
	for _, h := range have {
		for _, w := range want {
			if h == w {
				return true
			}
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, v any) *apiError {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		return &apiError{status: 500, reason: "backendError", message: err.Error()}
	}
	return nil
}

func readJSON(r *http.Request, v any) *apiError {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return invalid("Invalid JSON payload: " + err.Error())
	}
	return nil
}

// rawFields decodes a body into a map, to tell sent fields from absent ones.
func rawFields(r *http.Request) (map[string]json.RawMessage, *apiError) {
	var m map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		return nil, invalid("Invalid JSON payload: " + err.Error())
	}
	return m, nil
}

func decodeInto(fields map[string]json.RawMessage, v any) {
	b, _ := json.Marshal(fields)
	_ = json.Unmarshal(b, v)
}

func (s *Server) routes(mux *http.ServeMux) {
	const dir = "/admin/directory/v1"
	mux.HandleFunc("GET "+dir+"/customers/{customer}", s.handle(workspace.OpCustomerGet, s.getCustomer))

	mux.HandleFunc("GET "+dir+"/customer/{customer}/orgunits", s.handle(workspace.OpOrgUnitList, s.listOrgUnits))
	mux.HandleFunc("POST "+dir+"/customer/{customer}/orgunits", s.handle(workspace.OpOrgUnitInsert, s.insertOrgUnit))
	mux.HandleFunc("GET "+dir+"/customer/{customer}/orgunits/{path...}", s.handle(workspace.OpOrgUnitGet, s.getOrgUnit))
	mux.HandleFunc("PATCH "+dir+"/customer/{customer}/orgunits/{path...}", s.handle(workspace.OpOrgUnitPatch, s.patchOrgUnit))
	mux.HandleFunc("DELETE "+dir+"/customer/{customer}/orgunits/{path...}", s.handle(workspace.OpOrgUnitDelete, s.deleteOrgUnit))

	mux.HandleFunc("POST "+dir+"/customer/{customer}/domains", s.handle(workspace.OpDomainInsert, s.insertDomain))
	mux.HandleFunc("GET "+dir+"/customer/{customer}/domains/{name}", s.handle(workspace.OpDomainGet, s.getDomain))
	mux.HandleFunc("DELETE "+dir+"/customer/{customer}/domains/{name}", s.handle(workspace.OpDomainDelete, s.deleteDomain))
	mux.HandleFunc("POST "+dir+"/customer/{customer}/domainaliases", s.handle(workspace.OpDomainAliasInsert, s.insertDomainAlias))
	mux.HandleFunc("GET "+dir+"/customer/{customer}/domainaliases/{name}", s.handle(workspace.OpDomainAliasGet, s.getDomainAlias))
	mux.HandleFunc("DELETE "+dir+"/customer/{customer}/domainaliases/{name}", s.handle(workspace.OpDomainAliasDelete, s.deleteDomainAlias))

	mux.HandleFunc("POST "+dir+"/customer/{customer}/schemas", s.handle(workspace.OpSchemaInsert, s.insertSchema))
	mux.HandleFunc("GET "+dir+"/customer/{customer}/schemas/{key}", s.handle(workspace.OpSchemaGet, s.getSchema))
	mux.HandleFunc("PATCH "+dir+"/customer/{customer}/schemas/{key}", s.handle(workspace.OpSchemaPatch, s.patchSchema))
	mux.HandleFunc("DELETE "+dir+"/customer/{customer}/schemas/{key}", s.handle(workspace.OpSchemaDelete, s.deleteSchema))

	mux.HandleFunc("GET "+dir+"/groups", s.handle(workspace.OpGroupList, s.listGroups))
	mux.HandleFunc("POST "+dir+"/groups", s.handle(workspace.OpGroupInsert, s.insertGroup))
	mux.HandleFunc("GET "+dir+"/groups/{key}", s.handle(workspace.OpGroupGet, s.getGroup))
	mux.HandleFunc("PATCH "+dir+"/groups/{key}", s.handle(workspace.OpGroupPatch, s.patchGroup))
	mux.HandleFunc("DELETE "+dir+"/groups/{key}", s.handle(workspace.OpGroupDelete, s.deleteGroup))
	mux.HandleFunc("POST "+dir+"/groups/{key}/aliases", s.handle(workspace.OpGroupAliasInsert, s.insertGroupAlias))
	mux.HandleFunc("DELETE "+dir+"/groups/{key}/aliases/{alias}", s.handle(workspace.OpGroupAliasDelete, s.deleteGroupAlias))

	mux.HandleFunc("GET "+dir+"/customer/{customer}/roles/ALL/privileges", s.handle(workspace.OpPrivilegeList, s.listPrivileges))
	mux.HandleFunc("GET "+dir+"/customer/{customer}/roles", s.handle(workspace.OpRoleList, s.listRoles))
	mux.HandleFunc("GET "+dir+"/customer/{customer}/roleassignments", s.handle(workspace.OpRoleAssignmentList, s.listRoleAssignments))

	mux.HandleFunc("GET /groups/v1/groups/{email}", s.handle(workspace.OpGroupSettingsGet, s.getGroupSettings))
	mux.HandleFunc("PATCH /groups/v1/groups/{email}", s.handle(workspace.OpGroupSettingsPatch, s.patchGroupSettings))

	mux.HandleFunc("GET /v1/groups:lookup", s.handle(workspace.OpCIGroupLookup, s.lookupCIGroup))
	mux.HandleFunc("GET /v1/groups/{id}", s.handle(workspace.OpCIGroupGet, s.getCIGroup))
	mux.HandleFunc("PATCH /v1/groups/{id}", s.handle(workspace.OpCIGroupPatch, s.patchCIGroup))

	mux.HandleFunc("POST /tokeninfo", s.tokenInfo)
	s.memberRoutes(mux)
	s.chromeRoutes(mux)
}

func (s *Server) checkCustomer(r *http.Request) *apiError {
	c := r.PathValue("customer")
	if c != "my_customer" && c != CustomerID {
		return &apiError{status: 400, reason: "badRequest", message: "Bad Request"}
	}
	return nil
}

func (s *Server) tokenInfo(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = r.ParseForm()
	tok, ok := s.tokens[r.PostForm.Get("access_token")]
	w.Header().Set("Content-Type", "application/json")
	if !ok || time.Now().After(tok.expiry) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_token","error_description":"Invalid Value"}`))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{
		"scope":      strings.Join(tok.scopes, " "),
		"email":      tok.email,
		"exp":        fmt.Sprint(tok.expiry.Unix()),
		"expires_in": fmt.Sprint(int(time.Until(tok.expiry).Seconds())),
	})
}

func (s *Server) getCustomer(w http.ResponseWriter, r *http.Request) *apiError {
	if c := r.PathValue("customer"); c != "my_customer" && c != CustomerID {
		return notFound("Customer")
	}
	return writeJSON(w, &admin.Customer{
		Kind: "admin#directory#customer", Id: CustomerID, CustomerDomain: PrimaryDomain, AlternateEmail: "ops@example.net",
		Language: "en", CustomerCreationTime: "2020-01-02T03:04:05.000Z",
		PostalAddress: &admin.CustomerPostalAddress{OrganizationName: "Example Org", CountryCode: "US", Locality: "Springfield"},
	})
}
