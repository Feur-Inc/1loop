// SPDX-License-Identifier: MPL-2.0

package agent

// request_user_input: the model asks the user instead of guessing. Each
// question offers up to 10 options; the user may always answer in their own
// words ("Other"). The run waits for the answers, from the desktop or the
// phone.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"1loop/internal/core"
)

type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

type Question struct {
	ID       string           `json:"id"`
	Header   string           `json:"header"`
	Question string           `json:"question"`
	Options  []QuestionOption `json:"options"`
	// MultiSelect: several options may be picked (Claude Code's
	// AskUserQuestion). The answer lists them, joined by ", ".
	MultiSelect bool `json:"multiSelect,omitempty"`
}

// QuestionRequest is the "question" event: the run waits for Answer(ID, …).
type QuestionRequest struct {
	ID        string     `json:"id"`
	Questions []Question `json:"questions"`
}

// OtherAnswer prefixes an answer the user wrote rather than picked.
const OtherAnswer = "Other: "

func questionToolDefinition() map[string]any {
	str := map[string]any{"type": "string"}
	return map[string]any{"type": "function", "function": map[string]any{
		"name":        "request_user_input",
		"description": "Ask the user when a choice is theirs to make (what to include, which approach, a missing detail) instead of guessing or widening the request. Ask as many questions as needed, together. Each offers at most 10 options, short and distinct; keep them few (2 to 4 is usual) and put the one you recommend first, with \"(Recommended)\" at the end of its label. The user can always answer in their own words instead; that answer starts with \"" + OtherAnswer + "\". id is a short snake_case key; header a label of 12 characters at most.",
		"parameters": map[string]any{"type": "object", "properties": map[string]any{
			"questions": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
				"id":       str,
				"header":   str,
				"question": str,
				"options": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
					"label":       str,
					"description": str,
				}, "required": []string{"label", "description"}, "additionalProperties": false}},
			}, "required": []string{"id", "header", "question", "options"}, "additionalProperties": false}},
		}, "required": []string{"questions"}, "additionalProperties": false},
	}}
}

// Antigravity fails any MCP call after 3 minutes, whatever limit it is given
// (agy 1.6.4): questions left longer than that lost the user's answer. There
// a call returns before that limit with the questions still open, and the
// model calls again to go on waiting, up to questionWait in all. The other
// harnesses set no limit: they wait until the user answers.
const questionWait = 20 * time.Minute

var agyQuestionCall = 165 * time.Second

type questionHoldKey struct{}

// questionHold is a run's questions left open between two calls.
type questionHold struct {
	mu   sync.Mutex
	open *openQuestions
}

// openQuestions are questions on the user's screen.
type openQuestions struct {
	request QuestionRequest
	answer  chan map[string]string
	asked   time.Time
	resumed bool // by a later call than the one that asked them
}

// holdQuestions lets a run's questions outlive the call that asked them; the
// returned function closes the ones still open, at the end of the run.
func (backend *App) holdQuestions(ctx context.Context) (context.Context, func()) {
	hold := &questionHold{}
	return context.WithValue(ctx, questionHoldKey{}, hold), func() { backend.closeQuestions(hold.swap(nil)) }
}

// swap leaves open in the hold and returns what was there.
func (hold *questionHold) swap(open *openQuestions) *openQuestions {
	hold.mu.Lock()
	defer hold.mu.Unlock()
	previous := hold.open
	hold.open = open
	return previous
}

func (backend *App) closeQuestions(open *openQuestions) {
	if open != nil {
		backend.mu.Lock()
		delete(backend.answers, open.request.ID)
		backend.mu.Unlock()
	}
}

// Asking says whether these questions still wait for the user.
func (backend *App) Asking(id string) bool {
	backend.mu.Lock()
	defer backend.mu.Unlock()
	return backend.answers[id] != nil
}

// resumes says whether a call goes on waiting for open: it asks nothing, or
// the same questions again.
func (open *openQuestions) resumes(questions []Question) bool {
	return len(questions) == 0 || slices.EqualFunc(questions, open.request.Questions, func(a, b Question) bool { return a.Question == b.Question })
}

