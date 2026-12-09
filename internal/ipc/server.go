// SPDX-License-Identifier: MPL-2.0

package ipc

import (
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"1loop/internal/core"
)

// Server serves 1loop's local IPC HTTP API over a private Unix socket
// (falling back to 127.0.0.1 if AF_UNIX is unavailable), authenticated by a
// per-session bearer token written to ipc.json.
type Server struct {
	endpoint     Endpoint
	endpointPath string
	listener     net.Listener
	http         *http.Server
	closeOnce    sync.Once
}

// Start opens the local IPC listener in dir (writing dir/ipc.json) and serves
// handler behind the session's bearer token.
func Start(dir string, handler http.Handler) (*Server, error) {
	return StartAt(filepath.Join(dir, EndpointFileName), handler)
}

// StartAt opens the local IPC listener for endpointPath and serves handler
// behind a fresh bearer token.
func StartAt(endpointPath string, handler http.Handler) (*Server, error) {
	dir := filepath.Dir(endpointPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	token, err := newToken()
	if err != nil {
		return nil, err
	}
	ln, network, address, err := listenLocal(dir)
	if err != nil {
		return nil, err
	}
	ep := Endpoint{
		Version: ProtocolVersion,
		PID:     os.Getpid(),
		Network: network,
		Address: address,
		Token:   token,
	}
	if err := WriteEndpoint(endpointPath, ep); err != nil {
		ln.Close()
		if network == "unix" {
			os.Remove(address)
		}
		return nil, err
	}
	srv := &Server{
		endpoint:     ep,
		endpointPath: endpointPath,
		listener:     ln,
		http: &http.Server{
			Handler:           protect(token, handler),
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       90 * time.Second,
			MaxHeaderBytes:    32 << 10,
		},
	}
	go srv.http.Serve(ln)
	return srv, nil
}

// Endpoint returns the active IPC endpoint metadata.
func (s *Server) Endpoint() Endpoint {
	if s == nil {
		return Endpoint{}
	}
	return s.endpoint
}

// EndpointPath returns the path to this server's ipc.json file.
func (s *Server) EndpointPath() string {
	if s == nil {
		return ""
	}
	return s.endpointPath
}

// Close shuts down the IPC server and cleans up its socket and ipc.json.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	var err error
	s.closeOnce.Do(func() {
		err = s.http.Close()
		if s.endpoint.Network == "unix" && s.endpoint.Address != "" {
			os.Remove(s.endpoint.Address)
		}
		RemoveEndpoint(s.endpointPath, s.endpoint.Token)
	})
	return err
}

func listenLocal(dir string) (net.Listener, string, string, error) {
	if sockPath, err := SocketPath(dir); err == nil {
		// Remove any stale socket left by a crashed instance.
		if conn, dialErr := net.DialTimeout("unix", sockPath, 300*time.Millisecond); dialErr == nil {
			conn.Close()
			// Another listener is alive on this socket; fall back to loopback
			// so we never clobber it.
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				return nil, "", "", err
			}
			return ln, "tcp", ln.Addr().String(), nil
		}
		if err := os.Remove(sockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			// Fall through to loopback if removal fails.
		} else if ln, err := net.Listen("unix", sockPath); err == nil {
			if err := os.Chmod(sockPath, 0600); err != nil {
				ln.Close()
				os.Remove(sockPath)
				return nil, "", "", err
			}
			return ln, "unix", sockPath, nil
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, "", "", err
	}
	return ln, "tcp", ln.Addr().String(), nil
}

func protect(token string, next http.Handler) http.Handler {
	expected := []byte(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		auth := r.Header.Get("Authorization")
		got, ok := strings.CutPrefix(auth, "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), expected) != 1 {
			core.Fail(w, http.StatusUnauthorized, "Missing or invalid IPC token")
			return
		}
		next.ServeHTTP(w, r)
	})
}
