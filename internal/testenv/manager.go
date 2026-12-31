// SPDX-License-Identifier: MPL-2.0

package testenv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"1loop/internal/core"
	"1loop/internal/platform"
)

// Host is the 1loop the manager works for: a desktop or a server. Its
// functions are called without the manager's lock, from its goroutines.
type Host struct {
	// Chats says how these chats stand; one that is not in the answer was
	// deleted.
	Chats func(ids []string) map[string]ChatState
	// Tell gives a message to a chat's agent.
	Tell func(chat string, message Message)
	// Changed: what these chats show of their environments changed.
	Changed func(chats []string)
}

// ChatState is a chat, as the line needs to know it.
type ChatState struct {
	Title   string
	Project string // the key of its project's access list (SetAccess)
	Busy    bool   // its agent works: a turn, or a command in the background
}

// Message is what 1loop tells a chat's agent about an environment. Its
// first line says it all, for the transcript.
type Message struct {
	Text string
	// Wake: it starts a turn when the chat has none, as the agent waits for
	// it. Without, a chat at rest only shows it.
	Wake bool
}

// timing is how the line paces itself; tests use shorter times.
type timing struct {
	poll        time.Duration // between two looks at the line
	idle        time.Duration // a chat at rest keeps its environment this long
	unused      time.Duration // a turn not begun passes to the next after this
	warn        time.Duration // the agent is told this long before the end
	beat        time.Duration // between two signs of life on the lock
	stale       time.Duration // a lock without one for this long is taken over
	busyRetry   time.Duration // between two tries at a lock held elsewhere
	connect     time.Duration // one try to reach an environment
	connectWait time.Duration // between two tries
	boot        time.Duration // after a "before" command, for the VM to answer
	prepare     time.Duration // to make a container (its image may download)
	clean       time.Duration // one try at cleaning
	cleanWait   time.Duration // between two tries
	hook        time.Duration // a before or after command
}

var usualTiming = timing{poll: time.Second, idle: 3 * time.Minute, unused: 10 * time.Minute, warn: 5 * time.Minute, beat: 30 * time.Second, stale: 150 * time.Second, busyRetry: 10 * time.Second,
	connect: 45 * time.Second, connectWait: 5 * time.Second, boot: 4 * time.Minute, prepare: 15 * time.Minute, clean: 90 * time.Second, cleanWait: 3 * time.Second, hook: 5 * time.Minute}

// Manager owns the environments of one 1loop: their settings, the projects'
// access and the line.
type Manager struct {
	dir  string
	host Host
	time timing
	open func(Environment, Secrets) (link, error)

	mu       sync.Mutex
	problem  error // the settings could not be read: nothing is written over them
	envs     []Environment
	secrets  map[string]Secrets
	access   map[string][]string // project key → environment ids
	instance string              // this 1loop, on the locks it takes
	label    string              // and its name, for the other's user
	tickets  []*ticket           // in the order they came
	leftover map[string][]string // environment id → turns still to clean there
	troubles map[string]string   // environment id → what its last cleaning could not do
	ended    map[string]ending   // chat and environment → why its last turn ended
	busy     map[string]*foreign // environment id → the other 1loop that has it
	moves    int                 // projects renamed or deleted: a look begun before one is out of date
	started  bool
	closed   bool
	wakeUp   chan struct{}
	ctx      context.Context
	cancel   context.CancelFunc
	work     sync.WaitGroup // preparations and cleanings under way
	writing  sync.Mutex     // one save of the line at a time
}

type ending struct {
	reason string
	at     time.Time
}

// foreign is a lock another 1loop holds, and since when it has not moved.
type foreign struct {
	holder string
	since  time.Time
	next   time.Time // when to try again
}

func (other *foreign) name() string {
	// "instance turn label|beat"
	owner, _, _ := strings.Cut(other.holder, "|")
	if words := strings.SplitN(owner, " ", 3); len(words) == 3 {
		return words[2]
	}
	return "another 1loop"
}

type settingsFile struct {
	Environments []Environment       `json:"environments"`
	Access       map[string][]string `json:"access,omitempty"`
}

