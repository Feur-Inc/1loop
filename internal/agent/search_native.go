// SPDX-License-Identifier: MPL-2.0

package agent

// The search of search_files on a computer without ripgrep, as Windows
// usually is. It follows rg's rules and writes its lines: "path:line:text",
// or "line:text" when the search is in one file.

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"
)

const (
	searchMaxCount = 100
	searchMaxSize  = 1 << 20
)

type nativeSearch struct {
	ctx     context.Context
	pattern *regexp.Regexp
	out     io.Writer
	errs    io.Writer
	found   bool
	failed  bool
}

// searchNatively gives the exit code rg would: 0 for matches, 1 for none, 2
// for an error.
func searchNatively(ctx context.Context, pattern, target string, out, errs io.Writer) (int, error) {
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		fmt.Fprintln(errs, err)
		return 2, fmt.Errorf("invalid regular expression: %w", err)
	}
	info, err := os.Stat(target)
	if err != nil {
		fmt.Fprintln(errs, err)
		return 2, err
	}
	search := &nativeSearch{ctx: ctx, pattern: compiled, out: out, errs: errs}
	if info.IsDir() {
		rules, repository := rulesAbove(target)
		search.folder(target, rules, repository)
	} else if info.Mode().IsRegular() {
		search.file(target, "")
	}
	switch {
	case ctx.Err() != nil:
		return -1, ctx.Err()
	case search.failed && !search.found:
		return 2, fmt.Errorf("some files could not be read")
	case !search.found:
		return 1, nil
	}
	return 0, nil
}

func (search *nativeSearch) problem(err error) {
	search.failed = true
	fmt.Fprintln(search.errs, err)
}

// folder searches dir. rules are those of the folders above it; repository
// says whether one of them is a Git repository.
func (search *nativeSearch) folder(dir string, rules []ignoreRule, repository bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		search.problem(err)
		return
	}
	if slices.ContainsFunc(entries, func(entry os.DirEntry) bool {
		return slices.Contains([]string{".git", ".gitignore", ".ignore", ".rgignore"}, entry.Name())
	}) {
		own, inside := rulesIn(dir, repository)
		rules, repository = append(rules[:len(rules):len(rules)], own...), inside
	}
	for _, entry := range entries {
		if search.ctx.Err() != nil {
			return
		}
		if strings.HasPrefix(entry.Name(), ".") { // hidden, .git included
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if ignored(rules, path, entry.IsDir()) {
			continue
		}
		if entry.IsDir() {
			search.folder(path, rules, repository)
		} else if entry.Type().IsRegular() { // links are not followed
			search.file(path, path+":")
		}
	}
}

func (search *nativeSearch) file(path, prefix string) {
	info, err := os.Stat(path)
	if err != nil {
		search.problem(err)
		return
	}
	if info.Size() > searchMaxSize {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		search.problem(err)
		return
	}
	data = searchText(data)
	if bytes.IndexByte(data, 0) >= 0 { // binary
		return
	}
	count := 0
	for number := 1; len(data) > 0 && count < searchMaxCount; number++ {
		line, rest, _ := bytes.Cut(data, []byte("\n"))
		data = rest
		line = bytes.TrimSuffix(line, []byte("\r"))
		if search.pattern.Match(line) {
			fmt.Fprintf(search.out, "%s%d:%s\n", prefix, number, line)
			count++
			search.found = true
		}
	}
}

// searchText is a file's text as UTF-8: Windows PowerShell writes UTF-16.
func searchText(data []byte) []byte {
	var order binary.ByteOrder
	switch {
	case bytes.HasPrefix(data, []byte("\xef\xbb\xbf")):
		return data[3:]
	case bytes.HasPrefix(data, []byte("\xff\xfe")):
		order = binary.LittleEndian
	case bytes.HasPrefix(data, []byte("\xfe\xff")):
		order = binary.BigEndian
	default:
		return data
	}
	units := make([]uint16, 0, len(data)/2)
	for rest := data[2:]; len(rest) >= 2; rest = rest[2:] {
		units = append(units, order.Uint16(rest))
	}
	return []byte(string(utf16.Decode(units)))
}

