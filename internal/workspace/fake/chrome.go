// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package fake

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"

	cp "google.golang.org/api/chromepolicy/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

// chromeState holds Chrome policies by target and schema.
type chromeState struct {
	schemas  map[string]*cp.GoogleChromePolicyVersionsV1PolicySchema
	policies map[string]map[string]map[string]any
	order    map[string][]string
}

func field(name, typ string, extra ...func(*cp.Proto2FieldDescriptorProto)) *cp.Proto2FieldDescriptorProto {
	f := &cp.Proto2FieldDescriptorProto{Name: name, Type: typ, Label: "LABEL_OPTIONAL"}
	for _, e := range extra {
		e(f)
	}
	return f
}

func repeated(f *cp.Proto2FieldDescriptorProto) { f.Label = "LABEL_REPEATED" }

func typeName(n string) func(*cp.Proto2FieldDescriptorProto) {
	return func(f *cp.Proto2FieldDescriptorProto) { f.TypeName = n }
}

func enumOf(name string, values ...string) *cp.Proto2EnumDescriptorProto {
	e := &cp.Proto2EnumDescriptorProto{Name: name}
	for i, v := range values {
		e.Value = append(e.Value, &cp.Proto2EnumValueDescriptorProto{Name: v, Number: int64(i)})
	}
	return e
}

func newChromeState() *chromeState {
	st := &chromeState{schemas: map[string]*cp.GoogleChromePolicyVersionsV1PolicySchema{}, policies: map[string]map[string]map[string]any{}, order: map[string][]string{}}
	add := func(name string, keys []string, msgs []*cp.Proto2DescriptorProto, deprecated bool) {
		pkg := name[:strings.LastIndex(name, ".")]
		s := &cp.GoogleChromePolicyVersionsV1PolicySchema{
			Name: "customers/" + CustomerID + "/policySchemas/" + name, SchemaName: name,
			Definition: &cp.Proto2FileDescriptorProto{Package: pkg, MessageType: msgs},
		}
		for _, k := range keys {
			s.AdditionalTargetKeyNames = append(s.AdditionalTargetKeyNames, &cp.GoogleChromePolicyVersionsV1AdditionalTargetKeyName{Key: k})
		}
		if deprecated {
			s.PolicyApiLifecycle = &cp.GoogleChromePolicyVersionsV1PolicyApiLifecycle{PolicyApiLifecycleStage: "API_DEPRECATED",
				Description: "This policy is deprecated.", DeprecatedInFavorOf: []string{"chrome.users.MaxConnectionsPerProxy"}}
		}
		st.schemas[name] = s
	}
	add("chrome.users.MaxConnectionsPerProxy", nil, []*cp.Proto2DescriptorProto{{Name: "MaxConnectionsPerProxy",
		Field: []*cp.Proto2FieldDescriptorProto{field("maxConnectionsPerProxy", "TYPE_INT32")}}}, false)
	add("chrome.users.DiskCacheSize", nil, []*cp.Proto2DescriptorProto{{Name: "DiskCacheSize",
		Field: []*cp.Proto2FieldDescriptorProto{field("diskCacheSize", "TYPE_INT64")}}}, false)
	add("chrome.users.BookmarkBarEnabled", nil, []*cp.Proto2DescriptorProto{{Name: "BookmarkBarEnabled",
		Field: []*cp.Proto2FieldDescriptorProto{field("bookmarkBarEnabled", "TYPE_BOOL")}}}, false)
	add("chrome.users.UrlBlocklist", nil, []*cp.Proto2DescriptorProto{{Name: "UrlBlocklist",
		Field: []*cp.Proto2FieldDescriptorProto{field("urlBlocklist", "TYPE_STRING", repeated)}}}, false)
	// Google's shape: unqualified type names, enums at the top of the file.
	addEnums := func(name string, enums ...*cp.Proto2EnumDescriptorProto) {
		st.schemas[name].Definition.EnumType = enums
	}
	add("chrome.users.SafeBrowsingProtectionLevel", nil, []*cp.Proto2DescriptorProto{{Name: "SafeBrowsingProtectionLevel",
		Field: []*cp.Proto2FieldDescriptorProto{field("safeBrowsingProtectionLevel", "TYPE_ENUM", typeName("SafeBrowsingProtectionLevelEnum"))}}}, false)
	addEnums("chrome.users.SafeBrowsingProtectionLevel", enumOf("SafeBrowsingProtectionLevelEnum",
		"SAFE_BROWSING_PROTECTION_LEVEL_ENUM_NO_PROTECTION", "SAFE_BROWSING_PROTECTION_LEVEL_ENUM_STANDARD_PROTECTION",
		"SAFE_BROWSING_PROTECTION_LEVEL_ENUM_ENHANCED_PROTECTION"))
	add("chrome.users.Wallpaper", nil, []*cp.Proto2DescriptorProto{
		{Name: "Wallpaper", Field: []*cp.Proto2FieldDescriptorProto{field("wallpaperImage", "TYPE_MESSAGE", typeName("UploadedFile"))}},
		{Name: "UploadedFile", Field: []*cp.Proto2FieldDescriptorProto{field("downloadUri", "TYPE_STRING")}},
	}, false)
	add("chrome.users.apps.InstallType", []string{"app_id"}, []*cp.Proto2DescriptorProto{{Name: "InstallType",
		Field: []*cp.Proto2FieldDescriptorProto{field("appInstallType", "TYPE_ENUM", typeName("AppInstallTypeEnum"))}}}, false)
	addEnums("chrome.users.apps.InstallType", enumOf("AppInstallTypeEnum", "ALLOWED", "BLOCKED", "FORCED", "FORCED_AND_PIN_TO_TOOLBAR"))
	add("chrome.users.apps.TwoKeyTest", []string{"app_id", "z_key"}, []*cp.Proto2DescriptorProto{{Name: "TwoKeyTest",
		Field: []*cp.Proto2FieldDescriptorProto{field("enabled", "TYPE_BOOL")}}}, false)
	add("chrome.users.OldProxyLimit", nil, []*cp.Proto2DescriptorProto{{Name: "OldProxyLimit",
		Field: []*cp.Proto2FieldDescriptorProto{field("oldProxyLimit", "TYPE_INT32")}}}, true)
	return st
}

