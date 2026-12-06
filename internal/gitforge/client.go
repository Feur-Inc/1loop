// SPDX-License-Identifier: MPL-2.0

package gitforge

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Repo is a normalized repository summary across all supported Git servers.
type Repo struct {
	FullName      string `json:"full_name"`
	Description   string `json:"description,omitempty"`
	Private       bool   `json:"private"`
	DefaultBranch string `json:"default_branch,omitempty"`
	CloneURL      string `json:"clone_url,omitempty"`
	WebURL        string `json:"web_url,omitempty"`
}

// Issue is a normalized issue summary.
type Issue struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	State  string `json:"state"`
	Author string `json:"author,omitempty"`
	URL    string `json:"url,omitempty"`
	Body   string `json:"body,omitempty"`
}

// Pull is a normalized pull/merge request summary.
type Pull struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	State  string `json:"state"`
	Author string `json:"author,omitempty"`
	Head   string `json:"head,omitempty"`
	Base   string `json:"base,omitempty"`
	URL    string `json:"url,omitempty"`
}

func httpClientFor(srv Server) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if srv.InsecureTLS {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	return &http.Client{Timeout: 25 * time.Second, Transport: tr}
}

func (s Server) apiBase() string {
	base := strings.TrimRight(s.URL, "/")
	switch s.Kind {
	case KindGitea:
		if strings.HasSuffix(base, "/api/v1") {
			return base
		}
		return base + "/api/v1"
	case KindGitLab:
		if strings.HasSuffix(base, "/api/v4") {
			return base
		}
		return base + "/api/v4"
	case KindGitHub:
		if strings.EqualFold(base, "https://github.com") || strings.EqualFold(base, "http://github.com") {
			return "https://api.github.com"
		}
		if strings.HasSuffix(base, "/api/v3") || strings.Contains(base, "api.github.com") {
			return base
		}
		return base + "/api/v3"
	default:
		return base
	}
}

func (s Server) applyAuth(req *http.Request) {
	switch s.Auth {
	case AuthToken:
		if s.Token == "" {
			return
		}
		switch s.Kind {
		case KindGitea:
			req.Header.Set("Authorization", "token "+s.Token)
		case KindGitLab:
			req.Header.Set("PRIVATE-TOKEN", s.Token)
		case KindGitHub:
			req.Header.Set("Authorization", "Bearer "+s.Token)
		default:
			req.Header.Set("Authorization", "Bearer "+s.Token)
		}
	case AuthBasic:
		if s.Username != "" || s.Token != "" {
			req.SetBasicAuth(s.Username, s.Token)
		}
	}
}

func (s Server) doJSON(ctx context.Context, method, path string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.apiBase()+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	s.applyAuth(req)
	resp, err := httpClientFor(s).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 240 {
			msg = msg[:240] + "…"
		}
		return fmt.Errorf("%s %s failed (HTTP %d): %s", method, path, resp.StatusCode, msg)
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// Test verifies connectivity and credentials for a server.
func (s Server) Test(ctx context.Context) (string, error) {
	switch s.Kind {
	case KindGitea:
		if s.Auth == AuthNone {
			var v struct {
				Version string `json:"version"`
			}
			if err := s.doJSON(ctx, http.MethodGet, "/version", nil, &v); err != nil {
				return "", err
			}
			return "Connected to Gitea/Forgejo " + v.Version, nil
		}
		var u struct {
			Login    string `json:"login"`
			Username string `json:"username"`
		}
		if err := s.doJSON(ctx, http.MethodGet, "/user", nil, &u); err != nil {
			return "", err
		}
		who := u.Login
		if who == "" {
			who = u.Username
		}
		return "Connected as @" + who, nil

	case KindGitLab:
		if s.Auth == AuthNone {
			var v struct {
				Version string `json:"version"`
			}
			if err := s.doJSON(ctx, http.MethodGet, "/version", nil, &v); err != nil {
				return "", err
			}
			return "Connected to GitLab " + v.Version, nil
		}
		var u struct {
			Username string `json:"username"`
		}
		if err := s.doJSON(ctx, http.MethodGet, "/user", nil, &u); err != nil {
			return "", err
		}
		return "Connected as @" + u.Username, nil

	case KindGitHub:
		var u struct {
			Login string `json:"login"`
		}
		if err := s.doJSON(ctx, http.MethodGet, "/user", nil, &u); err != nil {
			return "", err
		}
		return "Connected as @" + u.Login, nil

	case KindGit:
		if isLocalPath(s.URL) {
			info, err := os.Stat(s.URL)
			if err != nil {
				return "", err
			}
			if !info.IsDir() {
				return "", errors.New("local Git path must be a directory")
			}
			return "Local Git folder reachable", nil
		}
		out, err := s.gitRun(ctx, "", "ls-remote", "--heads", s.URL)
		if err != nil {
			return "", err
		}
		lines := 0
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			if strings.TrimSpace(line) != "" {
				lines++
			}
		}
		return fmt.Sprintf("Git remote reachable (%d branch(es))", lines), nil
	default:
		return "", fmt.Errorf("unsupported server kind %q", s.Kind)
	}
}

