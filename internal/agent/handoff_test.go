// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func longHistory(rounds, size int) []Message {
	var history []Message
	for i := 0; i < rounds; i++ {
		call := ToolCall{ID: "call" + string(rune('a'+i%26)) + strings.Repeat("x", i/26), Type: "function"}
		call.Function.Name, call.Function.Arguments = "read_file", `{"path":"main.go"}`
		history = append(history,
			Message{Role: "user", Content: "request " + strings.Repeat("u", 40)},
			Message{Role: "assistant", Content: "looking", ToolCalls: []ToolCall{call}, Usage: 999999},
			Message{Role: "tool", ToolCallID: call.ID, Content: strings.Repeat("o", size)},
			Message{Role: "assistant", Content: "done " + strings.Repeat("a", 40)})
	}
	return history
}

func TestHandoffNeeded(t *testing.T) {
	cfg := Config{Provider: "openai", ConnectionID: "chatgpt", Model: "gpt-6-luna"}
	history := []Message{{Role: "user", Content: "hi"}}
	if HandoffNeeded(cfg, history) {
		t.Fatal("a chat that never ran needs no handoff")
	}
	same := IdentityOf(cfg)
	cfg.RanWith = &same
	if HandoffNeeded(cfg, history) {
		t.Fatal("same model: no handoff")
	}
	other := RunIdentity{Provider: "vllm", ConnectionID: "local", Model: "qwen"}
	cfg.RanWith = &other
	if !HandoffNeeded(cfg, history) {
		t.Fatal("another provider needs a handoff")
	}
	// Claude Code changes models within its session: no handoff for that.
	claude := Config{Provider: "claudecode", ConnectionID: "claude", Model: "opus"}
	ran := IdentityOf(Config{Provider: "claudecode", ConnectionID: "claude", Model: "sonnet"})
	claude.RanWith = &ran
	if HandoffNeeded(claude, history) {
		t.Fatal("a model change inside Claude Code needs no handoff")
	}
}

func TestPlanHandoff(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // learned windows are saved there
	small := longHistory(2, 100)
	previous := Config{Provider: "vllm", ConnectionID: "local", Model: "qwen"}
	next := Config{Provider: "compatible", ConnectionID: "other", Model: "unknown-model"}
	learnWindow("other", "unknown-model", 100000)

	plan := PlanHandoff(&previous, next, small, nil, "Qwen", "Other")
	if plan.Recommended.Mode != "as_is" || plan.AsIsProblem != "" {
		t.Fatalf("a small conversation goes as it is: %+v", plan)
	}

	big := longHistory(30, 8000) // ~60k tokens of outputs
	plan = PlanHandoff(&previous, next, big, nil, "Qwen", "Other")
	if plan.Recommended.Mode != "summary" || plan.Recommended.Summarizer != "previous" {
		t.Fatalf("a large conversation is summarized by the cached previous model: %+v", plan.Recommended)
	}
	if plan.Problem(plan.Recommended) != "" {
		t.Fatalf("the recommendation must be valid: %s", plan.Problem(plan.Recommended))
	}

	huge := longHistory(40, 12000) // larger than the 100k window
	plan = PlanHandoff(nil, next, huge, nil, "Qwen", "Other")
	if plan.AsIsProblem == "" || plan.Problem(HandoffChoice{Mode: "as_is"}) == "" {
		t.Fatal("a conversation larger than the window cannot go as it is")
	}
	if plan.Summarizers[0].Problem == "" {
		t.Fatal("the previous model is gone: unavailable")
	}
	if plan.Recommended.Summarizer != "next" || plan.Problem(plan.Recommended) != "" {
		t.Fatalf("without the previous model, the new one summarizes a level it can read: %+v %s", plan.Recommended, plan.Problem(plan.Recommended))
	}
	if plan.Problem(HandoffChoice{Mode: "summary", Summarizer: "next", Level: LevelEverything}) == "" {
		t.Fatal("the whole conversation does not fit the new model's window")
	}

	// Back to Claude Code with its session: only the gap.
	claude := Config{Provider: "claudecode", ConnectionID: "claude", Session: "s1", SessionMark: 2}
	items := []ChatItem{{Kind: "user", Text: "a"}, {Kind: "assistant", Text: "b"}, {Kind: "user", Text: "meanwhile"}, {Kind: "assistant", Text: "with chatgpt"}}
	plan = PlanHandoff(&previous, claude, big, items, "Qwen", "Claude")
	if plan.Recommended.Mode != "as_is" || !strings.Contains(plan.AsIsNote, "resumes its own session") {
		t.Fatalf("Claude Code resumes and reads the gap: %+v", plan)
	}
}

