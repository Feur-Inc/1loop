// SPDX-License-Identifier: MPL-2.0

//go:build !js

package engine

import (
	"context"
	"testing"
	"time"

	"1loop/internal/agent"
	"1loop/internal/loopy"
)

func waitForCard(t *testing.T, e *Engine, kind string) loopy.Message {
	t.Helper()
	var msg loopy.Message
	until(t, "a "+kind+" card", func() bool {
		var ok bool
		msg, ok = cardWaiting(e, kind)
		return ok
	})
	return msg
}

func TestAgentApprovalEventBecomesCard(t *testing.T) {
	for _, tc := range []struct {
		name   string
		button string
		want   bool
	}{
		{"allow", "Allow", true},
		{"deny", "Deny", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &fakeHost{backend: &agent.App{Approvals: map[string]chan agent.ApprovalAnswer{}}}
			e, err := Open(context.Background(), t.TempDir(), host)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { e.Close() })

			id := "req-" + tc.name
			ch := make(chan agent.ApprovalAnswer, 1)
			host.backend.Approvals[id] = ch

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			e.event(ctx, &run{}, "approval", map[string]any{
				"id":      id,
				"title":   "Web search",
				"preview": "query: weather",
			})

			msg := waitForCard(t, e, "approval")
			if msg.Card.Title != "Web search" || msg.Card.Body != "query: weather" {
				t.Fatalf("unexpected card: %+v", msg.Card)
			}
			if err := e.Answer(loopy.Answer{Message: msg.ID, Answer: tc.button}); err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-ch:
				if got.Allow != tc.want {
					t.Fatalf("approval Allow = %v, want %v", got.Allow, tc.want)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for approval answer")
			}
		})
	}
}

func TestAgentQuestionEventBecomesCard(t *testing.T) {
	host := &fakeHost{backend: &agent.App{Approvals: map[string]chan agent.ApprovalAnswer{}}}
	e, err := Open(context.Background(), t.TempDir(), host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req := agent.QuestionRequest{
		ID: "q-req-1",
		Questions: []agent.Question{
			{
				ID:       "color",
				Header:   "Theme",
				Question: "Which colour?",
				Options: []agent.QuestionOption{
					{Label: "Blue", Description: "Cool"},
					{Label: "Red", Description: "Warm"},
				},
			},
		},
	}

	e.event(ctx, &run{}, "question", req)
	msg := waitForCard(t, e, "choice")
	if msg.Card.Title != "Which colour?" || msg.Card.Subtitle != "Theme" {
		t.Fatalf("unexpected question card: %+v", msg.Card)
	}
	if len(msg.Card.Options) != 2 || msg.Card.Options[0].Label != "Blue" {
		t.Fatalf("unexpected options: %+v", msg.Card.Options)
	}
	if err := e.Answer(loopy.Answer{Message: msg.ID, Answer: "Blue"}); err != nil {
		t.Fatal(err)
	}
	until(t, "card answered", func() bool {
		m, ok := e.message(msg.ID)
		return ok && m.Card != nil && m.Card.Answer == "Blue"
	})
}