// ListRepos lists repositories on the server.
func (s Server) ListRepos(ctx context.Context, query string, limit int) ([]Repo, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	switch s.Kind {
	case KindGitea:
		q := url.Values{"limit": {fmt.Sprint(limit)}}
		if query != "" {
			q.Set("q", query)
			var res struct {
				Data []struct {
					FullName      string `json:"full_name"`
					Description   string `json:"description"`
					Private       bool   `json:"private"`
					DefaultBranch string `json:"default_branch"`
					CloneURL      string `json:"clone_url"`
					HTMLURL       string `json:"html_url"`
				} `json:"data"`
			}
			if err := s.doJSON(ctx, http.MethodGet, "/repos/search?"+q.Encode(), nil, &res); err != nil {
				return nil, err
			}
			out := make([]Repo, 0, len(res.Data))
			for _, r := range res.Data {
				out = append(out, Repo{FullName: r.FullName, Description: r.Description, Private: r.Private, DefaultBranch: r.DefaultBranch, CloneURL: r.CloneURL, WebURL: r.HTMLURL})
			}
			return out, nil
		}
		var list []struct {
			FullName      string `json:"full_name"`
			Description   string `json:"description"`
			Private       bool   `json:"private"`
			DefaultBranch string `json:"default_branch"`
			CloneURL      string `json:"clone_url"`
			HTMLURL       string `json:"html_url"`
		}
		path := "/user/repos?" + q.Encode()
		if s.Auth == AuthNone {
			return s.ListRepos(ctx, " ", limit)
		}
		if err := s.doJSON(ctx, http.MethodGet, path, nil, &list); err != nil {
			return nil, err
		}
		out := make([]Repo, 0, len(list))
		for _, r := range list {
			out = append(out, Repo{FullName: r.FullName, Description: r.Description, Private: r.Private, DefaultBranch: r.DefaultBranch, CloneURL: r.CloneURL, WebURL: r.HTMLURL})
		}
		return out, nil

	case KindGitLab:
		q := url.Values{"per_page": {fmt.Sprint(limit)}}
		if s.Auth != AuthNone {
			q.Set("membership", "true")
		}
		if query != "" {
			q.Set("search", query)
		}
		var list []struct {
			PathWithNamespace string `json:"path_with_namespace"`
			Description       string `json:"description"`
			Visibility        string `json:"visibility"`
			DefaultBranch     string `json:"default_branch"`
			HTTPURLToRepo     string `json:"http_url_to_repo"`
			WebURL            string `json:"web_url"`
		}
		if err := s.doJSON(ctx, http.MethodGet, "/projects?"+q.Encode(), nil, &list); err != nil {
			return nil, err
		}
		out := make([]Repo, 0, len(list))
		for _, r := range list {
			out = append(out, Repo{FullName: r.PathWithNamespace, Description: r.Description, Private: r.Visibility == "private", DefaultBranch: r.DefaultBranch, CloneURL: r.HTTPURLToRepo, WebURL: r.WebURL})
		}
		return out, nil

	case KindGitHub:
		q := url.Values{"per_page": {fmt.Sprint(limit)}, "sort": {"updated"}}
		var list []struct {
			FullName      string `json:"full_name"`
			Description   string `json:"description"`
			Private       bool   `json:"private"`
			DefaultBranch string `json:"default_branch"`
			CloneURL      string `json:"clone_url"`
			HTMLURL       string `json:"html_url"`
		}
		if err := s.doJSON(ctx, http.MethodGet, "/user/repos?"+q.Encode(), nil, &list); err != nil {
			return nil, err
		}
		out := make([]Repo, 0, len(list))
		for _, r := range list {
			if query != "" && !strings.Contains(strings.ToLower(r.FullName+" "+r.Description), strings.ToLower(query)) {
				continue
			}
			out = append(out, Repo{FullName: r.FullName, Description: r.Description, Private: r.Private, DefaultBranch: r.DefaultBranch, CloneURL: r.CloneURL, WebURL: r.HTMLURL})
		}
		return out, nil

	case KindGit:
		if !isLocalPath(s.URL) {
			return []Repo{{FullName: s.Name, CloneURL: s.URL}}, nil
		}
		entries, err := os.ReadDir(s.URL)
		if err != nil {
			return nil, err
		}
		var out []Repo
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			full := filepath.Join(s.URL, e.Name())
			if isGitRepoDir(full) {
				if query != "" && !strings.Contains(strings.ToLower(e.Name()), strings.ToLower(query)) {
					continue
				}
				out = append(out, Repo{FullName: e.Name(), CloneURL: full})
			}
		}
		if isGitRepoDir(s.URL) && len(out) == 0 {
			out = append(out, Repo{FullName: filepath.Base(s.URL), CloneURL: s.URL})
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unsupported server kind %q", s.Kind)
	}
}