// ignoreRule is one line of an ignore file.
type ignoreRule struct {
	base    string // the ignore file's folder
	match   *regexp.Regexp
	negated bool // "!pattern": not ignored after all
	folders bool // "pattern/": folders only
}

// ignored says whether the last rule that matches path ignores it.
func ignored(rules []ignoreRule, path string, folder bool) bool {
	for i := len(rules) - 1; i >= 0; i-- {
		rule := rules[i]
		if rule.folders && !folder {
			continue
		}
		relative, err := filepath.Rel(rule.base, path)
		if err == nil && rule.match.MatchString(filepath.ToSlash(relative)) {
			return !rule.negated
		}
	}
	return false
}

// rulesAbove are the rules of the folders dir is in, and whether one of them
// is a Git repository.
func rulesAbove(dir string) ([]ignoreRule, bool) {
	parent := filepath.Dir(dir)
	if parent == dir {
		return nil, false
	}
	rules, repository := rulesAbove(parent)
	own, repository := rulesIn(parent, repository)
	return append(rules, own...), repository
}

// rulesIn are the rules of dir's own ignore files, weakest first. As in rg,
// .gitignore counts only inside a repository: one above dir, or dir itself,
// which is also told.
func rulesIn(dir string, repository bool) ([]ignoreRule, bool) {
	var rules []ignoreRule
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
		repository = true
		rules = readIgnore(filepath.Join(dir, ".git", "info", "exclude"), dir)
	}
	if repository {
		rules = append(rules, readIgnore(filepath.Join(dir, ".gitignore"), dir)...)
	}
	for _, name := range []string{".ignore", ".rgignore"} {
		rules = append(rules, readIgnore(filepath.Join(dir, name), dir)...)
	}
	return rules, repository
}

func readIgnore(path, base string) []ignoreRule {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var rules []ignoreRule
	for _, line := range strings.Split(string(searchText(data)), "\n") {
		if rule, ok := parseIgnore(strings.TrimSuffix(line, "\r"), base); ok {
			rules = append(rules, rule)
		}
	}
	return rules
}

// parseIgnore reads one line in the format of gitignore(5).
func parseIgnore(line, base string) (ignoreRule, bool) {
	rule := ignoreRule{base: base}
	if strings.HasPrefix(line, "#") {
		return rule, false
	}
	for strings.HasSuffix(line, " ") && !strings.HasSuffix(line, `\ `) {
		line = line[:len(line)-1]
	}
	if rest, negated := strings.CutPrefix(line, "!"); negated {
		line, rule.negated = rest, true
	}
	if rest, folders := strings.CutSuffix(line, "/"); folders {
		line, rule.folders = rest, true
	}
	if line == "" {
		return rule, false
	}
	expression := "^"
	if !strings.Contains(line, "/") {
		expression += "(?:.*/)?" // a name alone matches at any depth
	}
	line = strings.TrimPrefix(line, "/")
	for i := 0; i < len(line); {
		rest := line[i:]
		start := i == 0 || line[i-1] == '/'
		switch {
		case start && strings.HasPrefix(rest, "**/"):
			expression, i = expression+"(?:.*/)?", i+3
		case start && rest == "**":
			expression, i = expression+".+", i+2
		case rest[0] == '*':
			expression, i = expression+"[^/]*", i+1
		case rest[0] == '?':
			expression, i = expression+"[^/]", i+1
		case rest[0] == '[' && strings.IndexByte(rest[1:], ']') > 0:
			end := 1 + strings.IndexByte(rest[1:], ']')
			class := strings.ReplaceAll(rest[1:end], `\`, `\\`)
			if class[0] == '!' {
				class = "^" + class[1:]
			}
			expression, i = expression+"["+class+"]", i+end+1
		case rest[0] == '\\' && len(rest) > 1:
			expression, i = expression+regexp.QuoteMeta(rest[1:2]), i+2
		default:
			next := 1
			for next < len(rest) && !strings.ContainsRune(`*?[\/`, rune(rest[next])) {
				next++
			}
			expression, i = expression+regexp.QuoteMeta(rest[:next]), i+next
		}
	}
	match, err := regexp.Compile(expression + "$")
	rule.match = match
	return rule, err == nil
}
