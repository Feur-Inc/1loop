// SPDX-License-Identifier: MPL-2.0

package agent

// A chat that goes to another device takes its Claude Code session along
// when that device is signed in to the same account: Claude Code resumes it
// there, reasoning included, and Anthropic still has the conversation in its
// cache. Any other chat goes on from its messages.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// TravelAccount is a model account another device may have too. Key tells
// whether it is the same one without saying which.
type TravelAccount struct {
	Provider   string `json:"provider"`
	Key        string `json:"key"`
	Connection string `json:"connection"` // on the device that lists it
}

// TravelSession is a chat's session on its way to another device.
type TravelSession struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
	Mark     int    `json:"mark"` // how many of the chat's items it has seen
	Account  string `json:"account"`
}

var claudeSessionID = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)

// claudeAccountKey identifies the account a Claude Code folder is signed in
// to, "" when it is not or signs in another way.
func claudeAccountKey(home string) string {
	data, err := os.ReadFile(claudeStateFile(home))
	if err != nil {
		return ""
	}
	var state struct {
		OAuth *struct {
			Account      string `json:"accountUuid"`
			Organization string `json:"organizationUuid"`
		} `json:"oauthAccount"`
	}
	if json.Unmarshal(data, &state) != nil || state.OAuth == nil || state.OAuth.Account == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("1loop transfer\x00" + state.OAuth.Account + "\x00" + state.OAuth.Organization))
	return hex.EncodeToString(sum[:16])
}

// TravelAccounts are the accounts of these connections a session can follow.
func TravelAccounts(connections []Connection) []TravelAccount {
	var accounts []TravelAccount
	for _, conn := range connections {
		if conn.Provider != "claudecode" || !conn.Enabled {
			continue
		}
		if key := claudeAccountKey(conn.ClaudeHome()); key != "" {
			accounts = append(accounts, TravelAccount{conn.Provider, key, conn.ID})
		}
	}
	return accounts
}

// PackSession is the chat's session and its files, by their name in the
// session's folder, when one of accounts can go on with it; nil otherwise.
// The chat must be idle: its kept process is ended first.
func PackSession(chat string, cfg Config, accounts []TravelAccount) (*TravelSession, map[string]string) {
	endClaudeChat(chat)
	session := cfg.ClaudeSession()
	if cfg.Provider != "claudecode" || cfg.MachineID != "" || !claudeSessionID.MatchString(session) {
		return nil, nil
	}
	key := claudeAccountKey(cfg.ClaudeHome)
	known := false
	for _, account := range accounts {
		known = known || key != "" && account.Provider == cfg.Provider && account.Key == key
	}
	if !known {
		return nil, nil
	}
	dir := filepath.Join(claudeDataDir(cfg.ClaudeHome), "projects", claudeProjectName.ReplaceAllString(cfg.Workspace, "-"))
	files := map[string]string{}
	if info, err := os.Stat(filepath.Join(dir, session+".jsonl")); err != nil || !info.Mode().IsRegular() {
		return nil, nil
	}
	files[session+".jsonl"] = filepath.Join(dir, session+".jsonl")
	// Its subagents' conversations and its largest tool results.
	filepath.WalkDir(filepath.Join(dir, session), func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			if rel, err := filepath.Rel(dir, path); err == nil {
				files[filepath.ToSlash(rel)] = path
			}
		}
		return nil
	})
	return &TravelSession{Provider: cfg.Provider, ID: session, Mark: cfg.ClaudeMark(), Account: key}, files
}

// SessionFolder is where a session's files go for a chat that will work in
// workspace with this connection, "" when the account is not the session's.
func (session *TravelSession) SessionFolder(conn Connection, workspace string) string {
	if session == nil || session.Provider != "claudecode" || conn.Provider != session.Provider || !conn.Enabled ||
		!claudeSessionID.MatchString(session.ID) || claudeAccountKey(conn.ClaudeHome()) != session.Account {
		return ""
	}
	return filepath.Join(claudeDataDir(conn.ClaudeHome()), "projects", claudeProjectName.ReplaceAllString(workspace, "-"))
}

// SessionFile says whether name is one PackSession gives for this session.
func (session *TravelSession) SessionFile(name string) bool {
	return name == session.ID+".jsonl" || strings.HasPrefix(name, session.ID+"/") && path.Clean(name) == name && filepath.IsLocal(filepath.FromSlash(name)) && !strings.Contains(name, `\`)
}

// Attach makes the session the configuration's, which uses conn.
func (session *TravelSession) Attach(cfg *Config, conn Connection) {
	cfg.ClearSessions()
	cfg.ClaudeHome = conn.ClaudeHome()
	cfg.Session, cfg.SessionMark = claudeSessionRef(cfg.ClaudeHome, session.ID), session.Mark
}

// endClaudeChat ends the processes kept for a chat's next turn and waits for
// them: they write the session until they exit.
func endClaudeChat(id string) {
	claudeParked.Lock()
	var kept []*claudeProcess
	for chat, process := range claudeParked.byChat {
		if strings.HasPrefix(chat, id) {
			kept = append(kept, process)
			delete(claudeParked.byChat, chat)
		}
	}
	claudeParked.Unlock()
	for _, process := range kept {
		if process.idle != nil {
			process.idle.Stop()
		}
		process.end(false, 3*time.Second)
	}
	DropAgyChat(id)
}

// TransferredMessage starts a task again on the device it was transferred
// to. cut says its last step was interrupted rather than finished.
func TransferredMessage(from string, everything, cut bool) Message {
	text := "[Task transferred here from " + from + "]\nContinue the task exactly where it stopped, as if nothing had happened: do not start over, do not ask. The project's files, this conversation and the TODO list came along"
	if everything {
		text += ", ignored files and secrets included. What did not: commands left running, terminals, browser tabs, granted permissions, and the folders tools make again (dependencies, caches)."
	} else {
		text += ". What did not: commands left running, terminals, browser tabs, granted permissions, environment variables, ignored and generated files (dependencies, build outputs), secrets such as .env."
	}
	text += " If you need one of them, check and make it again."
	if cut {
		text += " Your last step was interrupted to leave at once: a command may have done half of its work. Check where it stands before you run it again."
	}
	return Message{Role: "user", Internal: true, Content: text}
}

// NotTransferredMessage starts it again where it was.
func NotTransferredMessage(problem string) Message {
	return Message{Role: "user", Internal: true, Content: fmt.Sprintf("[The task was not transferred: %s]\nIt goes on here, on the same device: continue exactly where it stopped.", problem)}
}

// Continue makes a goal that was active before it was saved active again.
func (state *GoalState) Continue() {
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.goal != nil && state.goal.Status == GoalPaused {
		state.goal.Status, state.goal.Reason = GoalActive, ""
	}
}

// Pause leaves a goal for the copy of the chat that goes on with it elsewhere.
func (state *GoalState) Pause() {
	if state == nil {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.goal != nil && state.goal.Status == GoalActive {
		state.goal.Status, state.goal.Reason = GoalPaused, "it goes on on the other device"
	}
}

// Active says whether the goal is being worked on.
func (state *GoalState) Active() bool {
	goal := state.Snapshot()
	return goal != nil && goal.Status == GoalActive
}
