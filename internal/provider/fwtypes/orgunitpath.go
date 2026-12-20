// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package fwtypes

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

var (
	_ basetypes.StringTypable                    = OrgUnitPathType{}
	_ basetypes.StringValuableWithSemanticEquals = OrgUnitPath{}
)

// NormalizeOrgUnitPath returns the form Google returns: a leading slash, no
// trailing slash, and "/" for the root.
func NormalizeOrgUnitPath(p string) string {
	p = strings.TrimSpace(p)
	segs := strings.Split(strings.Trim(p, "/"), "/")
	out := segs[:0]
	for _, s := range segs {
		if s != "" {
			out = append(out, s)
		}
	}
	return "/" + strings.Join(out, "/")
}

// SameOrgUnitPath compares paths the way Google compares sibling names:
// case-insensitively, ignoring slash differences.
func SameOrgUnitPath(a, b string) bool {
	return strings.EqualFold(NormalizeOrgUnitPath(a), NormalizeOrgUnitPath(b))
}

// OrgUnitPathType is an org unit path with Google's normalisation.
type OrgUnitPathType struct {
	basetypes.StringType
}

func (t OrgUnitPathType) Equal(o attr.Type) bool {
	_, ok := o.(OrgUnitPathType)
	return ok
}

func (t OrgUnitPathType) String() string { return "fwtypes.OrgUnitPathType" }

func (t OrgUnitPathType) ValueFromString(_ context.Context, in basetypes.StringValue) (basetypes.StringValuable, diag.Diagnostics) {
	return OrgUnitPath{StringValue: in}, nil
}

func (t OrgUnitPathType) ValueFromTerraform(ctx context.Context, in tftypes.Value) (attr.Value, error) {
	v, err := t.StringType.ValueFromTerraform(ctx, in)
	if err != nil {
		return nil, err
	}
	sv, ok := v.(basetypes.StringValue)
	if !ok {
		return nil, fmt.Errorf("unexpected value type %T", v)
	}
	return OrgUnitPath{StringValue: sv}, nil
}

func (t OrgUnitPathType) ValueType(context.Context) attr.Value { return OrgUnitPath{} }

// OrgUnitPath is a value of OrgUnitPathType.
type OrgUnitPath struct {
	basetypes.StringValue
}

// OrgUnitPathValue returns a known OrgUnitPath.
func OrgUnitPathValue(s string) OrgUnitPath {
	return OrgUnitPath{StringValue: basetypes.NewStringValue(s)}
}

// OrgUnitPathNull returns a null OrgUnitPath.
func OrgUnitPathNull() OrgUnitPath { return OrgUnitPath{StringValue: basetypes.NewStringNull()} }

// OrgUnitPathUnknown returns an unknown OrgUnitPath.
func OrgUnitPathUnknown() OrgUnitPath { return OrgUnitPath{StringValue: basetypes.NewStringUnknown()} }

func (v OrgUnitPath) Type(context.Context) attr.Type { return OrgUnitPathType{} }

func (v OrgUnitPath) Equal(o attr.Value) bool {
	ov, ok := o.(OrgUnitPath)
	return ok && v.StringValue.Equal(ov.StringValue)
}

func (v OrgUnitPath) StringSemanticEquals(_ context.Context, nv basetypes.StringValuable) (bool, diag.Diagnostics) {
	other, ok := nv.(OrgUnitPath)
	if !ok {
		return false, nil
	}
	return SameOrgUnitPath(v.ValueString(), other.ValueString()), nil
}