func TestForProvider(t *testing.T) {
	history := []Message{
		{Role: "assistant", Usage: 5000, Responses: []json.RawMessage{json.RawMessage(`{"type":"reasoning","encrypted_content":"x"}`), json.RawMessage(`{"type":"message","role":"assistant"}`)}},
		{Role: "assistant", Responses: []json.RawMessage{json.RawMessage(`{"type":"reasoning","encrypted_content":"y"}`)}},
	}
	out := forProvider(history, Config{Provider: "openai"})
	if len(out) != 1 || len(out[0].Responses) != 1 || out[0].Usage != 0 {
		t.Fatalf("encrypted reasoning and token counts are dropped: %+v", out)
	}
}

func TestLevelText(t *testing.T) {
	history := longHistory(3, 50)
	everything := levelText(history, LevelEverything, 100000)
	noOutputs := levelText(history, LevelNoOutputs, 100000)
	messages := levelText(history, LevelMessages, 100000)
	if !strings.Contains(everything, "RESULT:") || strings.Contains(noOutputs, "RESULT:") || strings.Contains(messages, "TOOL ") {
		t.Fatal("levels keep what they say")
	}
	if !(len(everything) > len(noOutputs) && len(noOutputs) > len(messages)) {
		t.Fatal("each level is lighter than the one before")
	}
	recent := levelText(longHistory(50, 2000), LevelRecent, 4000)
	if len(recent)/4 > 4000*3/10+600 || !strings.HasSuffix(strings.TrimSpace(recent), strings.Repeat("a", 40)) {
		t.Fatalf("recent keeps the latest exchanges within the budget: %d", len(recent)/4)
	}
}

// A summary by the new model (no cache): the result keeps the latest
// exchange whole and the summary, within the new window.
func TestApplyHandoffSummary(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Goal: fix main.go. Next: run tests.\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer server.Close()
	next := Config{Provider: "compatible", ConnectionID: "srv", Model: "m", BaseURL: server.URL}
	learnWindow("srv", "m", 50000)
	history := longHistory(20, 3000)
	plan := PlanHandoff(nil, next, history, nil, "Previous", "New")
	choice := HandoffChoice{Mode: "summary", Summarizer: "next", Level: LevelMessages}
	result, err := (&App{}).ApplyHandoff(context.Background(), nil, next, history, choice, plan, func(string, any) {})
	if err != nil {
		t.Fatal(err)
	}
	joined := ""
	for _, m := range result.History {
		joined += m.Content + "\n"
	}
	if !strings.Contains(joined, "Goal: fix main.go") || !strings.Contains(joined, "Conversation handoff from Previous to New") {
		t.Fatalf("the summary leads the new history: %s", joined[:min(400, len(joined))])
	}
	if last := result.History[len(result.History)-1]; last.Role != "assistant" || !strings.HasPrefix(last.Content, "done ") {
		t.Fatalf("the latest exchange stays whole: %+v", last)
	}
	if HistoryEstimate(result.History) >= HistoryEstimate(history)/2 {
		t.Fatal("the handoff reduces the conversation")
	}
	if !strings.Contains(result.Note, "summary by New") {
		t.Fatalf("the note says who summarized: %s", result.Note)
	}
}

// Other models are offered one per account: a catalog of hundreds of
// models stays a short list.
func TestAddSummarizerOnePerAccount(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	plan := HandoffPlan{}
	for i := 0; i < 300; i++ {
		plan.AddSummarizer(fmt.Sprintf("model:router|m%d", i), fmt.Sprintf("m%d", i), Config{Provider: "openrouter", ConnectionID: "router", Model: fmt.Sprintf("m%d", i)}, "")
	}
	for i := 0; i < 20; i++ {
		plan.AddSummarizer(fmt.Sprintf("model:c%d|x", i), "x", Config{Provider: "compatible", ConnectionID: fmt.Sprintf("c%d", i), Model: "x"}, "")
	}
	if len(plan.Summarizers) != otherSummarizers || plan.Summarizers[0].ID != "model:router|m0" {
		t.Fatalf("one per account, %d at most: %d offered", otherSummarizers, len(plan.Summarizers))
	}
}

