// SPDX-License-Identifier: MPL-2.0

// Package gitforge manages user-configured Git servers (Gitea/Forgejo, GitLab,
// GitHub/Enterprise, and generic/local Git servers) and their credentials.
// Credentials stay on the execution target with 0600 permissions and are never
// returned to the UI or exposed to models.
package gitforge

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Kind identifies the API / protocol spoken by a configured Git server.
const (
	KindGitea  = "gitea"
	KindGitLab = "gitlab"
	KindGitHub = "github"
	KindGit    = "git"
)

// AuthKind identifies how 1loop authenticates against a Git server.
const (
	AuthToken = "token"
	AuthBasic = "basic"
	AuthNone  = "none"
)

// Server is a persisted Git server configuration, including its secret token.
type Server struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Kind        string `json:"kind"` // gitea, gitlab, github, git
	URL         string `json:"url"`
	Auth        string `json:"auth"` // token, basic, none
	Username    string `json:"username,omitempty"`
	Token       string `json:"token,omitempty"`
	Enabled     bool   `json:"enabled"`
	InsecureTLS bool   `json:"insecureTls,omitempty"`
}

// PublicServer is safe to send to settings UIs and models: no secret token.
type PublicServer struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	URL         string `json:"url"`
	Auth        string `json:"auth"`
	Username    string `json:"username,omitempty"`
	HasToken    bool   `json:"hasToken"`
	Enabled     bool   `json:"enabled"`
	InsecureTLS bool   `json:"insecureTls,omitempty"`
}

// Status is the settings view of the Git servers connector.
type Status struct {
	Enabled bool           `json:"enabled"`
	Servers []PublicServer `json:"servers"`
}

