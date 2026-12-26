// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// claudeAsk runs claudeAskUser and answers its questions as the user would:
// answers by question id, or nil to close them.
func claudeAsk(t *testing.T, input string, answers map[string]string) (map[string]any, QuestionRequest) {
	t.Helper()
	backend := &App{}
	asked := make(chan QuestionRequest, 1)
	done := make(chan map[string]any, 1)
	go func() {
		done <- backend.claudeAskUser(context.Background(), json.RawMessage(input), func(event string, value any) {
			if event == "question" {
				asked <- value.(QuestionRequest)
			}
		})
	}()
	request := <-asked
	if !backend.Answer(request.ID, answers) {
		t.Fatal("the questions were not waiting for an answer")
	}
	return <-done, request
}

func TestClaudeAskUserQuestion(t *testing.T) {
	input := `{"questions":[
		{"question":"Which coffee?","header":"Coffee","multiSelect":false,"options":[{"label":"Espresso","description":"Short"},{"label":"Cold brew","description":"Cold"}]},
		{"question":"Which cup?","header":"Cup","multiSelect":false,"options":[{"label":"Mug","description":"Big"}]}]}`
	response, request := claudeAsk(t, input, map[string]string{"q1": "Espresso", "q2": OtherAnswer + "my own thermos"})
	if len(request.Questions) != 2 || request.Questions[0].Header != "Coffee" || len(request.Questions[0].Options) != 2 {
		t.Fatalf("questions shown: %+v", request.Questions)
	}
	if response["behavior"] != "allow" {
		t.Fatalf("response: %v", response)
	}
	updated := response["updatedInput"].(map[string]any)
	want := map[string]string{"Which coffee?": "Espresso", "Which cup?": "my own thermos"}
	if !reflect.DeepEqual(updated["answers"], want) {
		t.Fatalf("answers: %v, want %v", updated["answers"], want)
	}
	if questions, _ := updated["questions"].([]any); len(questions) != 2 { // Claude Code's own input stays
		t.Fatalf("updated input lost the questions: %v", updated)
	}

	multi := `{"questions":[{"question":"Which toppings?","header":"Toppings","multiSelect":true,"options":[{"label":"Milk","description":""},{"label":"Sugar","description":""}]}]}`
	response, request = claudeAsk(t, multi, map[string]string{"q1": "Milk, Sugar"})
	if !request.Questions[0].MultiSelect {
		t.Fatalf("multi-select lost: %+v", request.Questions[0])
	}
	if got := response["updatedInput"].(map[string]any)["answers"]; !reflect.DeepEqual(got, map[string]string{"Which toppings?": "Milk, Sugar"}) {
		t.Fatalf("multi-select answers: %v", got)
	}

	closed, _ := claudeAsk(t, input, nil)
	if closed["behavior"] != "deny" || closed["message"] == "" {
		t.Fatalf("closed questions: %v", closed)
	}
}

// askHeld runs askUser for a harness that stops long calls, and returns the
// questions' ids it shows, one per "question" event.
func askHeld(ctx context.Context, backend *App, arguments string, shown *[]string) (string, error) {
	return backend.askUser(ctx, arguments, func() {}, func(event string, value any) {
		if event == "question" {
			*shown = append(*shown, value.(QuestionRequest).ID)
		}
	})
}

const colourQuestion = `{"questions":[{"id":"colour","header":"Colour","question":"Which colour?","options":[{"label":"Red","description":""},{"label":"Blue","description":""}]}]}`

// Antigravity fails a call after 3 minutes: each call returns before, the
// questions stay on screen, and an answer given 19 minutes later arrives.
func TestQuestionsOutliveTheCallUnderAntigravity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		backend := &App{}
		ctx, done := backend.holdQuestions(context.Background())
		var shown []string
		start := time.Now()
		go func() {
			time.Sleep(19 * time.Minute)
			if !backend.Answer(shown[0], map[string]string{"colour": "Blue"}) {
				t.Error("the questions no longer waited after 19 minutes")
			}
		}()
		arguments, calls := colourQuestion, 0
		for {
			began := time.Now()
			output, err := askHeld(ctx, backend, arguments, &shown)
			if err != nil {
				t.Fatal(err)
			}
			if took := time.Since(began); took >= 3*time.Minute {
				t.Fatalf("a call lasted %v: Antigravity fails it", took)
			}
			calls++
			if questions, _ := AskedQuestions(ChatItem{Tool: "request_user_input", Args: arguments, Text: output}); strings.Contains(output, `"answers"`) {
				if len(questions) != 1 || questions[0].Question != "Which colour?" || !slices.Equal(questions[0].Picked, []string{"Blue"}) {
					t.Fatalf("read back as %+v from %s", questions, output)
				}
				break
			}
			if !strings.Contains(output, "has not answered yet") || !backend.Asking(shown[0]) {
				t.Fatalf("call %d: %s", calls, output)
			}
			time.Sleep(3 * time.Second) // the model calls again
			arguments = `{"questions":[]}`
		}
		if waited := time.Since(start); waited < 19*time.Minute || len(shown) != 1 || backend.Asking(shown[0]) {
			t.Fatalf("answered after %v, shown %d times", waited, len(shown))
		}
		done()
	})
}

// Past 20 minutes the model is told to stop waiting; an answer between two
// calls is kept; other questions replace the open ones; the end of the run
// closes them.
func TestHeldQuestionsEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		backend := &App{}
		ctx, done := backend.holdQuestions(context.Background())
		var shown []string
		start, output := time.Now(), ""
		for arguments := colourQuestion; !strings.Contains(output, "end your turn"); arguments = `{"questions":[]}` {
			output, _ = askHeld(ctx, backend, arguments, &shown)
			if time.Since(start) > 25*time.Minute {
				t.Fatalf("still waiting: %s", output)
			}
		}
		if waited := time.Since(start); waited < 20*time.Minute {
			t.Errorf("gave up after %v", waited)
		}
		if !backend.Answer(shown[0], map[string]string{"colour": "Red"}) {
			t.Error("an answer between two calls was refused")
		}
		if output, _ = askHeld(ctx, backend, `{"questions":[]}`, &shown); !strings.Contains(output, "Red") {
			t.Errorf("an answer between two calls was lost: %s", output)
		}
		askHeld(ctx, backend, colourQuestion, &shown)
		askHeld(ctx, backend, strings.Replace(colourQuestion, "Which colour?", "Which size?", 1), &shown)
		if len(shown) != 3 || backend.Asking(shown[1]) || !backend.Asking(shown[2]) {
			t.Errorf("shown %d, the replaced questions open %v", len(shown), backend.Asking(shown[1]))
		}
		done()
		if backend.Asking(shown[2]) {
			t.Error("the questions outlive the run")
		}
		if _, err := askHeld(ctx, backend, `{"questions":[]}`, &shown); err == nil {
			t.Error("nothing to wait for, and no error")
		}
	})
}

// The other harnesses wait for as long as the user needs, in one call.
func TestQuestionsWaitWithoutLimitElsewhere(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		backend := &App{}
		var shown []string
		go func() {
			time.Sleep(3 * time.Hour)
			backend.Answer(shown[0], map[string]string{"colour": "Red"})
		}()
		if output, err := askHeld(context.Background(), backend, colourQuestion, &shown); err != nil || output != `{"answers":{"colour":"Red"}}` {
			t.Fatalf("%s, %v", output, err)
		}
	})
}
