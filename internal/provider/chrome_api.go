// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	cp "google.golang.org/api/chromepolicy/v1"

	"github.com/cruxstack/terraform-provider-googleworkspace/internal/workspace"
)

// chromeSchema is a policy schema reduced to what validation needs.
type chromeSchema struct {
	name       string
	root       *cp.Proto2DescriptorProto
	messages   map[string]*cp.Proto2DescriptorProto
	enums      map[string]*cp.Proto2EnumDescriptorProto
	targetKeys []string
	deprecated string
}

// loadChromeSchema reads a policy schema once per run.
func loadChromeSchema(ctx context.Context, c *workspace.Client, name string) (*chromeSchema, error) {
	v, err := c.Memo("chrome-schema:"+name, func() (any, error) {
		var s *cp.GoogleChromePolicyVersionsV1PolicySchema
		err := c.Call(ctx, workspace.OpChromeSchemaGet, workspace.Idempotent, func(ctx context.Context) error {
			r, err := c.ChromePolicy.Customers.PolicySchemas.Get(chromeCustomer(c) + "/policySchemas/" + name).Context(ctx).Do()
			s = r
			return err
		})
		if err != nil {
			return nil, err
		}
		return newChromeSchema(name, s), nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*chromeSchema), nil
}

func chromeCustomer(c *workspace.Client) string { return "customers/" + c.CustomerID }

func newChromeSchema(name string, s *cp.GoogleChromePolicyVersionsV1PolicySchema) *chromeSchema {
	cs := &chromeSchema{name: name, messages: map[string]*cp.Proto2DescriptorProto{}, enums: map[string]*cp.Proto2EnumDescriptorProto{}}
	for _, k := range s.AdditionalTargetKeyNames {
		cs.targetKeys = append(cs.targetKeys, k.Key)
	}
	if l := s.PolicyApiLifecycle; l != nil && l.PolicyApiLifecycleStage == "API_DEPRECATED" {
		cs.deprecated = l.Description
		if len(l.DeprecatedInFavorOf) > 0 {
			cs.deprecated += " Use " + strings.Join(l.DeprecatedInFavorOf, ", ") + " instead."
		}
	}
	def := s.Definition
	if def == nil {
		return cs
	}
	// Google's schemas name types without a package ("DefaultPrintColorEnum")
	// while protobuf convention qualifies them (".chrome.printers.X"); index
	// both, and the bare name, so either resolves.
	prefix := "." + def.Package
	addMsg := func(full, bare string, m *cp.Proto2DescriptorProto) {
		cs.messages[full] = m
		if _, taken := cs.messages[bare]; !taken {
			cs.messages[bare] = m
		}
	}
	addEnum := func(full, bare string, e *cp.Proto2EnumDescriptorProto) {
		cs.enums[full] = e
		if _, taken := cs.enums[bare]; !taken {
			cs.enums[bare] = e
		}
	}
	var index func(scope string, msgs []*cp.Proto2DescriptorProto)
	index = func(scope string, msgs []*cp.Proto2DescriptorProto) {
		for _, m := range msgs {
			full := scope + "." + m.Name
			addMsg(full, m.Name, m)
			for _, e := range m.EnumType {
				addEnum(full+"."+e.Name, e.Name, e)
			}
			index(full, m.NestedType)
		}
	}
	index(prefix, def.MessageType)
	for _, e := range def.EnumType {
		addEnum(prefix+"."+e.Name, e.Name, e)
	}
	leaf := name[strings.LastIndex(name, ".")+1:]
	for _, m := range def.MessageType {
		if m.Name == leaf {
			cs.root = m
		}
	}
	if cs.root == nil && len(def.MessageType) > 0 {
		cs.root = def.MessageType[0]
	}
	return cs
}

// lookupName returns the forms a type name may be indexed under.
func lookupName(typeName string) []string {
	bare := typeName[strings.LastIndex(typeName, ".")+1:]
	return []string{typeName, "." + strings.TrimPrefix(typeName, "."), bare}
}

func (s *chromeSchema) message(typeName string) *cp.Proto2DescriptorProto {
	for _, n := range lookupName(typeName) {
		if m := s.messages[n]; m != nil {
			return m
		}
	}
	return nil
}

func (s *chromeSchema) enum(typeName string) *cp.Proto2EnumDescriptorProto {
	for _, n := range lookupName(typeName) {
		if e := s.enums[n]; e != nil {
			return e
		}
	}
	return nil
}

// mapValue returns the value field of a proto map entry message, which JSON
// writes as an object rather than a list.
func (s *chromeSchema) mapValue(f *cp.Proto2FieldDescriptorProto) *cp.Proto2FieldDescriptorProto {
	if f.Label != "LABEL_REPEATED" || f.Type != "TYPE_MESSAGE" {
		return nil
	}
	m := s.message(f.TypeName)
	if m == nil || len(m.Field) != 2 || findField(m, "key") == nil {
		return nil
	}
	return findField(m, "value")
}

// validate checks configured values, given as JSON strings by field name,
// against the schema. It returns one problem per bad field.
func (s *chromeSchema) validate(values map[string]string) []string {
	if s.root == nil {
		return nil
	}
	var problems []string
	keys := sortedKeys(values)
	for _, k := range keys {
		f := findField(s.root, k)
		if f == nil {
			problems = append(problems, fmt.Sprintf("%s has no field %q; its fields are %s", s.name, k, strings.Join(fieldNames(s.root), ", ")))
			continue
		}
		var v any
		dec := json.NewDecoder(strings.NewReader(values[k]))
		dec.UseNumber()
		if err := dec.Decode(&v); err != nil {
			problems = append(problems, fmt.Sprintf("%s.%s is not valid JSON; write it with jsonencode()", s.name, k))
			continue
		}
		if p := s.checkField(f, v, s.name+"."+k); p != "" {
			problems = append(problems, p)
		}
	}
	return problems
}

func (s *chromeSchema) checkField(f *cp.Proto2FieldDescriptorProto, v any, where string) string {
	if v == nil {
		return where + " needs a value: Google rejects null in an update. To force the default of a Nullable field, write {}"
	}
	if vf := s.mapValue(f); vf != nil {
		obj, ok := v.(map[string]any)
		if !ok {
			return where + " must be an object (a map)"
		}
		for _, k := range sortedKeys(obj) {
			if p := s.checkScalar(vf, obj[k], where+"."+k); p != "" {
				return p
			}
		}
		return ""
	}
	if f.Label == "LABEL_REPEATED" {
		items, ok := v.([]any)
		if !ok {
			return where + " must be a list"
		}
		for i, it := range items {
			if p := s.checkScalar(f, it, fmt.Sprintf("%s[%d]", where, i)); p != "" {
				return p
			}
		}
		return ""
	}
	return s.checkScalar(f, v, where)
}

func (s *chromeSchema) checkScalar(f *cp.Proto2FieldDescriptorProto, v any, where string) string {
	switch f.Type {
	case "TYPE_BOOL":
		if _, ok := v.(bool); !ok {
			return where + " must be true or false"
		}
	case "TYPE_STRING", "TYPE_BYTES":
		if _, ok := v.(string); !ok {
			return where + " must be a string"
		}
	case "TYPE_INT32", "TYPE_SINT32", "TYPE_SFIXED32", "TYPE_UINT32", "TYPE_FIXED32",
		"TYPE_INT64", "TYPE_SINT64", "TYPE_SFIXED64", "TYPE_UINT64", "TYPE_FIXED64":
		if !isInteger(v) {
			return where + " must be a whole number"
		}
	case "TYPE_DOUBLE", "TYPE_FLOAT":
		if _, ok := v.(json.Number); !ok {
			return where + " must be a number"
		}
	case "TYPE_ENUM":
		str, ok := v.(string)
		if !ok {
			return where + " must be one of the enum's names, as a string"
		}
		if e := s.enum(f.TypeName); e != nil {
			var names []string
			for _, ev := range e.Value {
				if ev.Name == str {
					return ""
				}
				names = append(names, ev.Name)
			}
			return fmt.Sprintf("%s must be one of %s", where, strings.Join(names, ", "))
		}
	case "TYPE_MESSAGE":
		obj, ok := v.(map[string]any)
		if !ok {
			return where + " must be an object"
		}
		m := s.message(f.TypeName)
		if m == nil {
			return "" // a well-known or external type
		}
		for _, k := range sortedKeys(obj) {
			sub := findField(m, k)
			if sub == nil {
				return fmt.Sprintf("%s has no field %q; its fields are %s", where, k, strings.Join(fieldNames(m), ", "))
			}
			if p := s.checkField(sub, obj[k], where+"."+k); p != "" {
				return p
			}
		}
	}
	return ""
}

func isInteger(v any) bool {
	var str string
	switch x := v.(type) {
	case json.Number:
		str = x.String()
	case string:
		str = x
	default:
		return false
	}
	if _, err := strconv.ParseInt(str, 10, 64); err == nil {
		return true
	}
	f, err := strconv.ParseFloat(str, 64)
	return err == nil && f == math.Trunc(f) && math.Abs(f) < 1<<63
}

func findField(m *cp.Proto2DescriptorProto, name string) *cp.Proto2FieldDescriptorProto {
	for _, f := range m.Field {
		if f.Name == name || f.JsonName == name {
			return f
		}
	}
	return nil
}

func fieldNames(m *cp.Proto2DescriptorProto) []string {
	var out []string
	for _, f := range m.Field {
		n := f.JsonName
		if n == "" {
			n = f.Name
		}
		out = append(out, n)
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// jsonEquivalent compares two JSON documents, treating an integer and the
// same integer as a string as equal: Google returns INT64 values as strings.
func jsonEquivalent(a, b string) bool {
	var va, vb any
	da := json.NewDecoder(strings.NewReader(a))
	da.UseNumber()
	db := json.NewDecoder(strings.NewReader(b))
	db.UseNumber()
	if da.Decode(&va) != nil || db.Decode(&vb) != nil {
		return a == b
	}
	return equivalent(va, vb)
}

func equivalent(a, b any) bool {
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			if !equivalent(v, y[k]) {
				return false
			}
		}
		return true
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !equivalent(x[i], y[i]) {
				return false
			}
		}
		return true
	case json.Number, string:
		// A number and the same integer as a string are equal (INT64 comes
		// back as a string); two strings must match exactly.
		_, aStr := a.(string)
		_, bStr := b.(string)
		if aStr && bStr {
			return a == b
		}
		if na, ok := numberString(a); ok {
			if nb, ok := numberString(b); ok {
				return na == nb
			}
		}
		return a == b
	default:
		return a == b
	}
}

