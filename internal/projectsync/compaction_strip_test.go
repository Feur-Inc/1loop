// SPDX-License-Identifier: MPL-2.0

package projectsync

import (
	"encoding/json"
	"testing"

	"1loop/internal/agent"
)

func TestCleanDropsCompactionAndReasoningResponses(t *testing.T) {
	chat := Chat{
		ID: "c1",
		History: []agent.Message{
			{
				Role: "assistant",
				Responses: []json.RawMessage{
					json.RawMessage(`{"type":"reasoning","encrypted_content":"abc"}`),
					json.RawMessage(`{"type":"compaction","encrypted_content":"xyz"}`),
					json.RawMessage(`{"type":"message","content":"kept"}`),
				},
			},
		},
	}
	cleaned := chat.Portable()
	if len(cleaned.History) != 1 || len(cleaned.History[0].Responses) != 1 {
		t.Fatalf("cleaned responses = %d, want 1", len(cleaned.History[0].Responses))
	}
	if string(cleaned.History[0].Responses[0]) != `{"type":"message","content":"kept"}` {
		t.Fatalf("unexpected remaining response: %s", cleaned.History[0].Responses[0])
	}
}
