// SPDX-License-Identifier: MPL-2.0

// Package ipc is 1loop's local inter-process communication layer and
// "1loop ctl" command-line client (#598).
//
// While 1loop desktop runs, it listens on a private Unix domain socket
// (falling back to 127.0.0.1 on systems without AF_UNIX) and writes a 0600
// discovery file (ipc.json) in its config directory with the address and a
// per-session bearer token. Every request must present that token.
package ipc

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	// ProtocolVersion is the IPC discovery file format version.
	ProtocolVersion = 1
	// EndpointFileName is the discovery file written next to state.json.
	EndpointFileName = "ipc.json"
	// SocketFileName is the Unix socket file in the config directory.
	SocketFileName = "ipc.sock"
	// EnvPath overrides the discovery file path for scripts and tests.
	EnvPath = "ONELOOP_IPC"
)

// Endpoint describes how local processes reach the running 1loop instance.
type Endpoint struct {
	Version int    `json:"version"`
	PID     int    `json:"pid"`
	Network string `json:"network"` // "unix" or "tcp"
	Address string `json:"address"` // socket path or "127.0.0.1:port"
	Token   string `json:"token"`
}

// DefaultEndpointPath returns the path to ipc.json, honoring ONELOOP_IPC.
func DefaultEndpointPath() (string, error) {
	if p := os.Getenv(EnvPath); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "1loop", EndpointFileName), nil
}

// SocketPath returns the Unix socket path for config directory dir.
// Unix socket paths are limited to ~104-108 bytes; if dir/ipc.sock is too
// long, it falls back to a private per-user runtime/temp folder, matching
// internal/server/admin.go (#514).
func SocketPath(dir string) (string, error) {
	path := filepath.Join(dir, SocketFileName)
	if len(path) < 100 {
		return path, nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(filepath.Clean(abs)))
	name := "1loop-ipc-" + hex.EncodeToString(sum[:6]) + ".sock"
	private := os.Getenv("XDG_RUNTIME_DIR")
	if private == "" {
		private = filepath.Join(os.TempDir(), fmt.Sprintf("1loop-ipc-%d", os.Getuid()))
		if err := os.Mkdir(private, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		info, err := os.Lstat(private)
		if err != nil {
			return "", err
		}
		if !info.IsDir() || info.Mode().Perm() != 0700 || !ownedByMe(info) {
			return "", fmt.Errorf("%s is not a private folder of this user", private)
		}
	}
	return filepath.Join(private, name), nil
}

// ReadEndpoint reads and validates an ipc.json file.
func ReadEndpoint(path string) (Endpoint, error) {
	if path == "" {
		var err error
		path, err = DefaultEndpointPath()
		if err != nil {
			return Endpoint{}, err
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Endpoint{}, fmt.Errorf("1loop is not running (no IPC file at %s)", path)
		}
		return Endpoint{}, fmt.Errorf("cannot read %s: %w", path, err)
	}
	var ep Endpoint
	if err := json.Unmarshal(data, &ep); err != nil {
		return Endpoint{}, fmt.Errorf("invalid IPC file %s: %w", path, err)
	}
	if ep.Network == "" || ep.Address == "" || ep.Token == "" {
		return Endpoint{}, fmt.Errorf("incomplete IPC file %s", path)
	}
	return ep, nil
}

// WriteEndpoint atomically writes ep to path with mode 0600.
func WriteEndpoint(path string, ep Endpoint) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(ep, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0600); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// RemoveEndpoint removes path only if it still belongs to token.
func RemoveEndpoint(path, token string) {
	if path == "" || token == "" {
		return
	}
	if ep, err := ReadEndpoint(path); err == nil && ep.Token == token {
		os.Remove(path)
	}
}

func newToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
