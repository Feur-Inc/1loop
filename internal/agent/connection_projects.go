// SPDX-License-Identifier: MPL-2.0

package agent

// A connection may be limited to some projects (#613): a work account to
// the work projects, for example. Outside them its models are not offered
// (the picker, a subchat, automatic resumption, a chat's name), and a chat
// that has one refuses to run. Each engine names its projects its own way;
// "" is a chat that has none.

import "fmt"

// UsedIn says whether a connection may be used in a project.
func (conn Connection) UsedIn(project string) bool {
	return len(conn.Projects) == 0 || project != "" && Contains(conn.Projects, project)
}

// OutsideProjects is why a connection may not be used in a project, nil
// when it may.
func (conn Connection) OutsideProjects(project string) error {
	if conn.UsedIn(project) {
		return nil
	}
	return fmt.Errorf("“%s” is limited to other projects. Choose another model, or change its projects in the settings", conn.Name)
}

// KeepToProjects has a run refuse to start when its connection may not be
// used in its project.
func (cfg *Config) KeepToProjects(conn Connection, project string) {
	if err := conn.OutsideProjects(project); err != nil {
		cfg.selectionError = err
	}
}

// ChoicesIn are the models that may be used in a project: choices itself
// when every connection may.
func ChoicesIn(choices map[string]ModelChoice, project string) map[string]ModelChoice {
	limited := false
	for _, choice := range choices {
		if !choice.Connection.UsedIn(project) {
			limited = true
			break
		}
	}
	if !limited {
		return choices
	}
	kept := map[string]ModelChoice{}
	for label, choice := range choices {
		if choice.Connection.UsedIn(project) {
			kept[label] = choice
		}
	}
	return kept
}

// MoveProjects follows renamed projects: moved is a project's new name, or
// the same one. A deleted project stays listed, so that the connection does
// not become usable everywhere with its last one.
func MoveProjects(connections []Connection, choices map[string]ModelChoice, moved func(project string) string) {
	rename := func(projects []string) []string {
		var next []string // never in place: the list is shared with what is being saved
		for _, project := range projects {
			next = append(next, moved(project))
		}
		return next
	}
	for i := range connections {
		connections[i].Projects = rename(connections[i].Projects)
	}
	for label, choice := range choices {
		if len(choice.Connection.Projects) > 0 {
			choice.Connection.Projects = rename(choice.Connection.Projects)
			choices[label] = choice
		}
	}
}