func TestMergeSameModels(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	// The account the chat ran with is gone; another one lists the same model.
	next := Config{Provider: "openai", ConnectionID: "work", Model: "gpt-6.1-mini", RanWith: &RunIdentity{Provider: "openai", ConnectionID: "old", Model: "gpt-6.1-sol"}}
	plan := PlanHandoff(nil, next, nil, nil, "gpt-6.1-sol", "GPT-6.1-Mini")
	plan.AddSummarizer("model:home|GPT-6.1-Sol", "GPT-6.1-Sol · Home", Config{Provider: "openai", ConnectionID: "home", Model: "GPT-6.1-Sol"}, "")
	plan.AddSummarizer("model:router|openai/gpt-6.1-mini", "GPT-6.1-Mini · Router", Config{Provider: "openrouter", ConnectionID: "router", Model: "openai/gpt-6.1-mini"}, "")
	plan.AddSummarizer("model:other|o5", "O5 · Other", Config{Provider: "openai", ConnectionID: "other", Model: "o5"}, "")
	plan.MergeSameModels()
	var ids []string
	for _, entry := range plan.Summarizers {
		ids = append(ids, entry.ID)
	}
	if got := strings.Join(ids, " "); got != "model:home|GPT-6.1-Sol next model:other|o5" {
		t.Fatalf("each model once, the available one kept: %s", got)
	}
}

