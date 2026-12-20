// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

// Package fwtypes holds custom framework types whose semantic equality
// matches how Google compares values.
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
	_ basetypes.StringTypable                    = EmailType{}
	_ basetypes.StringValuableWithSemanticEquals = Email{}
)

// EmailType is a string compared case-insensitively, as Google stores email
// addresses in lowercase.
type EmailType struct {
	basetypes.StringType
}

func (t EmailType) Equal(o attr.Type) bool {
	_, ok := o.(EmailType)
	return ok
}

func (t EmailType) String() string { return "fwtypes.EmailType" }

func (t EmailType) ValueFromString(_ context.Context, in basetypes.StringValue) (basetypes.StringValuable, diag.Diagnostics) {
	return Email{StringValue: in}, nil
}

func (t EmailType) ValueFromTerraform(ctx context.Context, in tftypes.Value) (attr.Value, error) {
	v, err := t.StringType.ValueFromTerraform(ctx, in)
	if err != nil {
		return nil, err
	}
	sv, ok := v.(basetypes.StringValue)
	if !ok {
		return nil, fmt.Errorf("unexpected value type %T", v)
	}
	return Email{StringValue: sv}, nil
}

func (t EmailType) ValueType(context.Context) attr.Value { return Email{} }

// Email is a value of EmailType.
type Email struct {
	basetypes.StringValue
}

// EmailValue returns a known Email.
func EmailValue(s string) Email { return Email{StringValue: basetypes.NewStringValue(s)} }

// EmailNull returns a null Email.
func EmailNull() Email { return Email{StringValue: basetypes.NewStringNull()} }

// EmailUnknown returns an unknown Email.
func EmailUnknown() Email { return Email{StringValue: basetypes.NewStringUnknown()} }

func (v Email) Type(context.Context) attr.Type { return EmailType{} }

func (v Email) Equal(o attr.Value) bool {
	ov, ok := o.(Email)
	return ok && v.StringValue.Equal(ov.StringValue)
}

func (v Email) StringSemanticEquals(_ context.Context, nv basetypes.StringValuable) (bool, diag.Diagnostics) {
	other, ok := nv.(Email)
	if !ok {
		return false, nil
	}
	return strings.EqualFold(v.ValueString(), other.ValueString()), nil
}

// SameEmail compares two addresses the way Google does.
func SameEmail(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}