// ServerInput is submitted by settings UIs to add or edit a server.
type ServerInput struct {
	ID          string `json:"id,omitempty"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	URL         string `json:"url"`
	Auth        string `json:"auth"`
	Username    string `json:"username,omitempty"`
	Token       string `json:"token,omitempty"`
	KeepToken   bool   `json:"keepToken,omitempty"`
	Enabled     bool   `json:"enabled"`
	InsecureTLS bool   `json:"insecureTls,omitempty"`
}

type fileStore struct {
	Enabled bool     `json:"enabled"`
	Servers []Server `json:"servers,omitempty"`
}

// Manager owns the persisted Git servers list and notifies listeners on change.
type Manager struct {
	mu      sync.Mutex
	dir     func() string
	changed chan struct{}
}

// Default is the process-wide Git servers manager.
var Default = NewManager(func() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "1loop")
})

// NewManager creates a Manager storing its config inside dir().
func NewManager(dir func() string) *Manager {
	return &Manager{dir: dir}
}

func (m *Manager) path() string {
	return filepath.Join(m.dir(), "git-forges.json")
}

func (m *Manager) loadLocked() (fileStore, error) {
	var st fileStore
	if m.dir == nil || m.dir() == "" {
		return st, errors.New("no configuration directory available for Git servers")
	}
	data, err := os.ReadFile(m.path())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return st, nil
		}
		return st, err
	}
	if len(data) == 0 {
		return st, nil
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, fmt.Errorf("could not read Git servers configuration: %w", err)
	}
	return st, nil
}

func (m *Manager) saveLocked(st fileStore) error {
	base := m.dir()
	if base == "" {
		return errors.New("no configuration directory available for Git servers")
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.path() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, m.path()); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if m.changed != nil {
		close(m.changed)
		m.changed = nil
	}
	return nil
}

// Changes returns a channel closed the next time the configuration changes.
func (m *Manager) Changes() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.changed == nil {
		m.changed = make(chan struct{})
	}
	return m.changed
}

func (s Server) public() PublicServer {
	return PublicServer{
		ID:          s.ID,
		Name:        s.Name,
		Kind:        s.Kind,
		URL:         s.URL,
		Auth:        s.Auth,
		Username:    s.Username,
		HasToken:    s.Token != "",
		Enabled:     s.Enabled,
		InsecureTLS: s.InsecureTLS,
	}
}

// Status returns the current global toggle and public server list.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, err := m.loadLocked()
	if err != nil {
		return Status{Servers: []PublicServer{}}
	}
	out := Status{Enabled: st.Enabled, Servers: make([]PublicServer, 0, len(st.Servers))}
	for _, s := range st.Servers {
		out.Servers = append(out.Servers, s.public())
	}
	return out
}

// Available reports whether the git_forge tool should be exposed to models:
// true only when the global toggle is on AND at least one server is enabled.
func (m *Manager) Available() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, err := m.loadLocked()
	if err != nil || !st.Enabled {
		return false
	}
	for _, s := range st.Servers {
		if s.Enabled {
			return true
		}
	}
	return false
}

// ActiveServers returns the enabled servers (without secrets).
func (m *Manager) ActiveServers() []PublicServer {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, err := m.loadLocked()
	if err != nil || !st.Enabled {
		return nil
	}
	var out []PublicServer
	for _, s := range st.Servers {
		if s.Enabled {
			out = append(out, s.public())
		}
	}
	return out
}

// SetEnabled turns the unified git_forge tool on or off.
func (m *Manager) SetEnabled(on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, err := m.loadLocked()
	if err != nil {
		return err
	}
	st.Enabled = on
	return m.saveLocked(st)
}

func validKind(kind string) bool {
	switch kind {
	case KindGitea, KindGitLab, KindGitHub, KindGit:
		return true
	}
	return false
}

func validAuth(auth string) bool {
	switch auth {
	case AuthToken, AuthBasic, AuthNone:
		return true
	}
	return false
}

func newID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// SaveServer creates or updates a Git server configuration.
func (m *Manager) SaveServer(in ServerInput) (PublicServer, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Kind = strings.ToLower(strings.TrimSpace(in.Kind))
	in.URL = strings.TrimRight(strings.TrimSpace(in.URL), "/")
	in.Auth = strings.ToLower(strings.TrimSpace(in.Auth))
	in.Username = strings.TrimSpace(in.Username)
	in.Token = strings.TrimSpace(in.Token)

	if in.Name == "" {
		return PublicServer{}, errors.New("enter a server name")
	}
	if !validKind(in.Kind) {
		return PublicServer{}, fmt.Errorf("unknown server type %q (use gitea, gitlab, github, or git)", in.Kind)
	}
	if in.URL == "" {
		return PublicServer{}, errors.New("enter a server URL or local path")
	}
	if in.Auth == "" {
		in.Auth = AuthToken
	}
	if !validAuth(in.Auth) {
		return PublicServer{}, fmt.Errorf("unknown authentication mode %q (use token, basic, or none)", in.Auth)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	st, err := m.loadLocked()
	if err != nil {
		return PublicServer{}, err
	}

	idx := -1
	if in.ID != "" {
		for i, s := range st.Servers {
			if s.ID == in.ID {
				idx = i
				break
			}
		}
	}
	for i, s := range st.Servers {
		if i != idx && strings.EqualFold(s.Name, in.Name) {
			return PublicServer{}, fmt.Errorf("a server named %q already exists", in.Name)
		}
	}

	token := in.Token
	if idx >= 0 && in.KeepToken && token == "" && in.Auth != AuthNone {
		token = st.Servers[idx].Token
	}
	if in.Auth == AuthNone {
		token = ""
	}

	srv := Server{
		ID:          in.ID,
		Name:        in.Name,
		Kind:        in.Kind,
		URL:         in.URL,
		Auth:        in.Auth,
		Username:    in.Username,
		Token:       token,
		Enabled:     in.Enabled,
		InsecureTLS: in.InsecureTLS,
	}
	if srv.ID == "" {
		srv.ID = newID()
	}
	if idx >= 0 {
		st.Servers[idx] = srv
	} else {
		st.Servers = append(st.Servers, srv)
	}
	if err := m.saveLocked(st); err != nil {
		return PublicServer{}, err
	}
	return srv.public(), nil
}

// SetServerEnabled enables or disables one server by ID.
func (m *Manager) SetServerEnabled(id string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, err := m.loadLocked()
	if err != nil {
		return err
	}
	for i := range st.Servers {
		if st.Servers[i].ID == id {
			st.Servers[i].Enabled = on
			return m.saveLocked(st)
		}
	}
	return fmt.Errorf("Git server %q not found", id)
}

// DeleteServer removes a server by ID.
func (m *Manager) DeleteServer(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, err := m.loadLocked()
	if err != nil {
		return err
	}
	for i := range st.Servers {
		if st.Servers[i].ID == id {
			st.Servers = append(st.Servers[:i], st.Servers[i+1:]...)
			return m.saveLocked(st)
		}
	}
	return fmt.Errorf("Git server %q not found", id)
}

// Get returns a server (including credentials) by ID regardless of enabled state,
// for connection testing from settings.
func (m *Manager) Get(id string) (Server, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, err := m.loadLocked()
	if err != nil {
		return Server{}, err
	}
	for _, s := range st.Servers {
		if s.ID == id {
			return s, nil
		}
	}
	return Server{}, fmt.Errorf("Git server %q not found", id)
}

// Resolve finds an enabled server by ID or name (case-insensitive). If ref is
// empty and exactly one server is enabled, that server is returned.
func (m *Manager) Resolve(ref string) (Server, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, err := m.loadLocked()
	if err != nil {
		return Server{}, err
	}
	if !st.Enabled {
		return Server{}, errors.New("custom Git servers tool is disabled in Settings")
	}
	var enabled []Server
	for _, s := range st.Servers {
		if s.Enabled {
			enabled = append(enabled, s)
		}
	}
	if len(enabled) == 0 {
		return Server{}, errors.New("no custom Git server is enabled in Settings")
	}
	ref = strings.TrimSpace(ref)
	if ref == "" {
		if len(enabled) == 1 {
			return enabled[0], nil
		}
		names := make([]string, len(enabled))
		for i, s := range enabled {
			names[i] = s.Name
		}
		return Server{}, fmt.Errorf("specify which server to use (available: %s)", strings.Join(names, ", "))
	}
	for _, s := range enabled {
		if s.ID == ref || strings.EqualFold(s.Name, ref) {
			return s, nil
		}
	}
	return Server{}, fmt.Errorf("enabled Git server %q not found", ref)
}
