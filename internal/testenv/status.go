// SPDX-License-Identifier: MPL-2.0

package testenv

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Status is a chat's ticket as it is shown: in the chat, on the settings
// page, on a paired phone.
type Status struct {
	Ticket      string `json:"ticket"`
	Environment string `json:"environment"` // its id
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	System      string `json:"system,omitempty"`
	Chat        string `json:"chat"`
	Title       string `json:"title"`
	Task        string `json:"task,omitempty"`
	State       string `json:"state"`
	Position    int    `json:"position,omitempty"` // in line, from 1
	// Ahead is who has it now: a chat, or another 1loop.
	Ahead string `json:"ahead,omitempty"`
	// AheadUntil is when that turn ends at the latest.
	AheadUntil int64 `json:"aheadUntil,omitempty"`
	Asked      int64 `json:"asked"` // milliseconds
	Since      int64 `json:"since,omitempty"`
	Until      int64 `json:"until,omitempty"`
}

func milliseconds(at time.Time) int64 {
	if at.IsZero() {
		return 0
	}
	return at.UnixMilli()
}

func (manager *Manager) statusLocked(turn *ticket) Status {
	env := turn.env
	if known, ok := manager.envLocked(turn.Env); ok {
		env = known // its name may have changed
	}
	status := Status{Ticket: turn.ID, Environment: turn.Env, Name: env.Name, Kind: env.Kind, System: env.System, Chat: turn.Chat, Title: turn.Title, Task: turn.Task, State: turn.State,
		Asked: milliseconds(turn.Asked), Since: milliseconds(turn.Since), Until: milliseconds(turn.Until)}
	if turn.State == Preparing && manager.busy[turn.Env] != nil {
		status.State = Waiting // it only looks whether the other 1loop is done
	} else if turn.State != Waiting {
		return status
	}
	status.Position = 1
	first := (*ticket)(nil) // the turn that ends first
	behind := false
	for _, other := range manager.tickets { // in the order they came
		if other == turn {
			behind = true
			continue
		}
		if other.Env != turn.Env {
			continue
		}
		if other.State == Waiting {
			if !behind {
				status.Position++
			}
		} else if first == nil || !other.Until.IsZero() && other.Until.Before(first.Until) {
			first = other
		}
	}
	if first != nil {
		status.Ahead, status.AheadUntil = "the chat “"+first.Title+"”", milliseconds(first.Until)
		if first.Title == "" {
			status.Ahead = "another chat"
		}
	} else if other := manager.busy[turn.Env]; other != nil {
		status.Ahead = other.name()
	}
	return status
}

// Chat is what a chat uses and waits for, in the order it asked.
func (manager *Manager) Chat(id string) []Status {
	if manager == nil {
		return nil
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	var out []Status
	for _, turn := range manager.tickets {
		if turn.Chat == id {
			out = append(out, manager.statusLocked(turn))
		}
	}
	return out
}

// View is an environment on the settings page, without its secrets.
type View struct {
	Environment
	Address       string   `json:"address"`
	HasPassword   bool     `json:"hasPassword"`
	HasPassphrase bool     `json:"hasPassphrase"`
	Projects      []string `json:"projects"` // the keys of those that may use it
	Line          []Status `json:"line"`     // who has it, then who waits
	Busy          string   `json:"busy,omitempty"`
	Trouble       string   `json:"trouble,omitempty"` // what the last cleaning could not do
}

// Overview is the settings page.
type Overview struct {
	Environments []View     `json:"environments"`
	Kinds        []KindInfo `json:"kinds"`
	Problem      string     `json:"problem,omitempty"`
}

// Overview is every environment, with its line.
func (manager *Manager) Overview() Overview {
	out := Overview{Environments: []View{}, Kinds: Kinds()}
	if manager == nil {
		return out
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.problem != nil {
		out.Problem = manager.problem.Error()
	}
	for _, env := range manager.envs {
		secrets := manager.secrets[env.ID]
		view := View{Environment: env, Address: env.Address(), HasPassword: secrets.Password != "", HasPassphrase: secrets.Passphrase != "", Projects: []string{}, Line: []Status{}, Trouble: manager.troubles[env.ID]}
		for project, ids := range manager.access {
			if slices.Contains(ids, env.ID) {
				view.Projects = append(view.Projects, project)
			}
		}
		slices.Sort(view.Projects)
		for _, waiting := range []bool{false, true} {
			for _, turn := range manager.tickets {
				if turn.Env == env.ID && (turn.State == Waiting) == waiting {
					view.Line = append(view.Line, manager.statusLocked(turn))
				}
			}
		}
		if other := manager.busy[env.ID]; other != nil {
			view.Busy = other.name()
		}
		out.Environments = append(out.Environments, view)
	}
	return out
}

// Names are the environments of a project, for its agents' instructions:
// "“Windows” (Windows, SSH)".
func (manager *Manager) Names(project string) []string {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	var names []string
	for _, env := range manager.envs {
		if slices.Contains(manager.access[project], env.ID) {
			names = append(names, "“"+env.Name+"” ("+env.what()+")")
		}
	}
	return names
}

func (env Environment) what() string {
	kind := map[string]string{SSH: "SSH", Android: "adb", Docker: "Docker"}[env.Kind]
	switch {
	case env.Kind == Android:
		return "Android device"
	case env.Kind == Docker && env.Container == "":
		return "a new Docker container of " + env.Image
	case kind == "" && env.System == "":
		return "reached by a command"
	case env.System == "":
		return kind
	case kind == "":
		return env.System
	}
	return env.System + ", " + kind
}

// Describe lists a project's environments for its agent: what each is, who
// has it, where the chat stands.
func (manager *Manager) Describe(chat, project string) string {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	var out []string
	for _, env := range manager.envs {
		if !slices.Contains(manager.access[project], env.ID) {
			continue
		}
		line := "“" + env.Name + "”: " + env.what() + fmt.Sprintf(", %d minutes a turn (%d at most)", env.minutes(), env.maxMinutes())
		used, waiting := 0, 0
		for _, turn := range manager.tickets {
			if turn.Env == env.ID && turn.State == Waiting {
				waiting++
			} else if turn.Env == env.ID {
				used++
			}
		}
		mine := manager.ticketLocked(chat, env.ID)
		switch {
		case mine != nil && mine.State == Active:
			line += fmt.Sprintf(". Yours until %s", mine.Until.Format("15:04"))
		case mine != nil && mine.State == Waiting:
			line += fmt.Sprintf(". You are number %d in line", manager.statusLocked(mine).Position)
		case mine != nil:
			line += ". Being prepared for you"
		case used >= env.slots() || waiting > 0 || manager.busy[env.ID] != nil:
			line += fmt.Sprintf(". Taken, %d in line", waiting)
		default:
			line += ". Free"
		}
		if env.Notes != "" {
			line += "\n  " + strings.ReplaceAll(env.Notes, "\n", "\n  ")
		}
		out = append(out, line)
	}
	if len(out) == 0 {
		return "This project has no test environment."
	}
	return strings.Join(out, "\n")
}

// NeedsApproval tells whether commands sent to an environment follow the
// chat's approval mode.
func (manager *Manager) NeedsApproval(project, name string) bool {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	env, err := manager.findLocked(project, name)
	return err != nil || !env.NoApproval
}

// Label is an environment's name as the user wrote it, for an approval.
func (manager *Manager) Label(project, name string) string {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if env, err := manager.findLocked(project, name); err == nil {
		return env.Name
	}
	return name
}