// ListBranches lists branch names for a repository.
func (s Server) ListBranches(ctx context.Context, repo string) ([]string, error) {
	switch s.Kind {
	case KindGitea, KindGitHub:
		if repo == "" {
			return nil, errors.New("repo (owner/name) is required")
		}
		var list []struct {
			Name string `json:"name"`
		}
		if err := s.doJSON(ctx, http.MethodGet, "/repos/"+repo+"/branches", nil, &list); err != nil {
			return nil, err
		}
		out := make([]string, len(list))
		for i, b := range list {
			out[i] = b.Name
		}
		return out, nil
	case KindGitLab:
		if repo == "" {
			return nil, errors.New("repo (group/project) is required")
		}
		var list []struct {
			Name string `json:"name"`
		}
		if err := s.doJSON(ctx, http.MethodGet, "/projects/"+url.PathEscape(repo)+"/repository/branches", nil, &list); err != nil {
			return nil, err
		}
		out := make([]string, len(list))
		for i, b := range list {
			out[i] = b.Name
		}
		return out, nil
	case KindGit:
		target := s.repoCloneTarget(repo)
		out, err := s.gitRun(ctx, "", "ls-remote", "--heads", target)
		if err != nil {
			return nil, err
		}
		var branches []string
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				branches = append(branches, strings.TrimPrefix(fields[1], "refs/heads/"))
			}
		}
		return branches, nil
	default:
		return nil, fmt.Errorf("unsupported server kind %q", s.Kind)
	}
}

