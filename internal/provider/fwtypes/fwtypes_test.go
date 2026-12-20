// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package fwtypes

import (
	"context"
	"testing"
)

func TestNormalizeOrgUnitPath(t *testing.T) {
	for in, want := range map[string]string{
		"":                 "/",
		"/":                "/",
		"//":               "/",
		"eng":              "/eng",
		"/eng/":            "/eng",
		" /eng/backend ":   "/eng/backend",
		"/Eng//Backend/":   "/Eng/Backend",
		"/sales team/emea": "/sales team/emea",
	} {
		if got := NormalizeOrgUnitPath(in); got != want {
			t.Errorf("NormalizeOrgUnitPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSameOrgUnitPath(t *testing.T) {
	if !SameOrgUnitPath("/Eng/Backend/", "/eng/backend") {
		t.Error("case and trailing slash should not matter")
	}
	if SameOrgUnitPath("/eng", "/eng/backend") {
		t.Error("different depths must differ")
	}
}

func TestEmailSemantics(t *testing.T) {
	ctx := context.Background()
	eq, _ := EmailValue("Team@Example.com").StringSemanticEquals(ctx, EmailValue("team@example.com"))
	if !eq {
		t.Error("emails should compare without case")
	}
	eq, _ = EmailValue("a@example.com").StringSemanticEquals(ctx, EmailValue("b@example.com"))
	if eq {
		t.Error("different addresses compared equal")
	}
}

func TestEmailSetSemantics(t *testing.T) {
	ctx := context.Background()
	a := EmailSetValue([]string{"A@example.com", "b@example.com"})
	b := EmailSetValue([]string{"b@example.com", "a@example.com"})
	if eq, _ := a.SetSemanticEquals(ctx, b); !eq {
		t.Error("sets differing only in case and order should be equal")
	}
	c := EmailSetValue([]string{"a@example.com"})
	if eq, _ := a.SetSemanticEquals(ctx, c); eq {
		t.Error("sets of different sizes compared equal")
	}
	if got := len(EmailSetValue([]string{"x@example.com", "x@example.com"}).Members()); got != 1 {
		t.Errorf("duplicates should collapse, got %d members", got)
	}
	if EmailSetNull().Members() != nil {
		t.Error("null set should have no members")
	}
}
