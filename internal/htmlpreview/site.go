// SPDX-License-Identifier: MPL-2.0

package htmlpreview

import (
	"bytes"
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Limit is the largest file held in memory for a page: an HTML file, or one
// that comes from another machine.
const Limit = 64 << 20

// Entry is a file or a folder of the project.
type Entry struct {
	Path     string // from the project's root, with slashes
	Dir      bool
	Size     int64
	Modified time.Time
}

func (entry Entry) stamp() string {
	if entry.Dir {
		return "folder"
	}
	return fmt.Sprintf("%x-%x", entry.Size, entry.Modified.UnixNano())
}

// Content is an opened file.
type Content struct {
	io.ReadSeekCloser
	Path string // where it is once its links are followed, from the root; "" when not known
}

// Bytes is the content of a file already read.
func Bytes(data []byte, path string) Content {
	return Content{struct {
		io.ReadSeeker
		io.Closer
	}{bytes.NewReader(data), io.NopCloser(nil)}, path}
}

// Source is where the project's files are. It never leaves the project.
type Source struct {
	List     func(ctx context.Context, folder string) ([]Entry, error)
	Open     func(ctx context.Context, file string) (Content, error)
	FoldCase bool // Style.css and style.css are one file there
}

// Site is a page being previewed, with the files beside it.
type Site struct {
	proxy   *Proxy
	host    string
	source  Source
	page    string // the HTML file
	scope   string // the folder its files may come from; "" for the whole project
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	folders map[string]*folder // as listed since the page last loaded
	used    map[string]string  // the files the page asked for, with their stamp ("" when missing)
}

type folder struct {
	ready   chan struct{}
	entries map[string]Entry
	err     error
}

// Add serves page, an HTML file of source, until the site closes. Only the
// files of the folder scope are served, or that file ("" for the whole
// project).
func (proxy *Proxy) Add(source Source, page, scope string) *Site {
	site := &Site{proxy: proxy, host: newHost(), source: source, page: path.Clean(page), scope: scope, folders: map[string]*folder{}, used: map[string]string{}}
	site.ctx, site.cancel = context.WithCancel(proxy.ctx)
	proxy.mu.Lock()
	proxy.sites[site.host] = site
	proxy.mu.Unlock()
	return site
}

// Close ends the site: its name leads nowhere from now on.
func (site *Site) Close() {
	site.cancel()
	site.proxy.mu.Lock()
	delete(site.proxy.sites, site.host)
	site.proxy.mu.Unlock()
}

// URL is the page's address, in the previews' browser only.
func (site *Site) URL() string {
	return (&url.URL{Scheme: "http", Host: site.host, Path: "/" + site.page}).String()
}

// File is the project's file at an address of the site; false for another
// site's.
func (site *Site) File(address string) (string, bool) {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "http" || parsed.Host != site.host {
		return "", false
	}
	return strings.TrimPrefix(path.Clean("/"+parsed.Path), "/"), true
}

// Forget makes the next load read the files again.
func (site *Site) Forget() {
	site.mu.Lock()
	defer site.mu.Unlock()
	site.folders, site.used = map[string]*folder{}, map[string]string{}
}

// secrets are the kinds of files that hold keys: no page needs them.
var secrets = map[string]bool{".pem": true, ".key": true, ".p12": true, ".pfx": true, ".jks": true, ".keystore": true, ".kdbx": true, ".ppk": true}

// serves says whether the page may have a file: one of its scope, that is
// neither hidden (.env, .git, .ssh…) nor a key. A page that is itself in a
// hidden folder has the files beside it.
func (site *Site) serves(file string) bool {
	file = site.key(file)
	if scope := site.key(site.scope); scope != "" && file != scope && !within(scope, file) {
		return false
	}
	rest := file
	if home := site.key(path.Dir(site.page)); home != "." && within(home, file) {
		rest = strings.TrimPrefix(file, home+"/")
	}
	for _, part := range strings.Split(rest, "/") {
		if strings.HasPrefix(part, ".") && part != ".well-known" {
			return false
		}
	}
	return !secrets[strings.ToLower(path.Ext(file))]
}

func within(folder, file string) bool { return strings.HasPrefix(file, folder+"/") }

// listing is a folder's entries by path, read once until Forget. Another
// request for the same folder waits for the first one.
func (site *Site) listing(ctx context.Context, dir string) (map[string]Entry, error) {
	site.mu.Lock()
	known := site.folders[dir]
	if known == nil {
		known = &folder{ready: make(chan struct{})}
		site.folders[dir] = known
		go func() {
			known.entries, known.err = site.list(site.ctx, dir)
			if known.err != nil {
				site.mu.Lock()
				if site.folders[dir] == known {
					delete(site.folders, dir)
				}
				site.mu.Unlock()
			}
			close(known.ready)
		}()
	}
	site.mu.Unlock()
	select {
	case <-known.ready:
		return known.entries, known.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (site *Site) list(ctx context.Context, dir string) (map[string]Entry, error) {
	list, err := site.source.List(ctx, dir)
	if err != nil {
		return nil, err
	}
	entries := make(map[string]Entry, len(list))
	for _, entry := range list {
		entries[site.key(entry.Path)] = entry
	}
	return entries, nil
}

func (site *Site) key(file string) string {
	if site.source.FoldCase {
		return strings.ToLower(file)
	}
	return file
}

func parent(file string) string {
	if dir := path.Dir(file); dir != "." {
		return dir
	}
	return ""
}

// find is a file of the project the page may have, and notes that the page
// uses it, there or not: it reloads once it changes or appears.
func (site *Site) find(ctx context.Context, file string) (Entry, bool) {
	if file == "" {
		return Entry{Dir: true}, true
	}
	if !site.serves(file) {
		return Entry{}, false
	}
	entries, _ := site.listing(ctx, parent(file))
	entry, found := entries[site.key(file)]
	stamp := ""
	if found {
		stamp = entry.stamp()
		found = site.serves(entry.Path)
	}
	if !entry.Dir {
		site.mu.Lock()
		site.used[file] = stamp
		site.mu.Unlock()
	}
	return entry, found
}

// locate is the file at a path of the site. A path from the root (/app.js)
// is looked for in the project's root, then from the page's own folder: that
// folder is the root once the page is published.
func (site *Site) locate(ctx context.Context, asked string) (Entry, bool) {
	name := strings.TrimPrefix(path.Clean("/"+asked), "/")
	names := []string{name}
	if home := path.Dir(site.page); home != "." && !within(site.key(home), site.key(name)) {
		names = append(names, path.Join(home, name))
	}
	for _, name := range names {
		entry, found := site.find(ctx, name)
		if found && entry.Dir {
			entry, found = site.find(ctx, path.Join(name, "index.html"))
		}
		if found && !entry.Dir {
			return entry, true
		}
	}
	return Entry{}, false
}

func (site *Site) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "A preview has no server to send this to", http.StatusMethodNotAllowed)
		return
	}
	missing := func() {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, `<!doctype html><title>Not found</title><body style="font:15px system-ui;margin:3em;color:#666">%s is not among the files this preview can show.`, html.EscapeString(strings.TrimPrefix(r.URL.Path, "/")))
	}
	entry, found := site.locate(r.Context(), r.URL.Path)
	if !found {
		missing()
		return
	}
	// A folder's index.html shows at an address its relative links work from.
	if at := "/" + entry.Path; path.Base(at) == "index.html" && path.Base(r.URL.Path) != "index.html" && !strings.HasSuffix(r.URL.Path, "/") {
		http.Redirect(w, r, (&url.URL{Path: at, RawQuery: r.URL.RawQuery}).String(), http.StatusFound)
		return
	}
	tag := `"` + entry.stamp() + `"`
	w.Header().Set("Cache-Control", "no-cache") // asked again each time, sent again when it changed
	w.Header().Set("ETag", tag)
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	content, err := site.source.Open(r.Context(), entry.Path)
	if err == nil && content.Path != "" && !site.serves(content.Path) { // a link to a file it may not have
		content.Close()
		err = fmt.Errorf("not served")
	}
	if err != nil {
		w.Header().Del("ETag")
		missing()
		return
	}
	defer content.Close()
	kind := kinds[strings.ToLower(path.Ext(entry.Path))]
	if kind == "text/html" {
		data, err := io.ReadAll(io.LimitReader(content, Limit))
		if err != nil {
			http.Error(w, "This file cannot be read", http.StatusInternalServerError)
			return
		}
		if utf8.Valid(data) { // else the page says how it is written
			kind += "; charset=utf-8"
		}
		content.ReadSeekCloser = Bytes(data, "").ReadSeekCloser
	}
	if kind != "" {
		w.Header().Set("Content-Type", kind)
	}
	http.ServeContent(w, r, "", time.Time{}, content)
}

