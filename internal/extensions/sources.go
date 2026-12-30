// SPDX-License-Identifier: MPL-2.0

package extensions

// Where a marketplace says its plugins are: every source type of Claude
// Code's marketplace.json, also used by Codex and Cursor. Files are only
// downloaded and unpacked here: no install script runs. A "command" source
// is a program to run, so it is left to the installer agent.

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"1loop/internal/core"
	"1loop/internal/platform"
)

// pluginSource is an entry's source, once it is not a path of the
// marketplace itself.
type pluginSource struct {
	Source   string `json:"source"`
	Repo     string `json:"repo"`
	URL      string `json:"url"`
	Path     string `json:"path"`
	Ref      string `json:"ref"`
	SHA      string `json:"sha"`
	Package  string `json:"package"`
	Version  string `json:"version"`
	Registry string `json:"registry"`
	SHA256   string `json:"sha256"`
}

const (
	maxSources = 24      // downloaded for one marketplace
	maxFetched = 1 << 30 // bytes unpacked for one marketplace
)

var (
	npmRegistry = "https://registry.npmjs.org"
	// checkAddress refuses what a marketplace must not make 1loop reach
	// (tests serve from this computer).
	checkAddress = publicAddress
	// sourceHTTP has no timeout of its own: a big package takes as long as
	// the installation may (its context).
	sourceHTTP = &http.Client{Transport: patientTransport(), CheckRedirect: func(request *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		return checkAddress(request.Context(), request.URL)
	}}
	gitRef  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/+-]*$`)
	gitSHA  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	npmName = regexp.MustCompile(`^(@[A-Za-z0-9._~-]+/)?[A-Za-z0-9._~-]+$`)
	npmTag  = regexp.MustCompile(`^(v?\d+\.\d+\.\d+([-+][0-9A-Za-z.+-]+)?|[A-Za-z][A-Za-z0-9._-]*)$`)
)

// patientTransport waits longer than Go's 10 s for a slow connection to
// open: a marketplace may have several downloads going.
func patientTransport() http.RoundTripper {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSHandshakeTimeout = 40 * time.Second
	return transport
}

// publicAddress refuses an address that is not https, or that is this
// computer or its link (a cloud's metadata service).
func publicAddress(ctx context.Context, address *url.URL) error {
	if address.Scheme != "https" || address.Hostname() == "" {
		return fmt.Errorf("%s is not an https:// address", address.Redacted())
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	found, err := net.DefaultResolver.LookupIPAddr(ctx, address.Hostname())
	if err != nil {
		return nil // only a proxy may know it; else the request says why it fails
	}
	for _, one := range found {
		if one.IP.IsLoopback() || one.IP.IsLinkLocalUnicast() || one.IP.IsUnspecified() || one.IP.IsMulticast() {
			return fmt.Errorf("%s is not a public address", address.Hostname())
		}
	}
	return nil
}

// githubName is the owner/name of a GitHub repository written as such or as
// its address, "" for anything else.
func githubName(address string) string {
	name := address
	for _, prefix := range []string{"https://github.com/", "http://github.com/", "https://www.github.com/", "ssh://git@github.com/", "git@github.com:"} {
		if rest, found := strings.CutPrefix(address, prefix); found {
			name = rest
			break
		}
	}
	name = strings.TrimSuffix(strings.TrimSuffix(name, "/"), ".git")
	if strings.Contains(name, ":") || !validRepo(name) {
		return ""
	}
	return name
}

// fetched is a downloaded source, shared by the entries that name it.
type fetched struct {
	dir  string
	err  error
	uses int
}

// key tells two sources of the same files (several plugins of a monorepo).
func (source pluginSource) key() string {
	source.Path = ""
	if name := githubName(source.Repo + source.URL); name != "" && source.Source != "archive" {
		source.Source, source.Repo, source.URL = "github", name, ""
	}
	data, _ := json.Marshal(source)
	return string(data)
}

// fetchSources downloads the sources, four at a time, each in a folder
// under base.
func fetchSources(ctx context.Context, sources []pluginSource, base string) map[string]*fetched {
	results := map[string]*fetched{}
	var left atomic.Int64
	left.Store(maxFetched)
	var group sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, source := range sources {
		key := source.key()
		if known := results[key]; known != nil {
			known.uses++
			continue
		}
		result := &fetched{dir: filepath.Join(base, fmt.Sprint(len(results))), uses: 1}
		results[key] = result
		if len(results) > maxSources {
			result.err = errTooMany
			continue
		}
		group.Add(1)
		go func() {
			defer group.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			limit := min(left.Load(), maxDownload)
			if limit <= 0 {
				result.err = errTooMany
				return
			}
			var size int64
			size, result.err = source.fetch(ctx, result.dir, limit)
			left.Add(-size)
		}()
	}
	group.Wait()
	return results
}

var errTooMany = errors.New("left out: this marketplace names too many plugins kept elsewhere; install it from its own repository")

// fetch puts the source's files in dir, at most limit bytes of them.
func (source pluginSource) fetch(ctx context.Context, dir string, limit int64) (int64, error) {
	ref := source.Ref
	if source.SHA != "" {
		if !gitSHA.MatchString(source.SHA) {
			return 0, fmt.Errorf("%q is not a commit", source.SHA)
		}
		ref = source.SHA
	}
	if ref != "" && (!gitRef.MatchString(ref) || strings.Contains(ref, "..")) {
		return 0, fmt.Errorf("%q is not a branch or a tag", ref)
	}
	switch source.Source {
	case "github", "url", "git-subdir", "git":
		if name := githubName(source.Repo + source.URL); name != "" {
			return downloadRef(ctx, name, ref, dir, limit)
		}
		if source.Source == "github" {
			return 0, fmt.Errorf("%q is not a GitHub repository", source.Repo)
		}
		return cloneRepo(ctx, source, dir, limit)
	case "npm":
		return fetchPackage(ctx, source, dir, limit)
	case "archive":
		return fetchArchive(ctx, source, dir, limit)
	case "command":
		return 0, errors.New("a program of this computer makes it, which 1loop does not run by itself")
	}
	return 0, fmt.Errorf("its source %q is not one 1loop knows", source.Source)
}

// cloneRepo gets a repository that is not on GitHub, with the git and the
// accounts of this computer. No hook, submodule or link comes with it.
func cloneRepo(ctx context.Context, source pluginSource, dir string, limit int64) (int64, error) {
	address, err := url.Parse(source.URL)
	if err != nil {
		return 0, fmt.Errorf("%q is not a repository's address", source.URL)
	}
	if err := checkAddress(ctx, address); err != nil {
		return 0, err
	}
	if _, err := exec.LookPath("git"); err != nil {
		return 0, errors.New("git is not installed, and its repository is not on GitHub")
	}
	git := func(args ...string) error {
		command := exec.CommandContext(ctx, "git", append([]string{"-c", "core.symlinks=false", "-c", "core.hooksPath=" + os.DevNull, "-c", "core.longpaths=true"}, args...)...)
		command.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_LFS_SKIP_SMUDGE=1", "GIT_ALLOW_PROTOCOL=https", "LC_ALL=C")
		platform.PrepareProcess(command)
		if out, err := command.CombinedOutput(); err != nil {
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			return fmt.Errorf("%s: %s", address.Redacted(), lines[len(lines)-1])
		}
		return nil
	}
	clone := []string{"clone", "--quiet", "--depth", "1", "--no-tags"}
	if source.Ref != "" && source.SHA == "" {
		clone = append(clone, "--branch", source.Ref)
	}
	if err := git(append(clone, "--", source.URL, dir)...); err != nil {
		return 0, err
	}
	if source.SHA != "" {
		if err := git("-C", dir, "fetch", "--quiet", "--depth", "1", "origin", source.SHA); err != nil {
			return 0, err
		}
		if err := git("-C", dir, "checkout", "--quiet", "--detach", source.SHA); err != nil {
			return 0, err
		}
	}
	if err := os.RemoveAll(filepath.Join(dir, ".git")); err != nil {
		return 0, err
	}
	size := treeSize(dir)
	if size > limit {
		return size, fmt.Errorf("%s is too big", address.Redacted())
	}
	return size, nil
}

func treeSize(dir string) (size int64) {
	filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			if info, err := entry.Info(); err == nil {
				size += info.Size()
			}
		}
		return nil
	})
	return size
}

// fetchPackage unpacks an npm package as its registry serves it, checked
// against the registry's hash.
func fetchPackage(ctx context.Context, source pluginSource, dir string, limit int64) (int64, error) {
	name, version := source.Package, source.Version
	if strings.HasPrefix(name, "https://") { // a link to the package itself
		return unpackPackage(ctx, name, "", "", dir, limit)
	}
	if at := strings.LastIndex(name, "@"); at > 0 {
		name, version = name[:at], name[at+1:]
	}
	if !npmName.MatchString(name) || strings.Contains(name, "..") {
		return 0, fmt.Errorf("%q is not an npm package", source.Package)
	}
	registry := npmRegistry
	if source.Registry != "" {
		registry = strings.TrimSuffix(source.Registry, "/")
	}
	type release struct {
		Version string `json:"version"`
		Dist    struct {
			Tarball   string `json:"tarball"`
			Integrity string `json:"integrity"`
			Shasum    string `json:"shasum"`
		} `json:"dist"`
	}
	var found release
	page := registry + "/" + strings.Replace(name, "/", "%2F", 1)
	version = strings.TrimSpace(version)
	switch version {
	case "", "*", "x":
		version = "latest"
	}
	if npmTag.MatchString(version) {
		if err := registryJSON(ctx, page+"/"+url.PathEscape(strings.TrimPrefix(version, "v")), name, &found); err != nil {
			return 0, err
		}
	} else {
		var all struct {
			Versions map[string]release `json:"versions"`
		}
		if err := registryJSON(ctx, page, name, &all); err != nil {
			return 0, err
		}
		versions := make([]string, 0, len(all.Versions))
		for one := range all.Versions {
			versions = append(versions, one)
		}
		best, err := newestIn(version, versions)
		if err != nil {
			return 0, fmt.Errorf("npm package %s: %w", name, err)
		}
		found = all.Versions[best]
	}
	if found.Dist.Tarball == "" {
		return 0, fmt.Errorf("npm package %s has no version %s", name, version)
	}
	return unpackPackage(ctx, found.Dist.Tarball, found.Dist.Integrity, found.Dist.Shasum, dir, limit)
}

func registryJSON(ctx context.Context, address, name string, out any) error {
	response, err := sourceRequest(ctx, address, "application/vnd.npm.install-v1+json, application/json")
	if err != nil {
		return fmt.Errorf("npm package %s: %w", name, err)
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return fmt.Errorf("npm has no such package or version: %s", name)
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("npm's registry answered %d for %s", response.StatusCode, name)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<20)).Decode(out); err != nil {
		return fmt.Errorf("npm package %s: %w", name, err)
	}
	return nil
}

func unpackPackage(ctx context.Context, address, integrity, shasum, dir string, limit int64) (int64, error) {
	file, sums, err := downloadFile(ctx, address, dir+".download", limit)
	if err != nil {
		return 0, err
	}
	defer os.Remove(file)
	want, got := "", ""
	for _, one := range strings.Fields(integrity) {
		if hash, found := strings.CutPrefix(one, "sha512-"); found {
			want, got = strings.SplitN(hash, "?", 2)[0], base64.StdEncoding.EncodeToString(sums.sha512)
		}
	}
	if want == "" && shasum != "" {
		want, got = strings.ToLower(shasum), hex.EncodeToString(sums.sha1)
	}
	if want != got {
		return 0, errors.New("the npm package is not the one its registry describes (its hash differs)")
	}
	reader, err := os.Open(file)
	if err != nil {
		return 0, err
	}
	defer reader.Close()
	return stagedFiles(1, limit).Tar(reader, dir)
}

func fetchArchive(ctx context.Context, source pluginSource, dir string, limit int64) (int64, error) {
	file, sums, err := downloadFile(ctx, source.URL, dir+".download", limit)
	if err != nil {
		return 0, err
	}
	defer os.Remove(file)
	if source.SHA256 != "" && !strings.EqualFold(source.SHA256, hex.EncodeToString(sums.sha256)) {
		return 0, errors.New("the archive is not the one the marketplace describes (its hash differs)")
	}
	return stagedFiles(0, limit).Zip(file, dir)
}

// topFolder is dir, or its only folder: an archive may hold the plugin one
// level down.
func topFolder(dir string) string {
	entries, _ := os.ReadDir(dir)
	only := ""
	for _, entry := range entries {
		if entry.Name() == "__MACOSX" || entry.Name() == ".DS_Store" {
			continue
		}
		if only != "" || !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			return dir
		}
		switch entry.Name() {
		case "skills", "commands", "agents", "hooks":
			return dir
		}
		only = entry.Name()
	}
	return filepath.Join(dir, only)
}

type fileSums struct{ sha1, sha256, sha512 []byte }

// downloadFile saves an address of a marketplace in path.
func downloadFile(ctx context.Context, address, path string, limit int64) (string, fileSums, error) {
	response, err := sourceRequest(ctx, address, "")
	if err != nil {
		return "", fileSums{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fileSums{}, fmt.Errorf("%s answered %d", response.Request.URL.Host, response.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fileSums{}, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", fileSums{}, err
	}
	one, two, five := sha1.New(), sha256.New(), sha512.New()
	size, err := io.Copy(io.MultiWriter(file, one, two, five), io.LimitReader(response.Body, limit+1))
	if closed := file.Close(); err == nil {
		err = closed
	}
	if err == nil && size > limit {
		err = fmt.Errorf("%s is too big", response.Request.URL.Redacted())
	}
	if err != nil {
		os.Remove(path)
		return "", fileSums{}, err
	}
	return path, fileSums{one.Sum(nil), two.Sum(nil), five.Sum(nil)}, nil
}

func sourceRequest(ctx context.Context, address, accept string) (*http.Response, error) {
	parsed, err := url.Parse(address)
	if err != nil {
		return nil, fmt.Errorf("%q is not an address", address)
	}
	if err := checkAddress(ctx, parsed); err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "1loop")
	if accept != "" {
		request.Header.Set("Accept", accept)
	}
	response, err := sourceHTTP.Do(request)
	if err != nil {
		return nil, fmt.Errorf("%s cannot be reached: %w", parsed.Host, err)
	}
	return response, nil
}

// stagedFiles unpacks what is downloaded: files of the user alone, links
// and devices left out, nothing outside the folder (#524).
func stagedFiles(strip int, limit int64) core.Unpack {
	return core.Unpack{
		Strip: strip,
		Mode: func(perm os.FileMode) os.FileMode {
			if perm&0o111 != 0 {
				return 0o700
			}
			return 0o600
		},
		DirMode:  0o700,
		MaxTotal: limit,
	}
}