// askUser shows the questions and waits for the answers.
func (backend *App) askUser(ctx context.Context, arguments string, begin func(), emit emitter) (string, error) {
	var args struct{ Questions []Question }
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return "", err
	}
	hold, _ := ctx.Value(questionHoldKey{}).(*questionHold)
	var open *openQuestions
	if hold != nil {
		if open = hold.swap(nil); open != nil && !open.resumes(args.Questions) {
			backend.closeQuestions(open) // others take their place
			open = nil
		}
	}
	if open != nil {
		open.resumed = true
		begin()
		emit("activity", Activity{State: "question"}) // on screen since the first call
	} else {
		var err error
		if open, err = backend.openQuestions(args.Questions); err != nil {
			return "", err
		}
		begin()
		emit("question", open.request)
	}
	var pause <-chan time.Time
	if hold != nil {
		timer := time.NewTimer(agyQuestionCall)
		defer timer.Stop()
		pause = timer.C
	}
	select {
	case answers := <-open.answer:
		backend.closeQuestions(open)
		if answers == nil {
			return "", fmt.Errorf("The user closed the questions without answering")
		}
		reply := map[string]any{"answers": answers}
		if open.resumed { // this call's arguments no longer say what was asked
			reply["questions"] = open.request.Questions
		}
		data, _ := json.Marshal(reply)
		return string(data), nil
	case <-pause:
		backend.closeQuestions(hold.swap(open))
		if time.Since(open.asked) >= questionWait {
			return fmt.Sprintf("The user has not answered in %d minutes. Stop waiting: end your turn, and say in your answer what you need from them.", int(questionWait/time.Minute)), nil
		}
		return "The user has not answered yet; the questions are still on their screen. Call request_user_input again now with an empty list ({\"questions\": []}) to go on waiting. Do not guess the answer and do not ask again in other words.", nil
	case <-ctx.Done():
		backend.closeQuestions(open)
		return "", ctx.Err()
	}
}

// openQuestions checks the questions and registers them for Answer.
func (backend *App) openQuestions(questions []Question) (*openQuestions, error) {
	if len(questions) == 0 {
		return nil, fmt.Errorf("Ask at least one question")
	}
	for i, question := range questions {
		if strings.TrimSpace(question.Question) == "" {
			return nil, fmt.Errorf("Question %d is empty", i+1)
		}
		if len(question.Options) > 10 {
			return nil, fmt.Errorf("%q offers %d options: give at most 10", question.Question, len(question.Options))
		}
		if question.ID == "" {
			questions[i].ID = fmt.Sprintf("q%d", i+1)
		}
	}
	open := &openQuestions{request: QuestionRequest{ID: core.Identifier(), Questions: questions}, answer: make(chan map[string]string, 1), asked: time.Now()}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if backend.answers == nil {
		backend.answers = map[string]chan map[string]string{}
	}
	backend.answers[open.request.ID] = open.answer
	return open, nil
}

// Answer gives the run the user's answers, by question id; nil when the user
// closed the questions.
func (backend *App) Answer(id string, answers map[string]string) bool {
	backend.mu.Lock()
	ch := backend.answers[id]
	backend.mu.Unlock()
	if ch == nil {
		return false
	}
	select {
	case ch <- answers:
	default:
	}
	return true
}

// claudeAskUser asks Claude Code's AskUserQuestion in 1loop's question
// prompt. Claude Code reads the answers from the permission response's
// updatedInput: by question text, the chosen label or the user's own words.
func (backend *App) claudeAskUser(ctx context.Context, input json.RawMessage, emit emitter) map[string]any {
	var in struct {
		Questions []struct {
			Question    string           `json:"question"`
			Header      string           `json:"header"`
			Options     []QuestionOption `json:"options"`
			MultiSelect bool             `json:"multiSelect"`
		} `json:"questions"`
	}
	updated := map[string]any{}
	if json.Unmarshal(input, &in) != nil || json.Unmarshal(input, &updated) != nil {
		return map[string]any{"behavior": "deny", "message": "1loop could not read these questions."}
	}
	questions := make([]Question, len(in.Questions))
	for i, question := range in.Questions {
		questions[i] = Question{ID: fmt.Sprintf("q%d", i+1), Header: question.Header, Question: question.Question, Options: question.Options, MultiSelect: question.MultiSelect}
	}
	arguments, _ := json.Marshal(map[string]any{"questions": questions})
	output, err := backend.askUser(ctx, string(arguments), func() {}, emit)
	if err != nil {
		return map[string]any{"behavior": "deny", "message": err.Error()}
	}
	var reply struct{ Answers map[string]string }
	_ = json.Unmarshal([]byte(output), &reply)
	answers := map[string]string{}
	for _, question := range questions {
		if answer := strings.TrimPrefix(reply.Answers[question.ID], OtherAnswer); answer != "" {
			answers[question.Question] = answer
		}
	}
	updated["answers"] = answers
	return map[string]any{"behavior": "allow", "updatedInput": updated}
}