func (s *Server) chromeRoutes(mux *http.ServeMux) {
	const base = "/v1/customers/{c}"
	mux.HandleFunc("GET "+base+"/policySchemas/{name}", s.handle(workspace.OpChromeSchemaGet, s.getChromeSchema))
	mux.HandleFunc("POST "+base+"/policies:resolve", s.handle(workspace.OpChromeResolve, s.resolveChrome))
	mux.HandleFunc("POST "+base+"/policies/orgunits:batchModify", s.handle(workspace.OpChromeOUModify, s.chromeModify(false)))
	mux.HandleFunc("POST "+base+"/policies/orgunits:batchInherit", s.handle(workspace.OpChromeOUInherit, s.chromeRemove))
	mux.HandleFunc("POST "+base+"/policies/groups:batchModify", s.handle(workspace.OpChromeGroupModify, s.chromeModify(true)))
	mux.HandleFunc("POST "+base+"/policies/groups:batchDelete", s.handle(workspace.OpChromeGroupDelete, s.chromeRemove))
	mux.HandleFunc("POST "+base+"/policies/groups:listGroupPriorityOrdering", s.handle(workspace.OpChromeListPriority, s.listChromePriority))
	mux.HandleFunc("POST "+base+"/policies/groups:updateGroupPriorityOrdering", s.handle(workspace.OpChromeUpdatePriority, s.updateChromePriority))
	mux.HandleFunc("POST /upload/v1/customers/{c}/policies/files:uploadPolicyFile", s.handle(workspace.OpChromeUploadFile, s.uploadChromeFile))
}

func chromeKey(t *cp.GoogleChromePolicyVersionsV1PolicyTargetKey) string {
	var kv []string
	for k, v := range t.AdditionalTargetKeys {
		kv = append(kv, k+"="+v)
	}
	sort.Strings(kv)
	return t.TargetResource + "|" + strings.Join(kv, ",")
}

func (s *Server) getChromeSchema(w http.ResponseWriter, r *http.Request) *apiError {
	sc := s.chrome.schemas[r.PathValue("name")]
	if sc == nil {
		return notFound("Policy schema")
	}
	return writeJSON(w, sc)
}

// localChrome returns the value of schema set on exactly target.
func (s *Server) localChrome(target *cp.GoogleChromePolicyVersionsV1PolicyTargetKey, schema string) map[string]any {
	return s.chrome.policies[chromeKey(target)][schema]
}

// chromeTargetExists checks the org unit or group a target names.
func (s *Server) chromeTargetExists(resource string) bool {
	if id, ok := strings.CutPrefix(resource, "orgunits/"); ok {
		return s.orgUnits[id] != nil
	}
	if id, ok := strings.CutPrefix(resource, "groups/"); ok {
		return s.groups[id] != nil
	}
	return false
}

