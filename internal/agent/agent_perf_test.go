// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTokenEstimateReasoningDetailsMatchesMarshal(t *testing.T) {
	msg := Message{
		Role:    "assistant",
		Content: "hello",
		ReasoningDetails: []map[string]any{
			{"id": "r1", "type": "reasoning.text", "text": "step one and step two", "index": float64(0)},
		},
	}
	got := tokenEstimate(msg)
	if got < 10 {
		t.Fatalf("tokenEstimate = %d, expected >= 10", got)
	}
}

func TestStaticToolGroupMaps(t *testing.T) {
	if !isAppTool("memory") || !isAppTool("settings") || isAppTool("read_file") {
		t.Fatalf("unexpected isAppTool results")
	}
	if got := groupOfTool("browser_navigate"); got != "panel_browser" {
		t.Fatalf("groupOfTool(browser_navigate) = %q, want panel_browser", got)
	}
	if got := groupOfTool("memory"); got != appToolGroup {
		t.Fatalf("groupOfTool(memory) = %q, want %q", got, appToolGroup)
	}
}

func TestProjectInstructionsCacheRefreshesOnChange(t *testing.T) {
	dir := t.TempDir()
	if got := projectInstructions(dir); got != "" {
		t.Fatalf("expected empty before AGENTS.md exists, got %q", got)
	}
	path := filepath.Join(dir, "AGENTS.md")
	if err := os.WriteFile(path, []byte("rule one"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := projectInstructions(dir); got == "" {
		t.Fatal("expected AGENTS.md content after creation")
	}
	if err := os.WriteFile(path, []byte("rule two updated"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := projectInstructions(dir); got == "" || got[len(got)-len("rule two updated"):] != "rule two updated" {
		t.Fatalf("expected refreshed AGENTS.md content, got %q", got)
	}
}
