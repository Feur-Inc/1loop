// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"fmt"
	"slices"
	"time"
)

// AutoResume is what the user wants done when a provider's usage limit stops
// a run, for every conversation: the same model on another of their accounts,
// then another model, then waiting for the reset, as many times as it takes.
// Which one is looked up again at each limit, from the top: nothing is used
// up by having served once.
type AutoResume struct {
	Enabled bool `json:"enabled"`
	// Steps are the other models, in order, then a wait when waiting is
	// allowed. A 1loop from before Plan reads them as they are.
	Steps []ResumeStep `json:"steps"`
	// Plan is nil in a setting an older 1loop saved (see Upgrade).
	Plan *ResumePlan `json:"plan,omitempty"`
}

// ResumePlan is how the accounts, the other models and the wait are used.
type ResumePlan struct {
	// Accounts are the connections that take over from each other with the
	// same model and reasoning effort, the preferred one first. A chat on an
	// account that is not listed stays on it.
	Accounts []string `json:"accounts,omitempty"`
	// Share spreads the work: the account with the most left, instead of the
	// list's order.
	Share bool `json:"share,omitempty"`
	// Early changes account between two messages once less than this
	// percentage is left, 0 to use an account to its end.
	Early int `json:"early,omitempty"`
	// Patience is how many minutes to wait for the model rather than go on
	// with another one, 0 to change at once.
	Patience int `json:"patience,omitempty"`
	// MaxWait is the longest wait in minutes, 0 for however long it takes.
	MaxWait int `json:"maxWait,omitempty"`
	// Stay keeps the other model once its turn came, instead of going back
	// to the chat's own when that has usage again.
	Stay bool `json:"stay,omitempty"`
}

type ResumeStep struct {
	Action       string `json:"action"` // wait or switch
	ConnectionID string `json:"connectionId,omitempty"`
	Model        string `json:"model,omitempty"`
	Effort       string `json:"effort,omitempty"`
	Handoff      string `json:"handoff,omitempty"` // as_is or summary
	Level        string `json:"level,omitempty"`
}

// maxResumeSteps and maxResumeWait bound what a client can save: as many
// other models, and 30 days.
const (
	maxResumeSteps = 16
	maxResumeWait  = 30 * 24 * 60
)

// DefaultAutoResume is what turning it on does before anything is chosen:
// wait for the reset, every time.
func DefaultAutoResume() AutoResume {
	return AutoResume{Enabled: true, Steps: []ResumeStep{{Action: "wait"}}, Plan: &ResumePlan{}}
}

// Models are the other models, in order.
func (policy AutoResume) Models() []ResumeStep {
	var models []ResumeStep
	for _, step := range policy.Steps {
		if step.Action == "switch" {
			models = append(models, step)
		}
	}
	return models
}

// Waits says whether waiting for the reset is allowed.
func (policy AutoResume) Waits() bool {
	return slices.ContainsFunc(policy.Steps, func(step ResumeStep) bool { return step.Action == "wait" })
}

// Upgrade reads a setting without a plan, saved by an older 1loop or sent by
// an older client: its steps were tried once each in a run, so a user who
// wanted to wait every time added the same wait sixteen times. One wait now
// stands for them all. current is the setting it replaces, whose accounts an
// older client does not know: they are kept.
func (policy AutoResume) Upgrade(current *AutoResume) AutoResume {
	if policy.Plan != nil {
		return policy
	}
	models := policy.Models()
	next := AutoResume{Enabled: policy.Enabled, Plan: &ResumePlan{}}
	for i, step := range models {
		if !slices.Contains(models[:i], step) {
			next.Steps = append(next.Steps, step)
		}
	}
	if policy.Waits() {
		next.Steps = append(next.Steps, ResumeStep{Action: "wait"})
	}
	switch {
	case current != nil && current.Plan != nil:
		plan := *current.Plan
		next.Plan = &plan
	case len(models) > 0 && policy.Steps[0].Action == "wait":
		next.Plan.Patience = 5 * 60 // waiting came first: only a longer limit changes model
	}
	return next
}