// kinds are the types of a page's files. Not the system's: Windows takes
// them from the registry, where .js may be anything.
var kinds = map[string]string{
	".html": "text/html", ".htm": "text/html", ".xhtml": "application/xhtml+xml",
	".css": "text/css; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8",
	".json": "application/json", ".map": "application/json", ".webmanifest": "application/manifest+json", ".wasm": "application/wasm",
	".xml": "application/xml", ".txt": "text/plain; charset=utf-8", ".md": "text/plain; charset=utf-8", ".csv": "text/csv; charset=utf-8", ".vtt": "text/vtt; charset=utf-8",
	".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".avif": "image/avif", ".ico": "image/x-icon", ".bmp": "image/bmp",
	".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".otf": "font/otf",
	".mp3": "audio/mpeg", ".wav": "audio/wav", ".ogg": "audio/ogg", ".m4a": "audio/mp4", ".mp4": "video/mp4", ".webm": "video/webm", ".pdf": "application/pdf",
}

// Watch calls changed, until ctx ends, once a file the page uses changed,
// appeared or went, and stopped changing: a page is not loaded while its
// files are being written.
func (site *Site) Watch(ctx context.Context, every time.Duration, changed func()) {
	var last map[string]string
	wait := every
	for {
		select {
		case <-ctx.Done():
			return
		case <-site.ctx.Done():
			return
		case <-time.After(wait):
		}
		started := time.Now()
		now, differs := site.compare(ctx)
		wait = max(every, 10*time.Since(started)) // a folder slow to list is listed less often
		switch {
		case ctx.Err() != nil:
			return
		case !differs:
			last = nil
		case same(last, now):
			last = nil
			site.Forget()
			changed()
		default:
			last = now
			wait = min(wait, 300*time.Millisecond)
		}
	}
}

// compare lists again the folders of the files in use: their stamps now,
// and whether one is not what the page got. A folder that cannot be read
// says nothing: the machine may be away.
func (site *Site) compare(ctx context.Context) (map[string]string, bool) {
	site.mu.Lock()
	used := make(map[string]string, len(site.used))
	for file, stamp := range site.used {
		used[file] = stamp
	}
	site.mu.Unlock()
	folders := map[string]map[string]Entry{}
	now, differs := map[string]string{}, false
	for file, before := range used {
		dir := parent(file)
		entries, listed := folders[dir]
		if !listed {
			entries, _ = site.list(ctx, dir)
			folders[dir] = entries
		}
		if entries == nil {
			continue
		}
		stamp := ""
		if entry, found := entries[site.key(file)]; found {
			stamp = entry.stamp()
		}
		now[file] = stamp
		differs = differs || stamp != before
	}
	return now, differs
}

func same(a, b map[string]string) bool {
	if a == nil || len(a) != len(b) {
		return false
	}
	for file, stamp := range a {
		if b[file] != stamp {
			return false
		}
	}
	return true
}
