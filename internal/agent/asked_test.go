// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"encoding/json"
	"slices"
	"testing"
)

func askArgs(t *testing.T, questions ...Question) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{"questions": questions})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Claude Code's answer text, as it comes: several questions, a
// multi-select with the user's own words among the labels, and a free
// answer.
func TestAskedQuestionsReadsClaudeCodesAnswers(t *testing.T) {
	format := Question{Header: "Forme", Question: `Quelle forme veux-tu ? "vite"`, Options: []QuestionOption{{Label: "App Python (Recommandé)", Description: "Rapide."}, {Label: "Fork C++"}}}
	tabs := Question{Header: "Onglets", Question: "Que dois-je ajouter ?", MultiSelect: true, Options: []QuestionOption{{Label: "Menu des onglets cachés"}, {Label: "Groupés par type"}, {Label: "Rien"}}}
	free := Question{Header: "Accès", Question: "Tu préfères ?", Options: []QuestionOption{{Label: "C'est fait"}}}
	item := ChatItem{Kind: "tool", Tool: "AskUserQuestion", Args: askArgs(t, format, tabs, free),
		Text: `The user answered: "Quelle forme veux-tu ? "vite""="App Python (Recommandé)", "Que dois-je ajouter ?"="Groupés par type, Menu des onglets cachés, faire comme firefox, avec des flèches", "Tu préfères ?"="arrête-toi et donne la commande". Read the answers carefully — they may request clarification, changes, or that you not proceed — and follow what they actually say.`}
	got, ok := AskedQuestions(item)
	if !ok || len(got) != 3 {
		t.Fatalf("%v %+v", ok, got)
	}
	if !got[0].Answered || !slices.Equal(got[0].Picked, []string{"App Python (Recommandé)"}) || got[0].Own != "" || got[0].Options[0].Description != "Rapide." {
		t.Errorf("first: %+v", got[0])
	}
	if !slices.Equal(got[1].Picked, []string{"Menu des onglets cachés", "Groupés par type"}) || got[1].Own != "faire comme firefox, avec des flèches" || !got[1].MultiSelect {
		t.Errorf("multi-select: %+v", got[1])
	}
	if len(got[2].Picked) != 0 || got[2].Own != "arrête-toi et donne la commande" {
		t.Errorf("own words: %+v", got[2])
	}
	// A single choice is not split: "Rien, merci" is the user's own words.
	none := Question{Question: "Autre chose ?", Options: []QuestionOption{{Label: "Rien"}, {Label: "Tout"}}}
	item.Args, item.Text = askArgs(t, none), `The user answered: "Autre chose ?"="Rien, merci". Read the answers carefully.`
	if got, _ := AskedQuestions(item); len(got[0].Picked) != 0 || got[0].Own != "Rien, merci" {
		t.Errorf("single choice: %+v", got[0])
	}
	// The other wording of the same text.
	item.Args, item.Text = askArgs(t, free), `Your questions have been answered: "Tu préfères ?"="C'est fait". You can now continue with these answers in mind.`
	if got, _ := AskedQuestions(item); !slices.Equal(got[0].Picked, []string{"C'est fait"}) {
		t.Errorf("%+v", got)
	}
}

// 1loop's own request_user_input: answers by question id, "Other: " for
// the user's words; a call still waiting, or failed, has its questions and
// no answers.
func TestAskedQuestionsReadsOwnAnswers(t *testing.T) {
	args := askArgs(t, Question{ID: "plan", Question: "Which plan?", Options: []QuestionOption{{Label: "A"}, {Label: "B"}}}, Question{Question: "Name?"})
	item := ChatItem{Kind: "tool", Tool: "request_user_input", Args: args, Text: `{"answers":{"plan":"B","q2":"Other: call it Loop"}}`}
	got, ok := AskedQuestions(item)
	if !ok || !slices.Equal(got[0].Picked, []string{"B"}) || got[1].Own != "call it Loop" || !got[1].Answered {
		t.Fatalf("%+v", got)
	}
	for _, waiting := range []ChatItem{{Kind: "tool", Tool: "request_user_input", Args: args}, {Kind: "tool", Tool: "request_user_input", Args: args, Text: "x", Failed: "The user closed the questions without answering"}} {
		if got, ok := AskedQuestions(waiting); !ok || len(got) != 2 || got[0].Answered || got[1].Answered {
			t.Errorf("%+v", got)
		}
	}
	if _, ok := AskedQuestions(ChatItem{Tool: "shell", Args: args}); ok {
		t.Error("a shell call read as questions")
	}
	if verb, target, _ := DescribeTool(ChatItem{Kind: "tool", Tool: "AskUserQuestion", Args: args}, false); verb != "Asked" || target != "2 questions" {
		t.Errorf("%q %q", verb, target)
	}
}