type lineFile struct {
	Instance string              `json:"instance"`
	Tickets  []*ticket           `json:"tickets,omitempty"`
	Leftover map[string][]string `json:"leftover,omitempty"`
	Troubles map[string]string   `json:"troubles,omitempty"`
}

// Open reads the environments kept in dir, "" to keep them in memory only.
// The line moves once Start is called.
func Open(dir string) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	manager := &Manager{dir: dir, time: usualTiming, open: openLink, secrets: map[string]Secrets{}, access: map[string][]string{}, leftover: map[string][]string{},
		troubles: map[string]string{}, ended: map[string]ending{}, busy: map[string]*foreign{}, wakeUp: make(chan struct{}, 1), ctx: ctx, cancel: cancel}
	var settings settingsFile
	var line lineFile
	for _, file := range []struct {
		name string
		into any
	}{{settingsName, &settings}, {secretsName, &manager.secrets}} {
		if err := manager.read(file.name, file.into); err != nil {
			manager.problem = fmt.Errorf("The test environments could not be read: %w", err)
		}
	}
	if err := manager.read(lineName, &line); err != nil {
		platform.Devf("testenv", "the line starts empty: %v", err) // only the turns under way are lost
		line = lineFile{}
	}
	manager.envs, manager.instance = settings.Environments, line.Instance
	if settings.Access != nil {
		manager.access = settings.Access
	}
	if manager.secrets == nil {
		manager.secrets = map[string]Secrets{}
	}
	if line.Leftover != nil {
		manager.leftover = line.Leftover
	}
	if line.Troubles != nil {
		manager.troubles = line.Troubles
	}
	if manager.instance == "" {
		manager.instance = core.Identifier()[:12]
	}
	for _, turn := range line.Tickets { // Start takes them up
		env, ok := manager.envLocked(turn.Env)
		if !ok || turn.ID == "" {
			continue
		}
		turn.env, turn.secrets, turn.done = env, manager.secrets[env.ID], make(chan struct{})
		turn.ctx, turn.cancel = context.WithCancel(ctx)
		switch {
		case turn.State == Active:
			turn.State, turn.Resume = Preparing, true
		case turn.State == Preparing && !turn.Resume: // begun again, in its place
			turn.State = Waiting
			manager.leaveLocked(env.ID, turn.ID)
		}
		manager.tickets = append(manager.tickets, turn)
	}
	manager.label = "1loop"
	if host, err := os.Hostname(); err == nil && host != "" {
		manager.label = "1loop on " + strings.Join(strings.Fields(strings.NewReplacer("|", " ", "\n", " ").Replace(host)), " ")
	}
	return manager
}

const (
	settingsName = "test-environments.json"
	secretsName  = "test-environments-secrets.json"
	lineName     = "test-environments-line.json"
)

func (manager *Manager) read(name string, into any) error {
	if manager.dir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(manager.dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = json.Unmarshal(data, into)
	}
	return err
}

func (manager *Manager) write(name string, value any) error {
	if manager.dir == "" {
		return nil
	}
	data, err := json.MarshalIndent(value, "", " ")
	if err != nil {
		return err
	}
	return core.WriteFileSafely(filepath.Join(manager.dir, name), 0o600, false, data)
}

func (manager *Manager) saveSettingsLocked() error {
	if manager.problem != nil {
		return manager.problem
	}
	return manager.write(settingsName, settingsFile{Environments: manager.envs, Access: manager.access})
}

// saveLineLocked keeps the line for the next start. A failure is not the
// chats' problem: the line goes on in memory.
func (manager *Manager) saveLineLocked() {
	if err := manager.write(lineName, lineFile{Instance: manager.instance, Tickets: manager.tickets, Leftover: manager.leftover, Troubles: manager.troubles}); err != nil {
		platform.Devf("testenv", "the line could not be saved: %v", err)
	}
}

func (manager *Manager) envLocked(id string) (Environment, bool) {
	for _, env := range manager.envs {
		if env.ID == id {
			return env, true
		}
	}
	return Environment{}, false
}

