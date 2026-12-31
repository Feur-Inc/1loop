// SPDX-License-Identifier: MPL-2.0

package htmlpreview

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// project is a source on a folder of this computer.
func project(root string) Source {
	return Source{
		List: func(_ context.Context, folder string) ([]Entry, error) {
			files, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(folder)))
			if err != nil {
				return nil, err
			}
			var out []Entry
			for _, file := range files {
				info, err := os.Stat(filepath.Join(root, filepath.FromSlash(folder), file.Name()))
				if err != nil {
					continue
				}
				out = append(out, Entry{Path: path.Join(folder, file.Name()), Dir: info.IsDir(), Size: info.Size(), Modified: info.ModTime()})
			}
			return out, nil
		},
		Open: func(_ context.Context, file string) (Content, error) {
			full, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(file)))
			if err != nil {
				return Content{}, err
			}
			relative, err := filepath.Rel(root, full)
			if err != nil {
				return Content{}, err
			}
			opened, err := os.Open(full)
			return Content{opened, filepath.ToSlash(relative)}, err
		},
	}
}

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func folderOf(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func started(t *testing.T) (*Proxy, *http.Client) {
	t.Helper()
	proxy, err := Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	address, _ := url.Parse(proxy.Address())
	client := &http.Client{
		Transport:     &http.Transport{Proxy: http.ProxyURL(address), DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       10 * time.Second,
	}
	return proxy, client
}

func get(t *testing.T, client *http.Client, address string) (int, string, http.Header) {
	t.Helper()
	response, err := client.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(body), response.Header
}

func TestSiteServesTheProjectOnly(t *testing.T) {
	outside := folderOf(t)
	write(t, outside, map[string]string{"private.txt": "SECRET"})
	root := folderOf(t)
	write(t, root, map[string]string{
		"site/index.html":      "<p>é",
		"site/css/app.css":     "body{}",
		"site/app.js":          "1",
		"site/docs/index.html": "docs",
		"shared/logo.svg":      "<svg/>",
		".env":                 "SECRET",
		".git/config":          "SECRET",
		"site/.env":            "SECRET",
		"site/server.key":      "SECRET",
	})
	for link, to := range map[string]string{"site/env.txt": filepath.Join(root, ".env")} {
		if err := os.Symlink(to, filepath.Join(root, filepath.FromSlash(link))); err != nil {
			t.Skip("no links here")
		}
	}
	proxy, client := started(t)
	site := proxy.Add(project(root), "site/index.html", "")
	base := strings.TrimSuffix(site.URL(), "/site/index.html")

	for address, want := range map[string]string{
		"/site/index.html":      "text/html; charset=utf-8",
		"/site/css/app.css":     "text/css; charset=utf-8",
		"/site/app.js":          "text/javascript; charset=utf-8",
		"/shared/logo.svg":      "image/svg+xml",
		"/app.js":               "text/javascript; charset=utf-8", // from the page's folder: the root once published
		"/site/docs/":           "text/html; charset=utf-8",
		"/site/../site/app.js":  "text/javascript; charset=utf-8",
		"/site/%61pp.js?v=1234": "text/javascript; charset=utf-8",
	} {
		code, body, header := get(t, client, base+address)
		if code != 200 || header.Get("Content-Type") != want {
			t.Errorf("%s: %d %s %q", address, code, header.Get("Content-Type"), body)
		}
		if header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: another site may read it", address)
		}
	}
	if code, _, header := get(t, client, base+"/site/docs"); code != 302 || header.Get("Location") != "/site/docs/index.html" {
		t.Errorf("folder: %d %s", code, header.Get("Location"))
	}
	for _, address := range []string{
		"/.env", "/.git/config", "/site/.env", "/site/server.key", "/site/env.txt", "/%2eenv", "/site/..%2f.env",
		"/../private.txt", "/..%2f..%2f" + filepath.Base(outside) + "/private.txt", "/%2e%2e/%2e%2e/etc/passwd", "/etc/passwd", "//etc/passwd",
	} {
		if code, body, _ := get(t, client, base+address); code != 404 || strings.Contains(body, "SECRET") {
			t.Errorf("%s: %d %q", address, code, body)
		}
	}
	if response, err := client.Post(site.URL(), "text/plain", strings.NewReader("x")); err != nil || response.StatusCode != 405 {
		t.Errorf("post: %v %v", response, err)
	}

	// Not a web server: another page of this computer's browser gets nothing.
	if code, _, _ := get(t, http.DefaultClient, proxy.Address()+"/site/index.html"); code != 400 {
		t.Errorf("asked directly: %d", code)
	}
	site.Close()
	if code, _, _ := get(t, client, site.URL()); code != 403 {
		t.Errorf("a closed site answers %d", code)
	}
}

func TestSiteScope(t *testing.T) {
	root := folderOf(t)
	write(t, root, map[string]string{"page/index.html": "x", "page/a.css": "x", "notes.txt": "x", "alone.html": "x"})
	proxy, client := started(t)
	for _, test := range []struct {
		page, scope, address string
		want                 int
	}{
		{"page/index.html", "page", "page/a.css", 200},
		{"page/index.html", "page", "notes.txt", 404},
		{"alone.html", "alone.html", "alone.html", 200},
		{"alone.html", "alone.html", "notes.txt", 404},
	} {
		site := proxy.Add(project(root), test.page, test.scope)
		if code, _, _ := get(t, client, strings.TrimSuffix(site.URL(), test.page)+test.address); code != test.want {
			t.Errorf("%s in %s: %d", test.address, test.scope, code)
		}
	}
}

// A page in a hidden folder has what is beside it, and no other hidden file.
// Where Style.css and style.css are one file, a page asks for its files in
// any case, those of its scope and of its hidden folder too.
func TestSiteFoldsCase(t *testing.T) {
	proxy, client := started(t)
	root := folderOf(t)
	write(t, root, map[string]string{"Shop/index.html": "page", "Shop/Style.css": "style", ".Out/index.html": "page", ".Out/App.js": "script", "Private/a.txt": "private"})
	source := project(root)
	source.List = func(list func(context.Context, string) ([]Entry, error)) func(context.Context, string) ([]Entry, error) {
		return func(ctx context.Context, folder string) ([]Entry, error) {
			for _, name := range []string{"Shop", ".Out", "Private"} {
				if strings.EqualFold(folder, name) { // as the system finds it
					folder = name
				}
			}
			return list(ctx, folder)
		}
	}(source.List)
	source.FoldCase = true
	scoped, hidden := proxy.Add(source, "Shop/index.html", "Shop"), proxy.Add(source, ".Out/index.html", "")
	for _, c := range []struct {
		site *Site
		file string
		want int
	}{{scoped, "/shop/style.css", 200}, {scoped, "/private/a.txt", 404}, {hidden, "/.out/app.js", 200}, {hidden, "/.git/config", 404}} {
		if status, _, _ := get(t, client, "http://"+c.site.host+c.file); status != c.want {
			t.Errorf("%s: %d, want %d", c.file, status, c.want)
		}
	}
}

func TestSiteInHiddenFolder(t *testing.T) {
	root := folderOf(t)
	write(t, root, map[string]string{".out/index.html": "x", ".out/a.css": "x", ".out/.env": "x", ".env": "x"})
	proxy, client := started(t)
	base := strings.TrimSuffix(proxy.Add(project(root), ".out/index.html", "").URL(), ".out/index.html")
	for address, want := range map[string]int{".out/a.css": 200, ".out/.env": 404, ".env": 404} {
		if code, _, _ := get(t, client, base+address); code != want {
			t.Errorf("%s: %d", address, code)
		}
	}
}

func TestSiteSendsOnlyWhatChanged(t *testing.T) {
	root := folderOf(t)
	write(t, root, map[string]string{"index.html": "one"})
	proxy, client := started(t)
	site := proxy.Add(project(root), "index.html", "")
	_, _, header := get(t, client, site.URL())
	request, _ := http.NewRequest("GET", site.URL(), nil)
	request.Header.Set("If-None-Match", header.Get("ETag"))
	if response, err := client.Do(request); err != nil || response.StatusCode != 304 {
		t.Fatalf("the same file: %v %v", response, err)
	}
	write(t, root, map[string]string{"index.html": "another"})
	site.Forget()
	if response, err := client.Do(request); err != nil || response.StatusCode != 200 {
		t.Fatalf("another file: %v %v", response, err)
	}
}

// Nothing reaches this computer, by any name for it, and no connection is
// even tried.
func TestProxyRefusesThisComputer(t *testing.T) {
	var asked atomic.Int32
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		io.WriteString(w, "SECRET")
	}))
	defer private.Close()
	proxy, client := started(t)
	port := private.Listener.Addr().(*net.TCPAddr).Port
	for _, host := range []string{"127.0.0.1", "localhost", "anything.localhost", "0.0.0.0", "[::1]", "[::ffff:127.0.0.1]", "127.1.2.3", "2130706433", "0x7f000001"} {
		address := fmt.Sprintf("%s:%d", host, port)
		if response, err := client.Get("http://" + address); err == nil {
			body, _ := io.ReadAll(response.Body)
			response.Body.Close()
			if response.StatusCode < 400 || strings.Contains(string(body), "SECRET") {
				t.Errorf("%s answers %d %q", host, response.StatusCode, body)
			}
		}
		conn, err := net.Dial("tcp", strings.TrimPrefix(proxy.Address(), "http://"))
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", address, address)
		if line, _ := bufio.NewReader(conn).ReadString('\n'); !strings.Contains(line, " 403 ") && !strings.Contains(line, " 502 ") {
			t.Errorf("a tunnel to %s: %q", host, line)
		}
		conn.Close()
	}
	if asked.Load() != 0 {
		t.Errorf("this computer was asked %d times", asked.Load())
	}
}

