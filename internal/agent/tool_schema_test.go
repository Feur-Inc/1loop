// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"encoding/json"
	"slices"
	"testing"
)

// TestToolSchemasHaveNoNullOrEmptyEnum verifies that tool schemas sent to
// chat-completions and MCP clients never put null or "" in an enum array
// (Gemini's GenerateContentRequest rejects them with "enum[N]: cannot be
// empty", #800).
func TestToolSchemasHaveNoNullOrEmptyEnum(t *testing.T) {
	cfg := Config{
		Todo:     &TodoState{},
		Subchats: &SubchatAccess{},
		Goal:     &GoalState{},
	}
	check := func(label string, v any) {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("%s: marshal: %v", label, err)
		}
		var decoded any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("%s: unmarshal: %v", label, err)
		}
		var walk func(node any, path string)
		walk = func(node any, path string) {
			switch n := node.(type) {
			case map[string]any:
				if enum, ok := n["enum"].([]any); ok {
					for i, item := range enum {
						s, ok := item.(string)
						if !ok || s == "" {
							t.Errorf("%s %s.enum[%d] = %#v, want non-empty string", label, path, i, item)
						}
					}
				}
				for k, child := range n {
					walk(child, path+"."+k)
				}
			case []any:
				for i, child := range n {
					walk(child, path)
					_ = i
				}
			}
		}
		walk(decoded, "$")
	}

	check("coreToolDefinitions", coreToolDefinitions())
	check("allToolDefinitions", allToolDefinitions(cfg))
	check("claudeMCPToolList", claudeMCPToolList(claudeMCPDefinitions(cfg)))
}

// TestStrictResponsesToolsKeepNullInNullableEnums verifies that OpenAI's
// Responses API (strict: true) still gets null in nullable enum fields,
// without mutating the shared base definitions.
func TestStrictResponsesToolsKeepNullInNullableEnums(t *testing.T) {
	todo := todoToolDefinition()
	subchat := subchatToolDefinition()
	tools := responsesFunctions([]map[string]any{todo, subchat})

	raw, err := json.Marshal(tools)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	statusEnum := decoded[0]["parameters"].(map[string]any)["properties"].(map[string]any)["updates"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["status"].(map[string]any)["enum"].([]any)
	if !slices.Contains(statusEnum, nil) {
		t.Fatalf("strict update_todo status enum = %#v, want nil included", statusEnum)
	}
	for _, field := range []string{"context", "isolation"} {
		enum := decoded[1]["parameters"].(map[string]any)["properties"].(map[string]any)[field].(map[string]any)["enum"].([]any)
		if !slices.Contains(enum, nil) {
			t.Fatalf("strict subchat %s enum = %#v, want nil included", field, enum)
		}
	}

	// Base definitions must stay free of nil.
	baseStatus := todo["function"].(map[string]any)["parameters"].(map[string]any)["properties"].(map[string]any)["updates"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["status"].(map[string]any)["enum"]
	if _, ok := baseStatus.([]string); !ok {
		t.Fatalf("base update_todo status enum mutated to %T", baseStatus)
	}
}