// SavedAutoResume is a setting read back from disk, nil when it never was set.
func SavedAutoResume(saved *AutoResume) *AutoResume {
	if saved == nil {
		return nil
	}
	policy := saved.Upgrade(nil)
	return &policy
}

func (policy AutoResume) Validate() error {
	if len(policy.Steps) > maxResumeSteps+1 {
		return fmt.Errorf("Use at most %d other models.", maxResumeSteps)
	}
	for _, step := range policy.Steps {
		switch step.Action {
		case "wait":
		case "switch":
			if step.ConnectionID == "" || step.Model == "" {
				return fmt.Errorf("Choose an account and a model.")
			}
			if step.Handoff != "as_is" && step.Handoff != "summary" {
				return fmt.Errorf("Choose how to transfer the conversation.")
			}
			if step.Handoff == "summary" && !Contains([]string{LevelEverything, LevelNoOutputs, LevelMessages, LevelRecent}, step.Level) {
				return fmt.Errorf("Choose what the summary includes.")
			}
		default:
			return fmt.Errorf("Unknown resume option.")
		}
	}
	accounts := 0
	if plan := policy.Plan; plan != nil {
		accounts = len(plan.Accounts)
		if accounts > 64 {
			return fmt.Errorf("Use at most 64 accounts.")
		}
		for i, id := range plan.Accounts {
			if id == "" || slices.Contains(plan.Accounts[:i], id) {
				return fmt.Errorf("Choose each account once.")
			}
		}
		if plan.Early < 0 || plan.Early > 90 {
			return fmt.Errorf("Change account with 0 to 90 %% left.")
		}
		if plan.Patience < 0 || plan.Patience > maxResumeWait || plan.MaxWait < 0 || plan.MaxWait > maxResumeWait {
			return fmt.Errorf("Choose a wait of 30 days at most.")
		}
	}
	if policy.Enabled && len(policy.Steps) == 0 && accounts < 2 {
		return fmt.Errorf("Choose at least one thing to do: another account, another model, or waiting.")
	}
	return nil
}

// Turned is the setting switched on or off; on, before anything was chosen,
// waits for the reset every time.
func (policy *AutoResume) Turned(on bool) AutoResume {
	if policy == nil {
		next := DefaultAutoResume()
		next.Enabled = on
		return next
	}
	next := policy.Upgrade(nil)
	next.Enabled = on
	if next.Validate() != nil {
		next = DefaultAutoResume()
	}
	return next
}

// Accept checks a setting a client sent against the models and accounts
// there are, and returns it as it is to be saved. current is the one it
// replaces.
func (policy AutoResume) Accept(current *AutoResume, connections []Connection, choices map[string]ModelChoice) (AutoResume, error) {
	next := policy.Upgrade(current)
	plan := *next.Plan
	plan.Accounts = nil
	for _, id := range next.Plan.Accounts { // one removed since the client read the list is left out
		if slices.ContainsFunc(connections, func(conn Connection) bool { return conn.ID == id }) {
			plan.Accounts = append(plan.Accounts, id)
		}
	}
	next.Plan = &plan
	if err := next.Validate(); err != nil {
		return next, err
	}
	for _, step := range next.Models() {
		found := false
		for _, choice := range choices {
			if choice.Connection.ID == step.ConnectionID && choice.ID == step.Model && choice.Connection.Enabled {
				found = true
				break
			}
		}
		if !found {
			return next, fmt.Errorf("Resume model is unavailable")
		}
	}
	return next, nil
}

