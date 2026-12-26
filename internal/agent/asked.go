// SPDX-License-Identifier: MPL-2.0

package agent

// A call that asked the user (request_user_input, Claude Code's
// AskUserQuestion), read back for the tool panel: the questions, their
// options and what the user answered, instead of the call's JSON.

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

// AskedQuestion is one question of such a call, with its answer.
type AskedQuestion struct {
	Header      string           `json:"header,omitempty"`
	Question    string           `json:"question"`
	Options     []QuestionOption `json:"options,omitempty"`
	MultiSelect bool             `json:"multiSelect,omitempty"`
	Answered    bool             `json:"answered,omitempty"`
	Picked      []string         `json:"picked,omitempty"` // the options' labels the answer chose
	Own         string           `json:"own,omitempty"`    // the user's own words, beside or instead of options
}

// AsksUser says whether a tool is one that asks the user questions.
func AsksUser(tool string) bool {
	return tool == "request_user_input" || tool == "AskUserQuestion"
}

// AskedQuestions reads a question call: its questions from the arguments,
// the answers from its output when it has one. ok is false when the
// arguments hold no question.
func AskedQuestions(item ChatItem) (questions []AskedQuestion, ok bool) {
	if !AsksUser(item.Tool) {
		return nil, false
	}
	var args struct{ Questions []Question }
	if json.Unmarshal([]byte(item.Args), &args) != nil {
		return nil, false
	}
	output := ToolText(item)
	if len(args.Questions) == 0 && item.Failed == "" { // it went on waiting for an earlier call's, which its answer repeats (askUser)
		_ = json.Unmarshal([]byte(output), &args)
	}
	if len(args.Questions) == 0 {
		return nil, false
	}
	answers := make([]string, len(args.Questions))
	given := make([]bool, len(args.Questions))
	if item.Failed == "" && output != "" {
		if item.Tool == "AskUserQuestion" {
			texts := make([]string, len(args.Questions))
			for i, question := range args.Questions {
				texts[i] = question.Question
			}
			answers, given = claudeAnswers(output, texts)
		} else {
			var reply struct{ Answers map[string]string }
			if json.Unmarshal([]byte(output), &reply) == nil {
				for i, question := range args.Questions {
					id := question.ID
					if id == "" {
						id = "q" + strconv.Itoa(i+1)
					}
					answers[i], given[i] = reply.Answers[id]
				}
			}
		}
	}
	for i, question := range args.Questions {
		asked := AskedQuestion{Header: question.Header, Question: question.Question, Options: question.Options, MultiSelect: question.MultiSelect, Answered: given[i]}
		if given[i] {
			asked.Picked, asked.Own = pickedOptions(answers[i], question.Options, question.MultiSelect)
		}
		questions = append(questions, asked)
	}
	return questions, true
}

// claudeAnswers reads Claude Code's answer text: `"question"="answer",
// "question"="answer". You can now continue…`, the questions as asked.
func claudeAnswers(output string, questions []string) ([]string, []bool) {
	answers, given := make([]string, len(questions)), make([]bool, len(questions))
	starts, ends := make([]int, len(questions)), make([]int, len(questions))
	from := 0
	for i, question := range questions {
		marker := `"` + question + `"="`
		at := strings.Index(output[from:], marker)
		if at < 0 {
			starts[i] = -1
			continue
		}
		starts[i], ends[i] = from+at, from+at+len(marker)
		from = ends[i]
	}
	for i := range questions {
		if starts[i] < 0 {
			continue
		}
		stop := -1
		for j := i + 1; j < len(questions); j++ {
			if starts[j] >= 0 {
				stop = starts[j] - len(`, `)
				break
			}
		}
		if stop < 0 { // the last answer: up to the closing quote before the sentence that follows
			stop = strings.LastIndex(output, `". `)
			if stop < ends[i] {
				stop = strings.LastIndex(output, `"`)
			}
		} else {
			stop-- // the answer's closing quote
		}
		if stop < ends[i] || stop > len(output) || output[stop] != '"' {
			continue
		}
		answers[i], given[i] = output[ends[i]:stop], true
	}
	return answers, given
}

// pickedOptions splits an answer into the options it chose and the user's
// own words: a multi-select's labels come joined by ", ", own words among
// them; a single choice is one label or the user's own words, whole ("Rien,
// merci" is not the option "Rien"); an "Other: " answer is the user's own.
func pickedOptions(answer string, options []QuestionOption, multi bool) (picked []string, own string) {
	answer = strings.TrimSpace(answer)
	if rest, ok := strings.CutPrefix(answer, OtherAnswer); ok {
		return nil, strings.TrimSpace(rest)
	}
	labels := make([]string, 0, len(options))
	for _, option := range options {
		labels = append(labels, option.Label)
	}
	if slices.Contains(labels, answer) {
		return []string{answer}, ""
	}
	if !multi {
		return nil, answer
	}
	// The longest labels first: one may hold another.
	slices.SortFunc(labels, func(a, b string) int { return len(b) - len(a) })
	rest := ", " + answer + ", "
	for _, label := range labels {
		if label == "" {
			continue
		}
		if at := strings.Index(rest, ", "+label+", "); at >= 0 {
			picked = append(picked, label)
			rest = rest[:at] + ", " + rest[at+len(label)+4:]
		}
	}
	// In the options' order, as asked.
	slices.SortFunc(picked, func(a, b string) int {
		return slices.IndexFunc(options, func(o QuestionOption) bool { return o.Label == a }) - slices.IndexFunc(options, func(o QuestionOption) bool { return o.Label == b })
	})
	own = strings.Trim(strings.TrimSpace(rest), ", ")
	return picked, strings.TrimSpace(own)
}