// Save adds an environment, or replaces the one with its id. keep leaves
// the secrets as they are, unless it now signs in to another machine: a
// password never goes to an address it was not typed for.
func (manager *Manager) Save(env Environment, secrets Secrets, keep bool) (Environment, error) {
	env = env.tidy()
	if err := env.Check(); err != nil {
		return env, err
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.problem != nil {
		return env, manager.problem
	}
	index := -1
	for i, other := range manager.envs {
		if other.ID == env.ID && env.ID != "" {
			index = i
		} else if strings.EqualFold(other.Name, env.Name) {
			return env, fmt.Errorf("Another environment is named “%s”", other.Name)
		}
	}
	if env.ID != "" && index < 0 {
		return env, fmt.Errorf("This environment was removed")
	}
	known := Secrets{}
	if index >= 0 {
		known = manager.secrets[env.ID]
		if !manager.envs[index].sameMachine(env) {
			if env.HostKey == manager.envs[index].HostKey {
				env.HostKey = ""
			}
			env.System = ""
			if keep && known != (Secrets{}) && env.Kind == SSH && env.Auth != "agent" {
				return env, fmt.Errorf("The address changed: enter the password again")
			}
		}
	}
	if keep {
		secrets = known
	}
	switch {
	case env.Kind != SSH || env.Auth == "agent":
		secrets = Secrets{}
	case env.Auth == "password":
		secrets.Passphrase = ""
		if secrets.Password == "" {
			return env, fmt.Errorf("Enter the password")
		}
	case env.Auth == "key":
		secrets.Password = ""
	}
	previous := slices.Clone(manager.envs)
	if index < 0 {
		env.ID = core.Identifier()[:12]
		manager.envs = append(manager.envs, env)
	} else {
		manager.envs[index] = env
	}
	manager.setSecretsLocked(env.ID, secrets)
	err := manager.write(secretsName, manager.secrets)
	if err == nil {
		err = manager.saveSettingsLocked()
	}
	if err != nil {
		manager.envs = previous
		manager.setSecretsLocked(env.ID, known)
		return env, fmt.Errorf("The environment could not be saved: %w", err)
	}
	manager.changedLocked(env.ID)
	return env, nil
}

func (manager *Manager) setSecretsLocked(id string, secrets Secrets) {
	if secrets == (Secrets{}) {
		delete(manager.secrets, id)
	} else {
		manager.secrets[id] = secrets
	}
}

// Delete forgets an environment. A turn on it ends: it is cleaned with the
// settings it began with.
func (manager *Manager) Delete(id string) error {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.problem != nil {
		return manager.problem
	}
	if _, ok := manager.envLocked(id); !ok {
		return nil
	}
	previous, access := manager.envs, manager.access
	manager.envs = slices.DeleteFunc(slices.Clone(manager.envs), func(env Environment) bool { return env.ID == id })
	manager.access = map[string][]string{}
	for project, ids := range access {
		if ids = slices.DeleteFunc(slices.Clone(ids), func(other string) bool { return other == id }); len(ids) > 0 {
			manager.access[project] = ids
		}
	}
	if err := manager.saveSettingsLocked(); err != nil {
		manager.envs, manager.access = previous, access
		return fmt.Errorf("The environment could not be removed: %w", err)
	}
	for _, turn := range slices.Clone(manager.tickets) {
		if turn.Env == id {
			manager.endLocked(turn, "the user removed this environment from 1loop", tellAlways)
		}
	}
	delete(manager.secrets, id)
	delete(manager.leftover, id)
	delete(manager.troubles, id)
	delete(manager.busy, id)
	manager.saveLineLocked()
	if err := manager.write(secretsName, manager.secrets); err != nil {
		return fmt.Errorf("The environment was removed, but not its password: %w", err)
	}
	return nil
}

// Access is what a project's agents may use: environment ids, none until
// the user chooses.
func (manager *Manager) Access(project string) []string {
	if manager == nil {
		return []string{}
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	return append([]string{}, manager.access[project]...)
}

// SetAccess chooses what a project's agents may use. A turn on another
// environment ends.
func (manager *Manager) SetAccess(project string, ids []string) error {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if project == "" {
		return fmt.Errorf("Choose a project")
	}
	var kept []string
	for _, env := range manager.envs { // in the list's order, the unknown ones left out
		if slices.Contains(ids, env.ID) {
			kept = append(kept, env.ID)
		}
	}
	previous := manager.access[project]
	manager.setAccessLocked(project, kept)
	if err := manager.saveSettingsLocked(); err != nil {
		manager.setAccessLocked(project, previous)
		return fmt.Errorf("The project's environments could not be saved: %w", err)
	}
	manager.wake() // the line looks at who lost access
	return nil
}

func (manager *Manager) setAccessLocked(project string, ids []string) {
	if len(ids) == 0 {
		delete(manager.access, project)
	} else {
		manager.access[project] = ids
	}
}

// MoveProjects follows projects renamed or deleted: moved gives a project's
// new key, "" for one that is gone.
func (manager *Manager) MoveProjects(moved func(project string) string) {
	if manager == nil {
		return
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	next, changed := map[string][]string{}, false
	manager.moves++
	for project, ids := range manager.access {
		key := moved(project)
		changed = changed || key != project
		if key != "" {
			next[key] = ids
		}
	}
	if changed {
		manager.access = next
		if err := manager.saveSettingsLocked(); err != nil {
			platform.Devf("testenv", "access could not be saved: %v", err)
		}
	}
}

// Offered tells whether a project's agents have an environment to use.
func (manager *Manager) Offered(project string) bool {
	if manager == nil || project == "" {
		return false
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	return len(manager.access[project]) > 0
}

// TestResult is what Test found.
type TestResult struct {
	Detail string `json:"detail,omitempty"`
	System string `json:"system,omitempty"`
	// HostKey is the key of a machine never met: the user is asked whether
	// to trust it.
	HostKey string `json:"hostKey,omitempty"`
}

// Test reaches an environment with these settings, saved or not. It takes
// no turn: it only connects.
func (manager *Manager) Test(ctx context.Context, env Environment, secrets Secrets, keep bool) (TestResult, error) {
	env = env.tidy()
	if env.Name == "" {
		env.Name = "it"
	}
	if err := env.Check(); err != nil {
		return TestResult{}, err
	}
	if keep {
		manager.mu.Lock()
		saved, ok := manager.envLocked(env.ID)
		if ok && saved.sameMachine(env) {
			secrets = manager.secrets[env.ID]
		} else if ok && manager.secrets[env.ID] != (Secrets{}) && env.Auth != "agent" {
			manager.mu.Unlock()
			return TestResult{}, fmt.Errorf("The address changed: enter the password again")
		}
		manager.mu.Unlock()
	}
	reach, err := manager.open(env, secrets)
	if err != nil {
		return TestResult{}, err
	}
	defer reach.close()
	ctx, cancel := context.WithTimeout(ctx, manager.time.connect)
	defer cancel()
	system, err := reach.connect(ctx)
	var unknown *UnknownHostKey
	if errors.As(err, &unknown) {
		return TestResult{HostKey: unknown.Key}, nil
	}
	if err != nil {
		return TestResult{}, err
	}
	manager.mu.Lock()
	for i := range manager.envs {
		if manager.envs[i].ID == env.ID && env.ID != "" && manager.envs[i].sameMachine(env) {
			manager.envs[i].System = system
		}
	}
	manager.mu.Unlock()
	return TestResult{Detail: "It answers: " + system + ".", System: system}, nil
}

// Devices are the Android devices adb sees, for the settings.
func Devices(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, _, err := outputOf(ctx, "", "adb", "devices")
	if err != nil {
		return nil, failure("adb", out, err)
	}
	devices := []string{}
	for _, line := range strings.Split(out, "\n") {
		if words := strings.Fields(line); len(words) == 2 && serialForm.MatchString(words[0]) {
			devices = append(devices, words[0])
		}
	}
	return devices, nil
}