// ResumeHome is what a chat ran with before a usage limit moved it: it goes
// back there once usage does. At and AtModel are where the limit put it: a
// model or account the user chose since ends it.
type ResumeHome struct {
	ConnectionID string `json:"connectionId"`
	Model        string `json:"model"` // the model itself, never "default"
	Effort       string `json:"effort,omitempty"`
	Preset       bool   `json:"preset,omitempty"` // it was the account's Default, at PresetEffort
	PresetEffort string `json:"presetEffort,omitempty"`
	At           string `json:"at"`
	AtModel      string `json:"atModel"`
}

// ResumeConfig keeps the run's tools and conversation state while selecting
// a connection and model already chosen by the user.
func ResumeConfig(current Config, choice ModelChoice, key, effort string) Config {
	next := current
	next.selectionError, next.presetSelection = nil, nil
	base := choice.Connection.Config(current.Workspace)
	next.Provider, next.ConnectionID, next.AuthProfile, next.BaseURL = base.Provider, base.ConnectionID, base.AuthProfile, base.BaseURL
	next.ClaudeHome, next.ConnectionName = base.ClaudeHome, choice.Connection.Name
	next.APIKey, next.Model = key, choice.ID
	next.DefaultPreset = choice.IsDefaultPreset()
	next.AccountID, next.Residency = "", ""
	next.ReasoningMode, next.ServiceTier = choice.ReasoningMode, TierFor(choice, "")
	next.Effort = choice.DefaultEffort
	if Contains(choice.Efforts, effort) {
		next.Effort = effort
	}
	options := choice.Connection.ModelOptions[choice.ID]
	next.Routing = MergeOptions(base.Routing, options.Provider)
	next.Parameters = MergeOptions(base.Parameters, options.Parameters)
	next.CompactAt = options.CompactAt
	next.ApprovalMode = ApprovalFor(current.ApprovalMode, next)
	return ResolveDefault(next, choice.Connection, map[string]ModelChoice{"selected": choice})
}

// ResumeStepConfig is ResumeConfig for a step. The same model on another
// account keeps the chat's speed too, when that account offers it.
func ResumeStepConfig(current Config, choice ModelChoice, key string, step ResumeStep) Config {
	next := ResumeConfig(current, choice, key, step.Effort)
	if choice.ID == current.Model && choice.Connection.Provider == current.Provider {
		next.ServiceTier = TierFor(choice, current.ServiceTier)
	}
	return next
}

func ResumeStoredConfig(cfg Config) Config {
	home := cfg.Home
	if cfg.presetSelection != nil {
		selected := *cfg.presetSelection
		selected.InheritSession(cfg)
		selected.RanWith = cfg.RanWith
		cfg = selected
	}
	resumed := Config{
		DefaultPreset: cfg.DefaultPreset, ConnectionID: cfg.ConnectionID, AuthProfile: cfg.AuthProfile, ClaudeHome: cfg.ClaudeHome, Provider: cfg.Provider,
		BaseURL: cfg.BaseURL, Model: cfg.Model, Workspace: cfg.Workspace, MachineID: cfg.MachineID, Effort: cfg.Effort,
		ServiceTier: cfg.ServiceTier, ReasoningMode: cfg.ReasoningMode, Routing: cfg.Routing,
		Parameters: cfg.Parameters, RanWith: cfg.RanWith, Home: home,
	}
	resumed.InheritSession(cfg)
	return resumed
}

// waitText is a wait as people say it: 15 s, 12 min, 3 h 20 min.
func waitText(wait time.Duration) string {
	switch {
	case wait < time.Minute:
		return fmt.Sprintf("%d s", int(wait.Round(time.Second)/time.Second))
	case wait < time.Hour:
		return fmt.Sprintf("%d min", int(wait.Round(time.Minute)/time.Minute))
	}
	wait = wait.Round(time.Minute)
	hours, minutes := int(wait/time.Hour), int(wait%time.Hour/time.Minute)
	if minutes == 0 {
		return fmt.Sprintf("%d h", hours)
	}
	return fmt.Sprintf("%d h %d min", hours, minutes)
}