// ListIssues lists issues in a repository.
func (s Server) ListIssues(ctx context.Context, repo, state string, limit int) ([]Issue, error) {
	if repo == "" {
		return nil, errors.New("repo is required")
	}
	if state == "" {
		state = "open"
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	switch s.Kind {
	case KindGitea:
		q := url.Values{"state": {state}, "type": {"issues"}, "limit": {fmt.Sprint(limit)}}
		var list []struct {
			Number  int    `json:"number"`
			Title   string `json:"title"`
			State   string `json:"state"`
			HTMLURL string `json:"html_url"`
			Body    string `json:"body"`
			User    struct {
				Login string `json:"login"`
			} `json:"user"`
		}
		if err := s.doJSON(ctx, http.MethodGet, "/repos/"+repo+"/issues?"+q.Encode(), nil, &list); err != nil {
			return nil, err
		}
		out := make([]Issue, 0, len(list))
		for _, it := range list {
			out = append(out, Issue{Number: it.Number, Title: it.Title, State: it.State, Author: it.User.Login, URL: it.HTMLURL, Body: it.Body})
		}
		return out, nil

	case KindGitLab:
		glState := state
		if glState == "open" {
			glState = "opened"
		}
		q := url.Values{"state": {glState}, "per_page": {fmt.Sprint(limit)}}
		var list []struct {
			IID         int    `json:"iid"`
			Title       string `json:"title"`
			State       string `json:"state"`
			WebURL      string `json:"web_url"`
			Description string `json:"description"`
			Author      struct {
				Username string `json:"username"`
			} `json:"author"`
		}
		if err := s.doJSON(ctx, http.MethodGet, "/projects/"+url.PathEscape(repo)+"/issues?"+q.Encode(), nil, &list); err != nil {
			return nil, err
		}
		out := make([]Issue, 0, len(list))
		for _, it := range list {
			out = append(out, Issue{Number: it.IID, Title: it.Title, State: it.State, Author: it.Author.Username, URL: it.WebURL, Body: it.Description})
		}
		return out, nil

	case KindGitHub:
		q := url.Values{"state": {state}, "per_page": {fmt.Sprint(limit)}}
		var list []struct {
			Number      int             `json:"number"`
			Title       string          `json:"title"`
			State       string          `json:"state"`
			HTMLURL     string          `json:"html_url"`
			Body        string          `json:"body"`
			PullRequest json.RawMessage `json:"pull_request"`
			User        struct {
				Login string `json:"login"`
			} `json:"user"`
		}
		if err := s.doJSON(ctx, http.MethodGet, "/repos/"+repo+"/issues?"+q.Encode(), nil, &list); err != nil {
			return nil, err
		}
		out := make([]Issue, 0, len(list))
		for _, it := range list {
			if len(it.PullRequest) > 0 {
				continue
			}
			out = append(out, Issue{Number: it.Number, Title: it.Title, State: it.State, Author: it.User.Login, URL: it.HTMLURL, Body: it.Body})
		}
		return out, nil
	default:
		return nil, fmt.Errorf("issues are not supported on %q servers", s.Kind)
	}
}

// CreateIssue opens a new issue on the server.
func (s Server) CreateIssue(ctx context.Context, repo, title, body string) (Issue, error) {
	if repo == "" || strings.TrimSpace(title) == "" {
		return Issue{}, errors.New("repo and title are required")
	}
	switch s.Kind {
	case KindGitea, KindGitHub:
		var res struct {
			Number  int    `json:"number"`
			Title   string `json:"title"`
			State   string `json:"state"`
			HTMLURL string `json:"html_url"`
		}
		if err := s.doJSON(ctx, http.MethodPost, "/repos/"+repo+"/issues", map[string]string{"title": title, "body": body}, &res); err != nil {
			return Issue{}, err
		}
		return Issue{Number: res.Number, Title: res.Title, State: res.State, URL: res.HTMLURL}, nil
	case KindGitLab:
		var res struct {
			IID    int    `json:"iid"`
			Title  string `json:"title"`
			State  string `json:"state"`
			WebURL string `json:"web_url"`
		}
		if err := s.doJSON(ctx, http.MethodPost, "/projects/"+url.PathEscape(repo)+"/issues", map[string]string{"title": title, "description": body}, &res); err != nil {
			return Issue{}, err
		}
		return Issue{Number: res.IID, Title: res.Title, State: res.State, URL: res.WebURL}, nil
	default:
		return Issue{}, fmt.Errorf("creating issues is not supported on %q servers", s.Kind)
	}
}

// CommentIssue adds a comment to an issue (or pull request on Gitea/GitHub).
func (s Server) CommentIssue(ctx context.Context, repo string, number int, body string) error {
	if repo == "" || number <= 0 || strings.TrimSpace(body) == "" {
		return errors.New("repo, number and body are required")
	}
	switch s.Kind {
	case KindGitea, KindGitHub:
		return s.doJSON(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/issues/%d/comments", repo, number), map[string]string{"body": body}, nil)
	case KindGitLab:
		return s.doJSON(ctx, http.MethodPost, fmt.Sprintf("/projects/%s/issues/%d/notes", url.PathEscape(repo), number), map[string]string{"body": body}, nil)
	default:
		return fmt.Errorf("commenting on issues is not supported on %q servers", s.Kind)
	}
}

// ListPulls lists pull requests (or merge requests on GitLab).
func (s Server) ListPulls(ctx context.Context, repo, state string, limit int) ([]Pull, error) {
	if repo == "" {
		return nil, errors.New("repo is required")
	}
	if state == "" {
		state = "open"
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	switch s.Kind {
	case KindGitea, KindGitHub:
		q := url.Values{"state": {state}, "per_page": {fmt.Sprint(limit)}, "limit": {fmt.Sprint(limit)}}
		var list []struct {
			Number  int    `json:"number"`
			Title   string `json:"title"`
			State   string `json:"state"`
			HTMLURL string `json:"html_url"`
			User    struct {
				Login string `json:"login"`
			} `json:"user"`
			Head struct {
				Ref string `json:"ref"`
			} `json:"head"`
			Base struct {
				Ref string `json:"ref"`
			} `json:"base"`
		}
		if err := s.doJSON(ctx, http.MethodGet, "/repos/"+repo+"/pulls?"+q.Encode(), nil, &list); err != nil {
			return nil, err
		}
		out := make([]Pull, 0, len(list))
		for _, pr := range list {
			out = append(out, Pull{Number: pr.Number, Title: pr.Title, State: pr.State, Author: pr.User.Login, Head: pr.Head.Ref, Base: pr.Base.Ref, URL: pr.HTMLURL})
		}
		return out, nil
	case KindGitLab:
		glState := state
		if glState == "open" {
			glState = "opened"
		}
		q := url.Values{"state": {glState}, "per_page": {fmt.Sprint(limit)}}
		var list []struct {
			IID          int    `json:"iid"`
			Title        string `json:"title"`
			State        string `json:"state"`
			WebURL       string `json:"web_url"`
			SourceBranch string `json:"source_branch"`
			TargetBranch string `json:"target_branch"`
			Author       struct {
				Username string `json:"username"`
			} `json:"author"`
		}
		if err := s.doJSON(ctx, http.MethodGet, "/projects/"+url.PathEscape(repo)+"/merge_requests?"+q.Encode(), nil, &list); err != nil {
			return nil, err
		}
		out := make([]Pull, 0, len(list))
		for _, mr := range list {
			out = append(out, Pull{Number: mr.IID, Title: mr.Title, State: mr.State, Author: mr.Author.Username, Head: mr.SourceBranch, Base: mr.TargetBranch, URL: mr.WebURL})
		}
		return out, nil
	default:
		return nil, fmt.Errorf("pull requests are not supported on %q servers", s.Kind)
	}
}

// CreatePull opens a pull/merge request.
func (s Server) CreatePull(ctx context.Context, repo, title, body, head, base string) (Pull, error) {
	if repo == "" || strings.TrimSpace(title) == "" || head == "" || base == "" {
		return Pull{}, errors.New("repo, title, head and base are required")
	}
	switch s.Kind {
	case KindGitea, KindGitHub:
		var res struct {
			Number  int    `json:"number"`
			Title   string `json:"title"`
			State   string `json:"state"`
			HTMLURL string `json:"html_url"`
		}
		if err := s.doJSON(ctx, http.MethodPost, "/repos/"+repo+"/pulls", map[string]string{"title": title, "body": body, "head": head, "base": base}, &res); err != nil {
			return Pull{}, err
		}
		return Pull{Number: res.Number, Title: res.Title, State: res.State, Head: head, Base: base, URL: res.HTMLURL}, nil
	case KindGitLab:
		var res struct {
			IID    int    `json:"iid"`
			Title  string `json:"title"`
			State  string `json:"state"`
			WebURL string `json:"web_url"`
		}
		if err := s.doJSON(ctx, http.MethodPost, "/projects/"+url.PathEscape(repo)+"/merge_requests", map[string]string{
			"title": title, "description": body, "source_branch": head, "target_branch": base,
		}, &res); err != nil {
			return Pull{}, err
		}
		return Pull{Number: res.IID, Title: res.Title, State: res.State, Head: head, Base: base, URL: res.WebURL}, nil
	default:
		return Pull{}, fmt.Errorf("creating pull requests is not supported on %q servers", s.Kind)
	}
}

// CommentPull adds a comment to a pull/merge request.
func (s Server) CommentPull(ctx context.Context, repo string, number int, body string) error {
	if repo == "" || number <= 0 || strings.TrimSpace(body) == "" {
		return errors.New("repo, number and body are required")
	}
	switch s.Kind {
	case KindGitea, KindGitHub:
		return s.CommentIssue(ctx, repo, number, body)
	case KindGitLab:
		return s.doJSON(ctx, http.MethodPost, fmt.Sprintf("/projects/%s/merge_requests/%d/notes", url.PathEscape(repo), number), map[string]string{"body": body}, nil)
	default:
		return fmt.Errorf("commenting on pull requests is not supported on %q servers", s.Kind)
	}
}

// Clone clones a repository from this server into destDir without storing
// credentials in .git/config or exposing them to the caller.
func (s Server) Clone(ctx context.Context, repo, destDir string) (string, error) {
	if destDir == "" {
		return "", errors.New("destination path is required")
	}
	target := s.repoCloneTarget(repo)
	if _, err := s.gitRun(ctx, "", "clone", target, destDir); err != nil {
		return "", err
	}
	return destDir, nil
}

func (s Server) repoCloneTarget(repo string) string {
	repo = strings.TrimSpace(repo)
	if isLocalPath(s.URL) {
		if repo == "" || isLocalPath(repo) {
			if repo != "" {
				return repo
			}
			return s.URL
		}
		return filepath.Join(s.URL, repo)
	}
	if strings.HasPrefix(repo, "http://") || strings.HasPrefix(repo, "https://") || strings.HasPrefix(repo, "ssh://") || strings.HasPrefix(repo, "git@") {
		return repo
	}
	base := strings.TrimRight(s.URL, "/")
	if repo == "" {
		return base
	}
	if !strings.HasSuffix(repo, ".git") {
		repo += ".git"
	}
	return base + "/" + strings.TrimLeft(repo, "/")
}

func (s Server) gitRun(ctx context.Context, dir string, args ...string) (string, error) {
	var fullArgs []string
	if s.InsecureTLS {
		fullArgs = append(fullArgs, "-c", "http.sslVerify=false")
	}
	if header := s.gitAuthHeader(); header != "" && !isLocalPath(s.URL) {
		fullArgs = append(fullArgs, "-c", "http.extraHeader="+header)
	}
	fullArgs = append(fullArgs, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	text := string(out)
	if s.Token != "" {
		text = strings.ReplaceAll(text, s.Token, "[REDACTED]")
	}
	if err != nil {
		return text, fmt.Errorf("git %s failed: %s", strings.Join(args, " "), strings.TrimSpace(text))
	}
	return text, nil
}

func (s Server) gitAuthHeader() string {
	switch s.Auth {
	case AuthToken:
		if s.Token == "" {
			return ""
		}
		user := s.Username
		if user == "" {
			switch s.Kind {
			case KindGitLab:
				user = "oauth2"
			case KindGitHub:
				user = "x-access-token"
			default:
				user = "git"
			}
		}
		return "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+s.Token))
	case AuthBasic:
		if s.Username == "" && s.Token == "" {
			return ""
		}
		return "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(s.Username+":"+s.Token))
	default:
		return ""
	}
}

func isLocalPath(raw string) bool {
	if raw == "" {
		return false
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "ssh://") || strings.HasPrefix(lower, "git://") || strings.HasPrefix(lower, "git@") {
		return false
	}
	return filepath.IsAbs(raw) || strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, "../") || (len(raw) >= 3 && raw[1] == ':' && (raw[2] == '\\' || raw[2] == '/'))
}

func isGitRepoDir(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return true
	}
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); err == nil {
		if _, err := os.Stat(filepath.Join(dir, "objects")); err == nil {
			return true
		}
	}
	return false
}
