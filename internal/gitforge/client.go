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

	"1loop/internal/platform"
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

// cleanOwnerRepo validates that repo is exactly two clean segments ("owner/name")
// with no path traversal, query, or fragment characters, and returns the escaped path.
func cleanOwnerRepo(repo string) (string, error) {
	repo = strings.TrimSpace(repo)
	if repo == "" {
		return "", errors.New("repo (owner/name) is required")
	}
	if strings.ContainsAny(repo, "?#\\") {
		return "", fmt.Errorf("invalid repository name %q", repo)
	}
	parts := strings.Split(repo, "/")
	if len(parts) != 2 {
		return "", fmt.Errorf("repository %q must be in owner/name format", repo)
	}
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." || strings.Contains(seg, "%") {
			return "", fmt.Errorf("invalid repository name %q", repo)
		}
	}
	return url.PathEscape(parts[0]) + "/" + url.PathEscape(parts[1]), nil
}

// cleanGitLabProject validates a GitLab group/project path (allowing nested subgroups)
// without traversal, query, or fragment characters, and returns its escaped path.
func cleanGitLabProject(repo string) (string, error) {
	repo = strings.TrimSpace(repo)
	if repo == "" {
		return "", errors.New("repo (group/project) is required")
	}
	if strings.ContainsAny(repo, "?#\\") {
		return "", fmt.Errorf("invalid repository path %q", repo)
	}
	parts := strings.Split(repo, "/")
	if len(parts) < 2 {
		return "", fmt.Errorf("repository %q must include group/project", repo)
	}
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." || strings.Contains(seg, "%") {
			return "", fmt.Errorf("invalid repository path %q", repo)
		}
	}
	return url.PathEscape(repo), nil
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
		out, err := s.gitRun(ctx, "", s.URL, "ls-remote", "--heads", "--", s.URL)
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
		escaped, err := cleanOwnerRepo(repo)
		if err != nil {
			return nil, err
		}
		var list []struct {
			Name string `json:"name"`
		}
		if err := s.doJSON(ctx, http.MethodGet, "/repos/"+escaped+"/branches", nil, &list); err != nil {
			return nil, err
		}
		out := make([]string, len(list))
		for i, b := range list {
			out[i] = b.Name
		}
		return out, nil
	case KindGitLab:
		escaped, err := cleanGitLabProject(repo)
		if err != nil {
			return nil, err
		}
		var list []struct {
			Name string `json:"name"`
		}
		if err := s.doJSON(ctx, http.MethodGet, "/projects/"+escaped+"/repository/branches", nil, &list); err != nil {
			return nil, err
		}
		out := make([]string, len(list))
		for i, b := range list {
			out[i] = b.Name
		}
		return out, nil
	case KindGit:
		target, err := s.repoCloneTarget(repo)
		if err != nil {
			return nil, err
		}
		out, err := s.gitRun(ctx, "", target, "ls-remote", "--heads", "--", target)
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
	if state == "" {
		state = "open"
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	switch s.Kind {
	case KindGitea:
		escaped, err := cleanOwnerRepo(repo)
		if err != nil {
			return nil, err
		}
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
		if err := s.doJSON(ctx, http.MethodGet, "/repos/"+escaped+"/issues?"+q.Encode(), nil, &list); err != nil {
			return nil, err
		}
		out := make([]Issue, 0, len(list))
		for _, it := range list {
			out = append(out, Issue{Number: it.Number, Title: it.Title, State: it.State, Author: it.User.Login, URL: it.HTMLURL, Body: it.Body})
		}
		return out, nil

	case KindGitLab:
		escaped, err := cleanGitLabProject(repo)
		if err != nil {
			return nil, err
		}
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
		if err := s.doJSON(ctx, http.MethodGet, "/projects/"+escaped+"/issues?"+q.Encode(), nil, &list); err != nil {
			return nil, err
		}
		out := make([]Issue, 0, len(list))
		for _, it := range list {
			out = append(out, Issue{Number: it.IID, Title: it.Title, State: it.State, Author: it.Author.Username, URL: it.WebURL, Body: it.Description})
		}
		return out, nil

	case KindGitHub:
		escaped, err := cleanOwnerRepo(repo)
		if err != nil {
			return nil, err
		}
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
		if err := s.doJSON(ctx, http.MethodGet, "/repos/"+escaped+"/issues?"+q.Encode(), nil, &list); err != nil {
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
	if strings.TrimSpace(title) == "" {
		return Issue{}, errors.New("title is required")
	}
	switch s.Kind {
	case KindGitea, KindGitHub:
		escaped, err := cleanOwnerRepo(repo)
		if err != nil {
			return Issue{}, err
		}
		var res struct {
			Number  int    `json:"number"`
			Title   string `json:"title"`
			State   string `json:"state"`
			HTMLURL string `json:"html_url"`
		}
		if err := s.doJSON(ctx, http.MethodPost, "/repos/"+escaped+"/issues", map[string]string{"title": title, "body": body}, &res); err != nil {
			return Issue{}, err
		}
		return Issue{Number: res.Number, Title: res.Title, State: res.State, URL: res.HTMLURL}, nil
	case KindGitLab:
		escaped, err := cleanGitLabProject(repo)
		if err != nil {
			return Issue{}, err
		}
		var res struct {
			IID    int    `json:"iid"`
			Title  string `json:"title"`
			State  string `json:"state"`
			WebURL string `json:"web_url"`
		}
		if err := s.doJSON(ctx, http.MethodPost, "/projects/"+escaped+"/issues", map[string]string{"title": title, "description": body}, &res); err != nil {
			return Issue{}, err
		}
		return Issue{Number: res.IID, Title: res.Title, State: res.State, URL: res.WebURL}, nil
	default:
		return Issue{}, fmt.Errorf("creating issues is not supported on %q servers", s.Kind)
	}
}

// CommentIssue adds a comment to an issue (or pull request on Gitea/GitHub).
func (s Server) CommentIssue(ctx context.Context, repo string, number int, body string) error {
	if number <= 0 || strings.TrimSpace(body) == "" {
		return errors.New("number and body are required")
	}
	switch s.Kind {
	case KindGitea, KindGitHub:
		escaped, err := cleanOwnerRepo(repo)
		if err != nil {
			return err
		}
		return s.doJSON(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/issues/%d/comments", escaped, number), map[string]string{"body": body}, nil)
	case KindGitLab:
		escaped, err := cleanGitLabProject(repo)
		if err != nil {
			return err
		}
		return s.doJSON(ctx, http.MethodPost, fmt.Sprintf("/projects/%s/issues/%d/notes", escaped, number), map[string]string{"body": body}, nil)
	default:
		return fmt.Errorf("commenting on issues is not supported on %q servers", s.Kind)
	}
}

// ListPulls lists pull requests (or merge requests on GitLab).
func (s Server) ListPulls(ctx context.Context, repo, state string, limit int) ([]Pull, error) {
	if state == "" {
		state = "open"
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	switch s.Kind {
	case KindGitea, KindGitHub:
		escaped, err := cleanOwnerRepo(repo)
		if err != nil {
			return nil, err
		}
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
		if err := s.doJSON(ctx, http.MethodGet, "/repos/"+escaped+"/pulls?"+q.Encode(), nil, &list); err != nil {
			return nil, err
		}
		out := make([]Pull, 0, len(list))
		for _, pr := range list {
			out = append(out, Pull{Number: pr.Number, Title: pr.Title, State: pr.State, Author: pr.User.Login, Head: pr.Head.Ref, Base: pr.Base.Ref, URL: pr.HTMLURL})
		}
		return out, nil
	case KindGitLab:
		escaped, err := cleanGitLabProject(repo)
		if err != nil {
			return nil, err
		}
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
		if err := s.doJSON(ctx, http.MethodGet, "/projects/"+escaped+"/merge_requests?"+q.Encode(), nil, &list); err != nil {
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
	if strings.TrimSpace(title) == "" || head == "" || base == "" {
		return Pull{}, errors.New("title, head and base are required")
	}
	switch s.Kind {
	case KindGitea, KindGitHub:
		escaped, err := cleanOwnerRepo(repo)
		if err != nil {
			return Pull{}, err
		}
		var res struct {
			Number  int    `json:"number"`
			Title   string `json:"title"`
			State   string `json:"state"`
			HTMLURL string `json:"html_url"`
		}
		if err := s.doJSON(ctx, http.MethodPost, "/repos/"+escaped+"/pulls", map[string]string{"title": title, "body": body, "head": head, "base": base}, &res); err != nil {
			return Pull{}, err
		}
		return Pull{Number: res.Number, Title: res.Title, State: res.State, Head: head, Base: base, URL: res.HTMLURL}, nil
	case KindGitLab:
		escaped, err := cleanGitLabProject(repo)
		if err != nil {
			return Pull{}, err
		}
		var res struct {
			IID    int    `json:"iid"`
			Title  string `json:"title"`
			State  string `json:"state"`
			WebURL string `json:"web_url"`
		}
		if err := s.doJSON(ctx, http.MethodPost, "/projects/"+escaped+"/merge_requests", map[string]string{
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
	if number <= 0 || strings.TrimSpace(body) == "" {
		return errors.New("number and body are required")
	}
	switch s.Kind {
	case KindGitea, KindGitHub:
		return s.CommentIssue(ctx, repo, number, body)
	case KindGitLab:
		escaped, err := cleanGitLabProject(repo)
		if err != nil {
			return err
		}
		return s.doJSON(ctx, http.MethodPost, fmt.Sprintf("/projects/%s/merge_requests/%d/notes", escaped, number), map[string]string{"body": body}, nil)
	default:
		return fmt.Errorf("commenting on pull requests is not supported on %q servers", s.Kind)
	}
}

// Clone clones a repository from this server into destDir without storing
// credentials in .git/config or passing secrets in process argv.
func (s Server) Clone(ctx context.Context, repo, destDir string) (string, error) {
	if destDir == "" {
		return "", errors.New("destination path is required")
	}
	target, err := s.repoCloneTarget(repo)
	if err != nil {
		return "", err
	}
	if _, err := s.gitRun(ctx, "", target, "clone", "--", target, destDir); err != nil {
		return "", err
	}
	return destDir, nil
}

// repoCloneTarget builds a safe clone/remote target strictly under s.URL.
// Full URLs from the caller are rejected so credentials can never be sent to
// an arbitrary host, and local paths are restricted to direct children of s.URL.
func (s Server) repoCloneTarget(repo string) (string, error) {
	repo = strings.TrimSpace(repo)
	if isLocalPath(s.URL) {
		root := filepath.Clean(s.URL)
		if repo == "" {
			return root, nil
		}
		if isLocalPath(repo) || strings.ContainsAny(repo, `/\`) || repo == "." || repo == ".." {
			return "", fmt.Errorf("local repository %q must be a direct child name of %s", repo, root)
		}
		joined := filepath.Clean(filepath.Join(root, repo))
		rel, err := filepath.Rel(root, joined)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || strings.ContainsRune(rel, filepath.Separator) {
			return "", fmt.Errorf("local repository %q escapes %s", repo, root)
		}
		return joined, nil
	}

	if strings.Contains(repo, "://") || strings.HasPrefix(repo, "git@") || strings.ContainsAny(repo, "?#\\") {
		return "", fmt.Errorf("repository %q must be a relative path on %s, not a full URL", repo, s.Name)
	}
	base := strings.TrimRight(s.URL, "/")
	if repo == "" {
		return base, nil
	}
	trimmed := strings.TrimLeft(repo, "/")
	parts := strings.Split(trimmed, "/")
	escaped := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." || strings.Contains(seg, "%") {
			return "", fmt.Errorf("invalid repository path %q", repo)
		}
		escaped = append(escaped, url.PathEscape(seg))
	}
	rel := strings.Join(escaped, "/")
	if !strings.HasSuffix(rel, ".git") {
		rel += ".git"
	}
	return base + "/" + rel, nil
}

// sameOrigin reports whether target has the same scheme and host as s.URL.
func (s Server) sameOrigin(target string) bool {
	base, err1 := url.Parse(s.URL)
	dst, err2 := url.Parse(target)
	if err1 != nil || err2 != nil || base.Scheme == "" || base.Host == "" {
		return false
	}
	return strings.EqualFold(base.Scheme, dst.Scheme) && strings.EqualFold(base.Host, dst.Host)
}

func (s Server) gitConfigEnv(target string) []string {
	var keys, vals []string
	if s.InsecureTLS && !isLocalPath(target) {
		keys = append(keys, "http.sslVerify")
		vals = append(vals, "false")
	}
	if header := s.gitAuthHeader(); header != "" && !isLocalPath(target) && s.sameOrigin(target) {
		keys = append(keys, "http.extraHeader")
		vals = append(vals, header)
	}
	if len(keys) == 0 {
		return nil
	}
	env := make([]string, 0, 1+2*len(keys))
	env = append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(keys)))
	for i := range keys {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, keys[i]))
		env = append(env, fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, vals[i]))
	}
	return env
}

func (s Server) gitRun(ctx context.Context, dir, target string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	platform.HideConsole(cmd)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.Env = append(cmd.Env, s.gitConfigEnv(target)...)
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