func (s *Server) resolveChrome(w http.ResponseWriter, r *http.Request) *apiError {
	var in cp.GoogleChromePolicyVersionsV1ResolveRequest
	if e := readJSON(r, &in); e != nil {
		return e
	}
	if in.PolicyTargetKey == nil || !s.chromeTargetExists(in.PolicyTargetKey.TargetResource) {
		return notFound("Policy target")
	}
	var out []*cp.GoogleChromePolicyVersionsV1ResolvedPolicy
	for _, name := range sortedSchemaNames(s.chrome.schemas) {
		if f := in.PolicySchemaFilter; f != name && (!strings.HasSuffix(f, ".*") || !strings.HasPrefix(name, strings.TrimSuffix(f, "*"))) {
			continue
		}
		source := *in.PolicyTargetKey
		value := s.localChrome(&source, name)
		// Org units inherit from their ancestors.
		for value == nil && strings.HasPrefix(source.TargetResource, "orgunits/") {
			ou := s.orgUnits[strings.TrimPrefix(source.TargetResource, "orgunits/")]
			if ou == nil || ou.ParentOrgUnitId == "" {
				break
			}
			source.TargetResource = "orgunits/" + strings.TrimPrefix(ou.ParentOrgUnitId, "id:")
			value = s.localChrome(&source, name)
		}
		if value == nil {
			continue
		}
		raw, _ := json.Marshal(s.chromeOut(name, value))
		src := source
		out = append(out, &cp.GoogleChromePolicyVersionsV1ResolvedPolicy{
			TargetKey: in.PolicyTargetKey, SourceKey: &src,
			Value: &cp.GoogleChromePolicyVersionsV1PolicyValue{PolicySchema: name, Value: raw},
		})
	}
	return writeJSON(w, &cp.GoogleChromePolicyVersionsV1ResolveResponse{ResolvedPolicies: out})
}

// chromeOut returns INT64 fields as strings, as Google does.
func (s *Server) chromeOut(schema string, v map[string]any) map[string]any {
	out := map[string]any{}
	for k, x := range v {
		out[k] = x
	}
	def := s.chrome.schemas[schema].Definition
	for _, m := range def.MessageType {
		for _, f := range m.Field {
			if n, ok := out[f.Name].(json.Number); ok && f.Type == "TYPE_INT64" {
				out[f.Name] = n.String()
			}
		}
	}
	return out
}

func sortedSchemaNames(m map[string]*cp.GoogleChromePolicyVersionsV1PolicySchema) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

type chromeModifyRequest struct {
	PolicyTargetKey *cp.GoogleChromePolicyVersionsV1PolicyTargetKey `json:"policyTargetKey"`
	PolicyValue     *struct {
		PolicySchema string          `json:"policySchema"`
		Value        json.RawMessage `json:"value"`
	} `json:"policyValue"`
	PolicySchema string `json:"policySchema"`
	UpdateMask   string `json:"updateMask"`
}

func (s *Server) chromeModify(group bool) handler {
	return func(w http.ResponseWriter, r *http.Request) *apiError {
		var in struct {
			Requests []chromeModifyRequest `json:"requests"`
		}
		if e := readJSON(r, &in); e != nil {
			return e
		}
		for _, req := range in.Requests {
			if req.PolicyTargetKey == nil || !s.chromeTargetExists(req.PolicyTargetKey.TargetResource) {
				return invalid("Invalid policy target")
			}
			if strings.HasPrefix(req.PolicyTargetKey.TargetResource, "groups/") != group {
				return invalid("Wrong target type")
			}
			schema := req.PolicyValue.PolicySchema
			if s.chrome.schemas[schema] == nil {
				return invalid("Unknown policy schema " + schema)
			}
			if req.UpdateMask == "" {
				return invalid("updateMask is required")
			}
			var v map[string]any
			dec := json.NewDecoder(bytes.NewReader(req.PolicyValue.Value))
			dec.UseNumber()
			if err := dec.Decode(&v); err != nil {
				return invalid("Invalid policy value")
			}
			key := chromeKey(req.PolicyTargetKey)
			base := map[string]any{}
			if cur := s.chrome.policies[key][schema]; cur != nil {
				for k, x := range cur {
					base[k] = x
				}
			}
			for _, k := range strings.Split(req.UpdateMask, ",") {
				x, ok := v[k]
				if !ok {
					return invalid("Field " + k + " is in the update mask but has no value")
				}
				base[k] = x
			}
			if s.chrome.policies[key] == nil {
				s.chrome.policies[key] = map[string]map[string]any{}
			}
			s.chrome.policies[key][schema] = base
		}
		return writeJSON(w, struct{}{})
	}
}

func (s *Server) chromeRemove(w http.ResponseWriter, r *http.Request) *apiError {
	var in struct {
		Requests []chromeModifyRequest `json:"requests"`
	}
	if e := readJSON(r, &in); e != nil {
		return e
	}
	if len(in.Requests) == 0 {
		return invalid("BatchInheritOrgUnitPolicies request must contain at least one request")
	}
	for _, req := range in.Requests {
		key := chromeKey(req.PolicyTargetKey)
		if s.chrome.policies[key][req.PolicySchema] == nil {
			// Google answers 400 when there's nothing to revert.
			return invalid("Policies for apps are not installed for the target")
		}
		delete(s.chrome.policies[key], req.PolicySchema)
	}
	return writeJSON(w, struct{}{})
}