// numberString returns the canonical text of a number, or of a string that
// holds one.
func numberString(v any) (string, bool) {
	var s string
	switch x := v.(type) {
	case json.Number:
		s = x.String()
	case string:
		s = x
	default:
		return "", false
	}
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		return strconv.FormatInt(i, 10), true
	}
	if _, isString := v.(string); isString {
		return "", false
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return strconv.FormatFloat(f, 'g', -1, 64), true
	}
	return "", false
}

// canonicalJSON re-encodes a value with sorted keys.
func canonicalJSON(v any) string {
	// Escape <, > and & as Terraform's jsonencode does.
	b, _ := json.Marshal(v)
	return string(b)
}

// chromeNamespace is a schema name without its leaf.
func chromeNamespace(schema string) string {
	return schema[:max(strings.LastIndex(schema, "."), 0)]
}

func sameTargetKeys(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// resolveLocal returns the value of schema set directly on target, and
// whether it is set there rather than inherited.
func resolveLocal(ctx context.Context, c *workspace.Client, target *cp.GoogleChromePolicyVersionsV1PolicyTargetKey, schema string) (map[string]any, bool, error) {
	token := ""
	for {
		var resp *cp.GoogleChromePolicyVersionsV1ResolveResponse
		err := c.Call(ctx, workspace.OpChromeResolve, workspace.Idempotent, func(ctx context.Context) error {
			r, err := c.ChromePolicy.Customers.Policies.Resolve(chromeCustomer(c), &cp.GoogleChromePolicyVersionsV1ResolveRequest{
				PolicySchemaFilter: schema, PolicyTargetKey: target, PageToken: token,
			}).Context(ctx).Do()
			resp = r
			return err
		})
		if err != nil {
			return nil, false, err
		}
		for _, rp := range resp.ResolvedPolicies {
			if rp.Value == nil || rp.Value.PolicySchema != schema || rp.TargetKey == nil ||
				rp.TargetKey.TargetResource != target.TargetResource || !sameTargetKeys(rp.TargetKey.AdditionalTargetKeys, target.AdditionalTargetKeys) {
				continue
			}
			local := rp.SourceKey != nil && rp.SourceKey.TargetResource == target.TargetResource
			var v map[string]any
			dec := json.NewDecoder(bytes.NewReader(rp.Value.Value))
			dec.UseNumber()
			if err := dec.Decode(&v); err != nil {
				return nil, false, fmt.Errorf("decoding %s: %w", schema, err)
			}
			return v, local, nil
		}
		if token = resp.NextPageToken; token == "" {
			return nil, false, nil
		}
	}
}

// chromePolicyValue builds the API value and update mask from configured
// JSON strings.
func chromePolicyValue(schema string, values map[string]string) (*cp.GoogleChromePolicyVersionsV1PolicyValue, string, error) {
	obj := map[string]json.RawMessage{}
	for k, v := range values {
		if !json.Valid([]byte(v)) {
			return nil, "", fmt.Errorf("%s.%s is not valid JSON", schema, k)
		}
		obj[k] = json.RawMessage(v)
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		return nil, "", err
	}
	return &cp.GoogleChromePolicyVersionsV1PolicyValue{PolicySchema: schema, Value: raw}, strings.Join(sortedKeys(values), ","), nil
}

// importValue converts a value Google returned into the form jsonencode
// would write: integer fields, which Google returns as strings for INT64, as
// numbers.
func (s *chromeSchema) importValue(f *cp.Proto2FieldDescriptorProto, v any) any {
	if s == nil || f == nil {
		return v
	}
	if vf := s.mapValue(f); vf != nil {
		if obj, ok := v.(map[string]any); ok {
			out := map[string]any{}
			for k, x := range obj {
				out[k] = s.importScalar(vf, x)
			}
			return out
		}
	}
	if f.Label == "LABEL_REPEATED" {
		if items, ok := v.([]any); ok {
			out := make([]any, len(items))
			for i, x := range items {
				out[i] = s.importScalar(f, x)
			}
			return out
		}
	}
	return s.importScalar(f, v)
}

func (s *chromeSchema) importScalar(f *cp.Proto2FieldDescriptorProto, v any) any {
	switch f.Type {
	case "TYPE_INT64", "TYPE_SINT64", "TYPE_SFIXED64", "TYPE_UINT64", "TYPE_FIXED64",
		"TYPE_INT32", "TYPE_SINT32", "TYPE_SFIXED32", "TYPE_UINT32", "TYPE_FIXED32":
		if str, ok := v.(string); ok && isInteger(str) {
			return json.Number(str)
		}
	case "TYPE_MESSAGE":
		m := s.message(f.TypeName)
		obj, ok := v.(map[string]any)
		if m == nil || !ok {
			return v
		}
		out := map[string]any{}
		for k, x := range obj {
			out[k] = s.importValue(findField(m, k), x)
		}
		return out
	}
	return v
}

// importValues encodes a schema's values the way the configuration would.
func (s *chromeSchema) importValues(v map[string]any) map[string]string {
	out := map[string]string{}
	for k, x := range v {
		var f *cp.Proto2FieldDescriptorProto
		if s != nil && s.root != nil {
			f = findField(s.root, k)
		}
		out[k] = canonicalJSON(s.importValue(f, x))
	}
	return out
}
