// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package fwtypes

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

var (
	_ basetypes.SetTypable                    = EmailSetType{}
	_ basetypes.SetValuableWithSemanticEquals = EmailSet{}
)

// EmailSetType is a set of email addresses whose members compare
// case-insensitively.
type EmailSetType struct {
	basetypes.SetType
}

// NewEmailSetType returns the set type with string elements.
func NewEmailSetType() EmailSetType {
	return EmailSetType{SetType: basetypes.SetType{ElemType: basetypes.StringType{}}}
}

func (t EmailSetType) Equal(o attr.Type) bool {
	ot, ok := o.(EmailSetType)
	return ok && t.SetType.Equal(ot.SetType)
}

func (t EmailSetType) String() string { return "fwtypes.EmailSetType" }

func (t EmailSetType) ValueFromSet(_ context.Context, in basetypes.SetValue) (basetypes.SetValuable, diag.Diagnostics) {
	return EmailSet{SetValue: in}, nil
}

func (t EmailSetType) ValueFromTerraform(ctx context.Context, in tftypes.Value) (attr.Value, error) {
	v, err := t.SetType.ValueFromTerraform(ctx, in)
	if err != nil {
		return nil, err
	}
	sv, ok := v.(basetypes.SetValue)
	if !ok {
		return nil, fmt.Errorf("unexpected value type %T", v)
	}
	return EmailSet{SetValue: sv}, nil
}

func (t EmailSetType) ValueType(context.Context) attr.Value {
	return EmailSet{SetValue: basetypes.NewSetNull(basetypes.StringType{})}
}

// EmailSet is a value of EmailSetType.
type EmailSet struct {
	basetypes.SetValue
}

// EmailSetValue returns a known set of the given addresses, sorted.
func EmailSetValue(members []string) EmailSet {
	sorted := append([]string(nil), members...)
	sort.Strings(sorted)
	elems := make([]attr.Value, 0, len(sorted))
	seen := map[string]bool{}
	for _, m := range sorted {
		if seen[m] {
			continue
		}
		seen[m] = true
		elems = append(elems, basetypes.NewStringValue(m))
	}
	return EmailSet{SetValue: basetypes.NewSetValueMust(basetypes.StringType{}, elems)}
}

// EmailSetNull returns a null set.
func EmailSetNull() EmailSet {
	return EmailSet{SetValue: basetypes.NewSetNull(basetypes.StringType{})}
}

// EmailSetUnknown returns an unknown set.
func EmailSetUnknown() EmailSet {
	return EmailSet{SetValue: basetypes.NewSetUnknown(basetypes.StringType{})}
}

func (v EmailSet) Type(context.Context) attr.Type { return NewEmailSetType() }

func (v EmailSet) Equal(o attr.Value) bool {
	ov, ok := o.(EmailSet)
	return ok && v.SetValue.Equal(ov.SetValue)
}

// Members returns the set's known string members.
func (v EmailSet) Members() []string {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	var out []string
	for _, e := range v.Elements() {
		if s, ok := e.(basetypes.StringValue); ok && !s.IsNull() && !s.IsUnknown() {
			out = append(out, s.ValueString())
		}
	}
	return out
}

func (v EmailSet) SetSemanticEquals(_ context.Context, nv basetypes.SetValuable) (bool, diag.Diagnostics) {
	other, ok := nv.(EmailSet)
	if !ok {
		return false, nil
	}
	return SameEmailSet(v.Members(), other.Members()), nil
}

// SameEmailSet compares two address lists as case-insensitive sets.
func SameEmailSet(a, b []string) bool {
	norm := func(in []string) map[string]bool {
		m := map[string]bool{}
		for _, s := range in {
			m[strings.ToLower(strings.TrimSpace(s))] = true
		}
		return m
	}
	ma, mb := norm(a), norm(b)
	if len(ma) != len(mb) {
		return false
	}
	for k := range ma {
		if !mb[k] {
			return false
		}
	}
	return true
}