type chromePriorityRequest struct {
	PolicyTargetKey *cp.GoogleChromePolicyVersionsV1PolicyTargetKey `json:"policyTargetKey"`
	PolicySchema    string                                          `json:"policySchema"`
	PolicyNamespace string                                          `json:"policyNamespace"`
	GroupIDs        []string                                        `json:"groupIds"`
}

// groupsWithPolicy lists groups that set any policy in the namespace for the
// request's app, as Google's ordering rule counts them.
func (s *Server) groupsWithPolicy(req chromePriorityRequest) []string {
	ns := req.PolicyNamespace
	if ns == "" {
		ns = req.PolicySchema[:strings.LastIndex(req.PolicySchema, ".")]
	}
	var out []string
	for key, bySchema := range s.chrome.policies {
		resource, keys, _ := strings.Cut(key, "|")
		gid, ok := strings.CutPrefix(resource, "groups/")
		if !ok {
			continue
		}
		any := false
		for schema := range bySchema {
			if strings.HasPrefix(schema, ns+".") {
				any = true
			}
		}
		if !any {
			continue
		}
		if keys != chromeKey(&cp.GoogleChromePolicyVersionsV1PolicyTargetKey{AdditionalTargetKeys: req.PolicyTargetKey.AdditionalTargetKeys})[1:] {
			continue
		}
		out = append(out, gid)
	}
	sort.Strings(out)
	return out
}

func priorityKey(req chromePriorityRequest) string {
	ns := req.PolicyNamespace
	if ns == "" {
		ns = req.PolicySchema[:strings.LastIndex(req.PolicySchema, ".")]
	}
	return ns + "|" + chromeKey(&cp.GoogleChromePolicyVersionsV1PolicyTargetKey{AdditionalTargetKeys: req.PolicyTargetKey.AdditionalTargetKeys})
}

func (s *Server) listChromePriority(w http.ResponseWriter, r *http.Request) *apiError {
	var in chromePriorityRequest
	if e := readJSON(r, &in); e != nil {
		return e
	}
	have := s.groupsWithPolicy(in)
	if len(have) == 0 {
		return invalid("The policy is not configured on any Groups")
	}
	var ids []string
	for _, g := range s.chrome.order[priorityKey(in)] {
		if slices.Contains(have, g) {
			ids = append(ids, g)
		}
	}
	for _, g := range have {
		if !slices.Contains(ids, g) {
			ids = append(ids, g)
		}
	}
	return writeJSON(w, &cp.GoogleChromePolicyVersionsV1ListGroupPriorityOrderingResponse{
		GroupIds: ids, PolicySchema: in.PolicySchema, PolicyNamespace: in.PolicyNamespace, PolicyTargetKey: in.PolicyTargetKey,
	})
}

func (s *Server) updateChromePriority(w http.ResponseWriter, r *http.Request) *apiError {
	var in chromePriorityRequest
	if e := readJSON(r, &in); e != nil {
		return e
	}
	have := s.groupsWithPolicy(in)
	got := slices.Clone(in.GroupIDs)
	sort.Strings(got)
	if strings.Join(got, ",") != strings.Join(have, ",") {
		return invalid("groupIds must list every group with the policy applied")
	}
	s.chrome.order[priorityKey(in)] = in.GroupIDs
	return writeJSON(w, struct{}{})
}

func (s *Server) uploadChromeFile(w http.ResponseWriter, r *http.Request) *apiError {
	b, err := io.ReadAll(r.Body)
	if err != nil || len(b) == 0 {
		return invalid("Empty upload")
	}
	sum := sha256.Sum256(b)
	return writeJSON(w, &cp.GoogleChromePolicyVersionsV1UploadPolicyFileResponse{
		DownloadUri: "https://chromepolicy.fake/files/" + hex.EncodeToString(sum[:8]),
	})
}

// SetChromePolicy sets a policy value out of band.
func (s *Server) SetChromePolicy(targetResource string, keys map[string]string, schema string, value map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := chromeKey(&cp.GoogleChromePolicyVersionsV1PolicyTargetKey{TargetResource: targetResource, AdditionalTargetKeys: keys})
	if s.chrome.policies[key] == nil {
		s.chrome.policies[key] = map[string]map[string]any{}
	}
	if value == nil {
		delete(s.chrome.policies[key], schema)
		return
	}
	v := map[string]any{}
	for k, x := range value {
		b, _ := json.Marshal(x)
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		var y any
		_ = dec.Decode(&y)
		v[k] = y
	}
	s.chrome.policies[key][schema] = v
}
