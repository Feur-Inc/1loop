// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Claude Code's safeguards can flag a request. It then answers with another
// model and stays on it (system message "model_refusal_fallback"), or ends
// the turn ("model_refusal_no_fallback", or an error in words when the user
// asked to be asked first). The chat says so in both cases.
// https://code.claude.com/docs/en/model-config#automatic-model-fallback

// ModelFlag is a request a model's safeguards flagged.
type ModelFlag struct {
	Model    string `json:"model"`              // the ID of the model that flagged it
	Fallback string `json:"fallback,omitempty"` // the model that answered instead, "" when the turn ended
	Category string `json:"category,omitempty"` // Claude's name for the subject: cyber, bio, frontier_llm…
	Local    bool   `json:"local,omitempty"`    // a subagent's request: the chat keeps its model
}

// FlaggedError ends a turn whose request was flagged and not answered.
type FlaggedError struct {
	Flag ModelFlag
	Text string // Claude Code's words
}

func (failure *FlaggedError) Error() string { return failure.Text }

// FlagSubject says a flag's category in words, "" without one.
func (flag ModelFlag) FlagSubject() string {
	switch flag.Category {
	case "cyber":
		return "cybersecurity"
	case "bio":
		return "biology"
	case "frontier_llm":
		return "frontier AI development"
	case "reasoning_extraction":
		return "Claude's reasoning"
	}
	return strings.ReplaceAll(flag.Category, "_", " ")
}

// Notice is the chat's line for a request another model answered.
func (flag ModelFlag) Notice() string {
	what, then := "this message", "Claude Code continues with "
	if flag.Local {
		what, then = "a subagent's request", "The subagent used "
	}
	subject := ""
	if about := flag.FlagSubject(); about != "" {
		subject = " (" + about + ")"
	}
	return fmt.Sprintf("%s's safeguards flagged %s%s. %s%s.", ModelName(flag.Model), what, subject, then, ModelName(flag.Fallback))
}

// ModelName is a Claude model's name from its ID: "Opus 5.6" for
// claude-opus-5-6. Another ID is returned as is.
func ModelName(id string) string {
	family := FamilyOf(ModelChoice{ID: id})
	name, claude := strings.CutPrefix(family.Name, "Claude ")
	if !claude || len(family.version) == 0 {
		return id
	}
	parts := make([]string, len(family.version))
	for i, part := range family.version {
		parts[i] = strconv.Itoa(part)
	}
	return name + " " + strings.Join(parts, ".")
}

// flagFallbacks is the model Claude Code documents for each model and
// subject; "" where it has none. The last one serves an unknown subject.
var flagFallbacks = map[string]struct{ cyber, bio, cryptanalysis, other string }{
	"Fable 5.2":  {"claude-opus-4-8", "claude-opus-5", "claude-fable-5-1", "claude-opus-5"},
	"Fable 5.1":  {"claude-opus-4-8", "claude-opus-5", "", "claude-opus-5"},
	"Fable 5":    {"claude-opus-4-8", "claude-opus-5", "", "claude-opus-5"},
	"Opus 5.6":   {"claude-opus-4-8", "claude-opus-5", "claude-opus-5-5", "claude-opus-5-5"},
	"Opus 5.5":   {"claude-opus-4-8", "claude-opus-5", "claude-opus-5", "claude-opus-5"},
	"Opus 5":     {"claude-opus-4-8", "", "", ""},
	"Sonnet 5.6": {"claude-sonnet-5", "claude-sonnet-5-5", "claude-sonnet-5-5", "claude-sonnet-5"},
	"Sonnet 5.5": {"claude-sonnet-5", "", "", "claude-sonnet-5"},
}

// Alternative is the model to offer after a flag that ended the turn, ""
// when there is none.
func (flag ModelFlag) Alternative() string {
	models := flagFallbacks[ModelName(flag.Model)]
	switch flag.Category {
	case "cyber":
		return models.cyber
	case "bio":
		return models.bio
	case "cryptanalysis":
		return models.cryptanalysis
	}
	return models.other
}

// FindClaudeModel is the choice of a connection that runs the model id,
// under its own ID or an alias ("opus").
func FindClaudeModel(choices map[string]ModelChoice, connection, id string) (label string, choice ModelChoice, ok bool) {
	var labels []string
	for label, choice := range choices {
		if choice.Connection.ID == connection && choice.ID != "default" && (choice.ID == id || choice.Resolved == id) {
			labels = append(labels, label)
		}
	}
	if len(labels) == 0 {
		return "", ModelChoice{}, false
	}
	slices.Sort(labels)
	return labels[0], choices[labels[0]], true
}

var (
	flaggedText   = regexp.MustCompile(`^(?:API Error: )?((?:Opus|Sonnet|Haiku|Fable) [0-9.]+)(?:'s (?:[a-z]+ )?safeguards flagged| has safety measures that flagged) `)
	flaggedDetail = regexp.MustCompile("Details: `?\\[([a-z_]+)\\]")
)

// flaggedAnswer reads a flag from Claude Code's words, when it ended the turn
// without its system message.
func flaggedAnswer(text string) (ModelFlag, bool) {
	found := flaggedText.FindStringSubmatch(text)
	if found == nil {
		return ModelFlag{}, false
	}
	flag := ModelFlag{Model: "claude-" + strings.ToLower(strings.NewReplacer(" ", "-", ".", "-").Replace(found[1]))}
	if detail := flaggedDetail.FindStringSubmatch(text); detail != nil {
		flag.Category = detail[1]
	}
	return flag, true
}
