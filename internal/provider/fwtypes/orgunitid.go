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
	_ basetypes.StringTypable                    = OrgUnitIDType{}
	_ basetypes.StringValuableWithSemanticEquals = OrgUnitID{}
)

// NormalizeOrgUnitID returns an org unit ID in the "id:XXXX" form the
// Directory API returns.
func NormalizeOrgUnitID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || strings.HasPrefix(id, "id:") {
		return id
	}
	return "id:" + id
}

// OrgUnitIDType is an org unit ID that may be written with or without the
// "id:" prefix.
type OrgUnitIDType struct {
	basetypes.StringType
}

func (t OrgUnitIDType) Equal(o attr.Type) bool {
	_, ok := o.(OrgUnitIDType)
	return ok
}

func (t OrgUnitIDType) String() string { return "fwtypes.OrgUnitIDType" }

func (t OrgUnitIDType) ValueFromString(_ context.Context, in basetypes.StringValue) (basetypes.StringValuable, diag.Diagnostics) {
	return OrgUnitID{StringValue: in}, nil
}

func (t OrgUnitIDType) ValueFromTerraform(ctx context.Context, in tftypes.Value) (attr.Value, error) {
	v, err := t.StringType.ValueFromTerraform(ctx, in)
	if err != nil {
		return nil, err
	}
	sv, ok := v.(basetypes.StringValue)
	if !ok {
		return nil, fmt.Errorf("unexpected value type %T", v)
	}
	return OrgUnitID{StringValue: sv}, nil
}

func (t OrgUnitIDType) ValueType(context.Context) attr.Value { return OrgUnitID{} }

// OrgUnitID is a value of OrgUnitIDType.
type OrgUnitID struct {
	basetypes.StringValue
}

// OrgUnitIDValue returns a known OrgUnitID.
func OrgUnitIDValue(s string) OrgUnitID { return OrgUnitID{StringValue: basetypes.NewStringValue(s)} }

// OrgUnitIDUnknown returns an unknown OrgUnitID.
func OrgUnitIDUnknown() OrgUnitID { return OrgUnitID{StringValue: basetypes.NewStringUnknown()} }

func (v OrgUnitID) Type(context.Context) attr.Type { return OrgUnitIDType{} }

func (v OrgUnitID) Equal(o attr.Value) bool {
	ov, ok := o.(OrgUnitID)
	return ok && v.StringValue.Equal(ov.StringValue)
}

func (v OrgUnitID) StringSemanticEquals(_ context.Context, nv basetypes.StringValuable) (bool, diag.Diagnostics) {
	other, ok := nv.(OrgUnitID)
	if !ok {
		return false, nil
	}
	return NormalizeOrgUnitID(v.ValueString()) == NormalizeOrgUnitID(other.ValueString()), nil
}
