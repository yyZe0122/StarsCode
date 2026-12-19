package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestContractValidation(t *testing.T) {
	raw, err := os.ReadFile("../../protocol/ipc-contract.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, want string
		mutate     func(*contract)
	}{
		{"duplicate method", "duplicate method", func(c *contract) { c.Methods = append(c.Methods, c.Methods[0]) }},
		{"duplicate type", "duplicate type", func(c *contract) { c.Types = append(c.Types, c.Types[0]) }},
		{"duplicate group", "duplicate group", func(c *contract) { c.Groups = append(c.Groups, c.Groups[0]) }},
		{"duplicate frame", "duplicate frame", func(c *contract) { c.Frames = append(c.Frames, c.Frames[0]) }},
		{"unknown request", "unknown type", func(c *contract) { c.Methods[0].Request = "MissingRequest" }},
		{"unknown reply", "unknown type", func(c *contract) { c.Methods[0].Reply = "MissingReply" }},
		{"unknown field", "unknown field type", func(c *contract) { c.Types[0].Fields[0].Type = "[]MissingField" }},
		{"unknown Rust request", "unknown Rust request", func(c *contract) { c.Methods[0].RustRequest = "Box<Missing>" }},
		{"unknown UI reply", "unknown TypeScript type", func(c *contract) { c.Methods[0].TSReply = "MissingView[]" }},
		{"lowercase UI reply", "unknown TypeScript type", func(c *contract) { c.Methods[0].TSReply = "missingReply[]" }},
		{"nested lowercase reference", "unknown TypeScript type", func(c *contract) { c.Methods[0].TSRequest = "{ key?: Partial<Record<string, missingType>> }" }},
		{"template reference", "unknown TypeScript type", func(c *contract) { c.Methods[0].TSReply = "`node/${missingType}`" }},
		{"unknown typeof operand", "unknown TypeScript value", func(c *contract) { c.Methods[0].TSReply = "typeof missingValues[number]" }},
		{"subscription bypass", "unexpected subscription methods", func(c *contract) { c.Methods[0].SubscriptionMethods = []string{"subscribe"} }},
		{"unknown subscription owner", "unknown subscription method", func(c *contract) {
			for i, m := range c.Methods {
				if m.Name == "workflow_subscribe" {
					c.Methods[i].Name = "unrelated"
				}
			}
		}},
		{"missing group", "missing or unknown group", func(c *contract) { c.Methods[0].Group = "" }},
		{"invalid condition", "invalid field condition", func(c *contract) { c.Methods[0].Conditions["attachments"] = "unknown" }},
		{"connection bypass", "incomplete method policy", func(c *contract) { c.Methods[0].Connection = "either" }},
		{"missing mode policy", "incomplete method policy", func(c *contract) { c.Methods[0].Ephemeral = nil }},
		{"undeclared error", "undeclared error", func(c *contract) { c.Methods[0].Errors = []string{"never_declared"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			tc.mutate(&c)
			if err := c.validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		})
	}
}

func TestDuplicateJSONKey(t *testing.T) {
	if err := uniqueKeys(json.NewDecoder(strings.NewReader(`{"methods":[{"name":"first","name":"second"}]}`))); err == nil {
		t.Fatal("accepted duplicate key")
	}
}