func TestPublic(t *testing.T) {
	for address, want := range map[string]bool{
		"1.1.1.1": true, "142.250.74.238": true, "2606:4700:4700::1111": true,
		"127.0.0.1": false, "10.0.0.1": false, "172.16.4.4": false, "192.168.1.1": false, "169.254.169.254": false,
		"100.100.100.100": false, "0.0.0.0": false, "255.255.255.255": false, "224.0.0.251": false,
		"::1": false, "::": false, "fe80::1": false, "fd00::1": false, "::ffff:192.168.1.1": false, "64:ff9b::7f00:1": false, "2002:7f00:1::": false,
	} {
		if got := public(netip.MustParseAddr(address)); got != want {
			t.Errorf("%s: %v", address, got)
		}
	}
	addresses, _ := net.InterfaceAddrs()
	for _, address := range addresses {
		if own, err := netip.ParsePrefix(address.String()); err == nil && public(own.Addr()) {
			t.Errorf("%s is this computer", own.Addr())
		}
	}
}

// A page reloads once its files are written, for a file it had, one it
// missed and one that goes, not for a file it does not use.
func TestWatch(t *testing.T) {
	root := folderOf(t)
	write(t, root, map[string]string{"index.html": "one", "other.txt": "one"})
	proxy, client := started(t)
	site := proxy.Add(project(root), "index.html", "")
	base := strings.TrimSuffix(site.URL(), "index.html")
	load := func() {
		get(t, client, site.URL())
		get(t, client, base+"css/late.css")
	}
	changed := make(chan bool, 10)
	load()
	go site.Watch(t.Context(), 20*time.Millisecond, func() { load(); changed <- true })
	expect := func(what string, want bool) {
		t.Helper()
		select {
		case <-changed:
			if !want {
				t.Errorf("%s: reloaded", what)
			}
		case <-time.After(map[bool]time.Duration{true: 5 * time.Second, false: 200 * time.Millisecond}[want]):
			if want {
				t.Errorf("%s: not reloaded", what)
			}
		}
	}
	expect("nothing", false)
	write(t, root, map[string]string{"other.txt": "another"})
	expect("a file it does not use", false)
	write(t, root, map[string]string{"index.html": "another"})
	expect("the page", true)
	expect("nothing more", false)
	write(t, root, map[string]string{"css/late.css": "x"})
	expect("a file it missed", true)
	if err := os.Remove(filepath.Join(root, "css", "late.css")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	expect("a file that goes", true)
}
