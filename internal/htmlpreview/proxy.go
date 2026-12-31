// SPDX-License-Identifier: MPL-2.0

// Package htmlpreview lets a browser show a project's HTML file as a real
// page without giving it the computer: the page's files come from the
// project alone, and the rest of its traffic reaches the internet but no
// address of this computer or its network.
//
// The browser of the previews sends everything through a Proxy, loopback
// addresses included (browser.Engine's Proxy). Each previewed page is a
// Site: a host name of its own under .localhost, impossible to guess, that
// exists only in the proxy. So a page has an origin like a real site's
// (modules, fetch and storage work, unlike with file://), on files that may
// be on this computer, an SSH machine or a server.
package htmlpreview

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"time"
)

// errLocal is a connection to this computer or its network.
var errLocal = errors.New("a preview cannot reach this computer or its network")

// Proxy is the only way out of the previews' browser.
type Proxy struct {
	ctx      context.Context
	listener net.Listener
	allowed  func(netip.AddrPort) bool // public, but in tests
	dialer   net.Dialer
	forward  *httputil.ReverseProxy
	mu       sync.Mutex
	sites    map[string]*Site // by host name
}

// Start listens on this computer until ctx ends. Only what knows a site's
// name gets its files.
func Start(ctx context.Context) (*Proxy, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	proxy := &Proxy{ctx: ctx, listener: listener, allowed: func(to netip.AddrPort) bool { return public(to.Addr()) }, sites: map[string]*Site{}}
	proxy.dialer = net.Dialer{Timeout: 15 * time.Second, Control: proxy.control}
	quiet := log.New(io.Discard, "", 0)
	proxy.forward = &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) { request.Out.Host = request.In.Host },
		Transport: &http.Transport{
			DialContext:           proxy.dialer.DialContext,
			DisableCompression:    true, // the page's own Accept-Encoding goes through
			MaxIdleConns:          32,
			IdleConnTimeout:       30 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) { refuse(w, err) },
		ErrorLog:     quiet,
	}
	server := &http.Server{Handler: proxy, ReadHeaderTimeout: 30 * time.Second, ErrorLog: quiet}
	context.AfterFunc(ctx, func() { server.Close() })
	go server.Serve(listener)
	return proxy, nil
}

// Address is the proxy's, for the browser.
func (proxy *Proxy) Address() string { return "http://" + proxy.listener.Addr().String() }

// control runs on every address about to be connected to, once its name is
// resolved: a public name that leads to this computer is refused too.
func (proxy *Proxy) control(_, address string, _ syscall.RawConn) error {
	to, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if !proxy.allowed(to) {
		return errLocal
	}
	return nil
}

func (proxy *Proxy) site(host string) *Site {
	proxy.mu.Lock()
	defer proxy.mu.Unlock()
	return proxy.sites[strings.ToLower(host)]
}

func (proxy *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodConnect:
		if named(r.Host) {
			refuse(w, errLocal)
			return
		}
		proxy.tunnel(w, r)
	case r.URL.Host == "": // asked as a web server, not as a proxy
		http.Error(w, "Not a web site", http.StatusBadRequest)
	case r.URL.Scheme != "http":
		http.Error(w, "Not supported", http.StatusBadRequest)
	default:
		if site := proxy.site(r.URL.Hostname()); site != nil && (r.URL.Port() == "" || r.URL.Port() == "80") {
			site.serve(w, r)
			return
		}
		if named(r.URL.Host) {
			refuse(w, errLocal)
			return
		}
		proxy.forward.ServeHTTP(w, r)
	}
}

// named says whether an address names this computer, or a site that closed:
// nothing to ask a name server about.
func named(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == "localhost" || strings.HasSuffix(host, ".localhost")
}

// refuse says why an address did not open. It answers the same for every
// local address, before any connection: a page cannot tell which exist.
func refuse(w http.ResponseWriter, err error) {
	if errors.Is(err, errLocal) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `<!doctype html><title>Not opened</title><body style="font:15px system-ui;margin:3em;color:#666">The preview does not open addresses of this computer or its network. Use the side panel's Browser for those.`)
		return
	}
	http.Error(w, "This address did not answer", http.StatusBadGateway)
}

// tunnel is an https or WebSocket connection.
func (proxy *Proxy) tunnel(w http.ResponseWriter, r *http.Request) {
	out, err := proxy.dialer.DialContext(r.Context(), "tcp", r.Host)
	if err != nil {
		refuse(w, err)
		return
	}
	defer out.Close()
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "Not supported", http.StatusInternalServerError)
		return
	}
	in, buffered, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer in.Close()
	stop := context.AfterFunc(proxy.ctx, func() { in.Close(); out.Close() })
	defer stop()
	if _, err := io.WriteString(in, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { io.Copy(out, buffered); done <- struct{}{} }()
	go func() { io.Copy(in, out); done <- struct{}{} }()
	<-done
}

// reserved are the ranges IsGlobalUnicast and IsPrivate leave out: shared
// addresses (Tailscale's too), tests, and IPv6 forms of IPv4 addresses.
var reserved = func() (out []netip.Prefix) {
	for _, prefix := range strings.Fields("0.0.0.0/8 100.64.0.0/10 192.0.0.0/24 192.0.2.0/24 198.18.0.0/15 198.51.100.0/24 203.0.113.0/24 240.0.0.0/4 ::/96 64:ff9b::/96 64:ff9b:1::/48 100::/64 2001::/23 2001:db8::/32 2002::/16 fec0::/10") {
		out = append(out, netip.MustParsePrefix(prefix))
	}
	return out
}()

// public says whether an address is out on the internet: neither this
// computer's nor its network's.
func public(addr netip.Addr) bool {
	addr = addr.Unmap().WithZone("")
	if !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return false
	}
	for _, prefix := range reserved {
		if prefix.Contains(addr) {
			return false
		}
	}
	// A computer or a network can have public addresses too, IPv6 mostly.
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, address := range addresses {
		own, err := netip.ParsePrefix(address.String())
		if err != nil {
			continue
		}
		if own.Addr().Unmap() == addr {
			return false
		}
		wide := 8
		if own.Addr().Is6() {
			wide = 32
		}
		if own.Bits() >= wide && own.Masked().Contains(addr) {
			return false
		}
	}
	return true
}

func newHost() string {
	var name [20]byte
	rand.Read(name[:])
	return "preview-" + hex.EncodeToString(name[:]) + ".localhost"
}
