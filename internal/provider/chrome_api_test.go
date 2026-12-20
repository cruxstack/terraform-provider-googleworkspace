// Copyright (c) CruxStack
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"strings"
	"testing"

	cp "google.golang.org/api/chromepolicy/v1"
)

func TestJSONEquivalent(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{`104857600`, `"104857600"`, true}, // INT64 comes back as a string
		{`34`, `34.0`, true},
		{`{"a":1,"b":[true,"x"]}`, `{"b":[true,"x"],"a":1}`, true},
		{`["a","b"]`, `["b","a"]`, false},
		{`"abc"`, `"abc"`, true},
		{`"12a"`, `12`, false},
		{`true`, `"true"`, false},
		{`null`, `null`, true},
		{`"007"`, `"7"`, false}, // strings compare exactly
		{`"a&b"`, `"a\u0026b"`, true},
	} {
		if got := jsonEquivalent(c.a, c.b); got != c.want {
			t.Errorf("jsonEquivalent(%s, %s) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// Google's schemas use unqualified type names, with enums at the top.
func TestChromeSchemaValidateGoogleShape(t *testing.T) {
	s := newChromeSchema("chrome.printers.Print", &cp.GoogleChromePolicyVersionsV1PolicySchema{
		Definition: &cp.Proto2FileDescriptorProto{Package: "chrome.printers",
			MessageType: []*cp.Proto2DescriptorProto{
				{Name: "Print", Field: []*cp.Proto2FieldDescriptorProto{
					{Name: "printingColorDefault", Type: "TYPE_ENUM", TypeName: "DefaultPrintColorEnum"},
					{Name: "limit", Type: "TYPE_MESSAGE", TypeName: "NullableLong"},
					{Name: "charges", Type: "TYPE_MESSAGE", TypeName: "ChargesEntry", Label: "LABEL_REPEATED"},
				}},
				{Name: "NullableLong", Field: []*cp.Proto2FieldDescriptorProto{{Name: "value", Type: "TYPE_INT64"}}},
				{Name: "ChargesEntry", Field: []*cp.Proto2FieldDescriptorProto{{Name: "key", Type: "TYPE_STRING"}, {Name: "value", Type: "TYPE_INT32"}}},
			},
			EnumType: []*cp.Proto2EnumDescriptorProto{{Name: "DefaultPrintColorEnum", Value: []*cp.Proto2EnumValueDescriptorProto{
				{Name: "DEFAULT_PRINT_COLOR_ENUM_COLOR"}, {Name: "DEFAULT_PRINT_COLOR_ENUM_MONOCHROME"}}}},
		},
	})
	if p := s.validate(map[string]string{"printingColorDefault": `"DEFAULT_PRINT_COLOR_ENUM_MONOCHROME"`, "limit": `{"value":"5"}`,
		"charges": `{"mon":1,"tue":2}`}); len(p) != 0 {
		t.Fatalf("valid values rejected: %v", p)
	}
	for vals, want := range map[string]string{
		`printingColorDefault="MONOCHROME"`: "one of DEFAULT_PRINT_COLOR_ENUM_COLOR",
		`limit={"valu":5}`:                  `no field "valu"`,
		`limit={"value":"abc"}`:             "whole number",
		`charges=[1]`:                       "must be an object",
		`limit=null`:                        "needs a value",
	} {
		k, v, _ := strings.Cut(vals, "=")
		p := s.validate(map[string]string{k: v})
		if len(p) != 1 || !strings.Contains(p[0], want) {
			t.Errorf("%s: got %v, want one problem containing %q", vals, p, want)
		}
	}
	if got := s.importValues(map[string]any{"limit": map[string]any{"value": "7"}}); got["limit"] != `{"value":7}` {
		t.Errorf("import should turn INT64 strings into numbers, got %s", got["limit"])
	}
}

func TestChromeSchemaValidate(t *testing.T) {
	s := newChromeSchema("chrome.users.Test", &cp.GoogleChromePolicyVersionsV1PolicySchema{
		Definition: &cp.Proto2FileDescriptorProto{Package: "chrome.users", MessageType: []*cp.Proto2DescriptorProto{
			{Name: "Test", Field: []*cp.Proto2FieldDescriptorProto{
				{Name: "count", Type: "TYPE_INT32"},
				{Name: "big", Type: "TYPE_INT64"},
				{Name: "names", Type: "TYPE_STRING", Label: "LABEL_REPEATED"},
				{Name: "mode", Type: "TYPE_ENUM", TypeName: ".chrome.users.Test.Mode"},
				{Name: "file", Type: "TYPE_MESSAGE", TypeName: ".chrome.users.File"},
			}, EnumType: []*cp.Proto2EnumDescriptorProto{{Name: "Mode", Value: []*cp.Proto2EnumValueDescriptorProto{{Name: "ON"}, {Name: "OFF"}}}}},
			{Name: "File", Field: []*cp.Proto2FieldDescriptorProto{{Name: "downloadUri", Type: "TYPE_STRING"}}},
		}},
	})
	ok := map[string]string{
		"count": `5`, "big": `"9007199254740993"`, "names": `["a","b"]`, "mode": `"ON"`, "file": `{"downloadUri":"https://x"}`,
	}
	if p := s.validate(ok); len(p) != 0 {
		t.Fatalf("valid values rejected: %v", p)
	}
	for vals, want := range map[string]string{
		`count=5.5`:        "whole number",
		`names="a"`:        "must be a list",
		`mode="MAYBE"`:     "one of ON, OFF",
		`file={"url":"x"}`: `no field "url"`,
		`nope=1`:           `no field "nope"`,
		`count=oops`:       "not valid JSON",
	} {
		k, v, _ := strings.Cut(vals, "=")
		p := s.validate(map[string]string{k: v})
		if len(p) != 1 || !strings.Contains(p[0], want) {
			t.Errorf("%s: got %v, want one problem containing %q", vals, p, want)
		}
	}
}