// Two accounts of one provider offer the same model: the dialog tells them
// apart, and nothing a model reads names them.
func TestHandoffNamesAccounts(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "Perso") || strings.Contains(string(body), "Work") {
			t.Errorf("a model reads an account's name: %s", body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Goal.\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer server.Close()
	account := func(id, name string) Config {
		cfg := Connection{ID: id, Name: name, Provider: "compatible", BaseURL: server.URL}.Config("")
		cfg.Model = "m"
		return cfg
	}
	previous, next := account("perso", "Perso"), account("work", "Work")
	learnWindow("work", "m", 50000)
	learnWindow("perso", "m", 50000)
	history := longHistory(20, 3000)
	plan := PlanHandoff(&previous, next, history, nil, "GPT", "GPT")
	plan.AddSummarizer("model:third|m", "GPT", account("third", "Third"), "")
	now := time.Now()
	plan.ShowLeft(map[string]AccountLimits{
		"perso": {Windows: []AccountLimitWindow{NewAccountLimitWindow("5h", 4, now.Add(time.Hour)), NewAccountLimitWindow("7d", 60, now.Add(time.Hour))}},
		"work":  {Windows: []AccountLimitWindow{NewAccountLimitWindow("5h", 0, now.Add(-time.Hour)), NewAccountLimitWindow("7d", 90, now.Add(time.Hour))}},
	})
	plan.MergeSameModels()
	if !plan.SameModel() || plan.FromAccount != "Perso" || plan.ToAccount != "Work" {
		t.Fatalf("accounts: %+v", plan)
	}
	if plan.FromLeft != "5h 4 % left · 7d 60 % left" || plan.ToLeft != "7d 90 % left" {
		t.Errorf("left: %q, %q", plan.FromLeft, plan.ToLeft)
	}
	if len(plan.Summarizers) != 2 || plan.Summarizers[0].Account != "Perso" || plan.Summarizers[1].Account != "Work" {
		t.Errorf("both accounts can write the summary, a third one adds nothing: %+v", plan.Summarizers)
	}
	if !strings.HasPrefix(plan.AsIsNote, "Work reads") || strings.Contains(plan.Reason, "GPT") {
		t.Errorf("texts that do not tell the accounts apart: %q, %q", plan.AsIsNote, plan.Reason)
	}
	result, err := (&App{}).ApplyHandoff(context.Background(), &previous, next, history, HandoffChoice{Mode: "summary", Summarizer: "next", Level: LevelMessages}, plan, func(string, any) {})
	if err != nil {
		t.Fatal(err)
	}
	text := result.Note
	for _, message := range result.History {
		text += message.Content
	}
	if strings.Contains(text, "Perso") || strings.Contains(text, "Work") {
		t.Error("the conversation names an account")
	}
	if got := ModelOnAccount("Opus 5.6 · Claude Code", "Work"); got != "Opus 5.6 · Work" {
		t.Errorf("name: %q", got)
	}
}

// A CLI's model is not part of who the chat ran with, and is still the one
// named and called for the summary.
func TestRanChoice(t *testing.T) {
	choices := map[string]ModelChoice{}
	for _, account := range []string{"perso", "work"} {
		for _, model := range []string{"fable", "opus", "sonnet"} {
			choices[model+account] = ModelChoice{ID: model, Connection: Connection{ID: account, Provider: "claudecode"}}
		}
	}
	cfg := Config{Provider: "claudecode", ConnectionID: "perso", Model: "sonnet"}
	ran := RanAs(cfg)
	cfg.RanWith = ran
	if cfg.Model = "opus"; HandoffNeeded(cfg, []Message{{Role: "user", Content: "hi"}}) {
		t.Error("a model change inside Claude Code needs no handoff")
	}
	for range 20 { // a map's order changes
		if choice, ok := RanChoice(ran, "opus", choices); !ok || choice.ID != "sonnet" || choice.Connection.ID != "perso" {
			t.Fatalf("ran with %+v", choice)
		}
		if choice, _ := RanChoice(&RunIdentity{Provider: "claudecode", ConnectionID: "perso"}, "opus", choices); choice.ID != "opus" {
			t.Fatalf("an older chat ran with %+v", choice)
		}
		if choice, _ := RanChoice(&RunIdentity{Provider: "claudecode", ConnectionID: "perso"}, "gone", choices); choice.ID != "fable" {
			t.Fatalf("neither known: %+v", choice)
		}
	}
	if _, ok := RanChoice(&RunIdentity{Provider: "openai", ConnectionID: "perso", Model: "gone"}, "opus", choices); ok {
		t.Error("a model that is gone is not replaced")
	}
}

// The previous account at its limit, another one may write the summary in
// its place: the reason speaks of that one, and with none left, of what is
// recommended instead.
func TestHandoffReasonFollowsTheChoice(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	account := func(id, name string) Config {
		learnWindow(id, "m", 200000)
		cfg := Connection{ID: id, Name: name, Provider: "compatible"}.Config("")
		cfg.Model = "m"
		return cfg
	}
	previous, next, third := account("perso", "Perso"), account("work", "Work"), account("third", "Third")
	for _, both := range []bool{false, true} {
		plan := PlanHandoff(&previous, next, longHistory(30, 10000), nil, "GPT", "GPT")
		if !strings.HasPrefix(plan.Reason, "Perso writes") {
			t.Fatalf("usually: %q", plan.Reason)
		}
		plan.Summarizers[0].Problem = "At its limit."
		if both {
			plan.Summarizers[1].Problem = "At its limit."
		} else {
			plan.AddSummarizer("model:third|m", "GPT", third, "")
		}
		plan.MergeSameModels()
		plan.RecommendAvailable()
		if plan.Problem(plan.Recommended) != "" || strings.Contains(plan.Reason, "Perso") {
			t.Errorf("recommended %+v, because %q", plan.Recommended, plan.Reason)
		}
		if both != (plan.Recommended.Mode == "as_is") {
			t.Errorf("both at their limit %v: recommended %+v", both, plan.Recommended)
		}
	}
	// This error ends in a note of the chat, which models read.
	huge := longHistory(80, 10000)
	plan := PlanHandoff(&previous, next, huge, nil, "GPT", "GPT")
	if _, err := (&App{}).ApplyHandoff(context.Background(), &previous, next, huge, HandoffChoice{Mode: "as_is"}, plan, func(string, any) {}); err == nil || strings.Contains(err.Error(), "Work") {
		t.Errorf("too long: %v", err)
	}
}

// An imported Claude Code chat knows its model by its full name.
func TestRanChoiceOfAnImportedChat(t *testing.T) {
	account := Connection{ID: "perso", Provider: "claudecode"}
	choices := map[string]ModelChoice{
		"Default": {Connection: account, ID: "default", Resolved: "claude-opus-5-5[1m]"},
		"Opus":    {Connection: account, ID: "opus", Resolved: "claude-opus-5-5[1m]"},
		"Sonnet":  {Connection: account, ID: "sonnet", Resolved: "claude-sonnet-5-5"},
	}
	for ran, want := range map[string]string{"claude-opus-5-5": "opus", "claude-opus-5-5-20260301": "opus", "claude-sonnet-5-5": "sonnet", "claude-opus-5": "haiku"} {
		choices["Haiku"] = ModelChoice{Connection: account, ID: "haiku"}
		if choice, ok := RanChoice(&RunIdentity{Provider: "claudecode", ConnectionID: "perso", HarnessModel: ran}, "haiku", choices); !ok || choice.ID != want {
			t.Errorf("%s: %q, want %q", ran, choice.ID, want)
		}
	}
}

// A preset stands for a model: a chat did not run with it.
func TestRanChoiceIsNeverAPreset(t *testing.T) {
	account := Connection{ID: "perso", Provider: "claudecode", DefaultModels: map[string]string{"medium": "opus"}}
	choices := map[string]ModelChoice{"Default": {Connection: account, ID: "default"}, "Opus": {Connection: account, ID: "opus"}}
	for _, ran := range []string{"", "default"} {
		if choice, ok := RanChoice(&RunIdentity{Provider: "claudecode", ConnectionID: "perso", HarnessModel: ran}, "default", choices); !ok || choice.ID != "opus" {
			t.Errorf("ran %q: %q, want opus", ran, choice.ID)
		}
	}
}

// The error of a handoff ends in a row of the chat, which models read.
func TestHandoffErrorNamesNoAccount(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	previous := Connection{ID: "perso", Name: "Perso", Provider: "claudecode"}.Config("")
	next := Connection{ID: "work", Name: "Work", Provider: "claudecode"}.Config("")
	previous.Model, next.Model = "opus", "opus"
	history := longHistory(30, 10000)
	for _, left := range []*Config{&previous, nil} { // without its session, and gone
		plan := PlanHandoff(left, next, history, nil, "Opus", "Opus")
		_, err := (&App{}).ApplyHandoff(context.Background(), left, next, history, HandoffChoice{Mode: "summary", Summarizer: "previous", Level: LevelEverything}, plan, func(string, any) {})
		if err == nil || strings.Contains(err.Error(), "Perso") || !strings.HasPrefix(err.Error(), "Opus ") {
			t.Errorf("the error: %v", err)
		}
	}
}

// With no one to write the summary of a chat too long to send, nothing is
// recommended.
func TestHandoffRecommendsNothingUnavailable(t *testing.T) {
	plan := HandoffPlan{AsIsProblem: "Too long.", Reason: "Perso writes the summary.",
		Summarizers: []HandoffSummarizer{{ID: "previous", Problem: "At its limit."}, {ID: "next", Problem: "At its limit."}},
		Levels:      []HandoffLevel{{ID: LevelEverything}}, Recommended: HandoffChoice{Mode: "summary", Summarizer: "previous", Level: LevelEverything}}
	if plan.RecommendAvailable(); plan.Reason != "" {
		t.Errorf("still says %q", plan.Reason)
	}
}

// A client from before Account tells the summarizers apart by Name alone.
func TestHandoffPlanForAnyClient(t *testing.T) {
	plan := HandoffPlan{Summarizers: []HandoffSummarizer{{ID: "previous", Name: "Opus · Claude Code", Account: "Perso"}, {ID: "next", Name: "Opus · Claude Code", Account: "Work"},
		{ID: "a", Name: "Opus · Claude Code", Account: "Work"}, {ID: "b", Name: "GPT"}}}
	sent := plan.ForClient()
	names := map[string]bool{}
	for _, entry := range sent.Summarizers {
		names[entry.Name] = true
	}
	if len(names) != len(plan.Summarizers) || !names["Opus · Work"] || !names["Opus · Work (2)"] {
		t.Errorf("an older client lists %v", names)
	}
	sent.FromServer()
	if !slices.Equal(sent.Summarizers, plan.Summarizers) {
		t.Errorf("read back as %+v", sent.Summarizers)
	}
	old := HandoffPlan{Summarizers: []HandoffSummarizer{{ID: "next", Name: "Opus"}}} // an older server's
	if old.FromServer(); old.Summarizers[0].Name != "Opus" {
		t.Errorf("an older server's name became %q", old.Summarizers[0].Name)
	}
}
