// SPDX-License-Identifier: MPL-2.0

package agent

// Several Antigravity accounts. agy has no account switcher either: it keeps
// one Google sign-in for the whole computer, in the system's keyring. An
// Antigravity connection either uses that one, the system agy login, or keeps
// a folder of its own under 1loop's configuration, where agy itself stores
// the sign-in of that connection (--gemini_dir, and a file instead of the
// keyring), its conversations and its settings. Every agy process 1loop
// starts for the connection (sign-in, models, limits, runs, summaries) gets
// its folder. 1loop never opens the sign-in agy keeps there.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"1loop/internal/platform"
)

// AgyOwnLogin is Connection.AgyLogin for a connection with its own agy
// folder; "" is the system agy login.
const AgyOwnLogin = "own"

const (
	// agyFileTokens makes agy keep its sign-in in its data folder. The
	// keyring has a single entry for agy on the whole computer.
	agyFileTokens = "AGY_CLI_FORCE_FILE_TOKEN_STORAGE"
	// agyTokenFile begins the names of the files agy then keeps it in.
	agyTokenFile = "antigravity-oauth-token"
	// agyAccountFile is 1loop's own note of who signed in, in the
	// connection's folder.
	agyAccountFile = "1loop-account.json"
)

// errAgySignedOut: the connection's own login holds no account.
var errAgySignedOut = errors.New("Not signed in: open this connection in Settings and sign in to Google")

// errAgyTooOld: this agy would put the account in the keyring, over the
// system login's.
var errAgyTooOld = errors.New("This Antigravity CLI cannot keep a second account. Update it with agy update, then try again")

// AgyAccountsDir holds the agy folders of the connections that have their
// own login, one per connection ID.
func AgyAccountsDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "1loop", "antigravity-accounts")
}

// AgyHome is the folder of the connection's own agy login, "" for the
// system agy login.
func (conn Connection) AgyHome() string {
	if conn.Provider != "antigravity" || conn.AgyLogin != AgyOwnLogin || !claudeHomeKey.MatchString(conn.ID) {
		return ""
	}
	if dir := AgyAccountsDir(); dir != "" {
		return filepath.Join(dir, conn.ID)
	}
	return ""
}

// NewAgyLogin is the login a new Antigravity connection starts with: the
// system one when no other connection uses it, else a login of its own, so
// a second connection is a second account.
func NewAgyLogin(connections []Connection, id string) string {
	for _, conn := range connections {
		if conn.ID != id && conn.Provider == "antigravity" && conn.AgyLogin != AgyOwnLogin {
			return AgyOwnLogin
		}
	}
	return ""
}

// SetNewLogin gives a connection that just became one of its provider the
// login a new one starts with.
func (conn *Connection) SetNewLogin(connections []Connection) {
	conn.ClaudeLogin, conn.AgyLogin = "", ""
	switch conn.Provider {
	case "claudecode":
		conn.ClaudeLogin = NewClaudeLogin(connections, conn.ID)
	case "antigravity":
		conn.AgyLogin = NewAgyLogin(connections, conn.ID)
	}
}

// agySessionRef is the reference of a conversation: it exists only in the
// folder of the login that started it, as a Claude Code session does
// (claudeSessionRef).
func agySessionRef(home, id string) string {
	return agySessionPrefix + claudeSessionRef(home, id)
}

// agySession is the chat's conversation and mark in the configuration's agy
// login: the active one, or the one kept when the chat ran with another.
func (cfg Config) agySession() LoginSession {
	login := sessionLogin(agySessionRef(cfg.AgyHome, "x"))
	if strings.HasPrefix(cfg.Session, agySessionPrefix) && sessionLogin(cfg.Session) == login {
		return LoginSession{cfg.Session, cfg.SessionMark}
	}
	return cfg.OtherSessions[login]
}

// agyTokens are the files agy keeps a connection's own sign-in in.
func agyTokens(home string) []string {
	dir := filepath.Join(home, "antigravity-cli")
	entries, _ := os.ReadDir(dir)
	var tokens []string
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), agyTokenFile) {
			continue
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			tokens = append(tokens, filepath.Join(dir, entry.Name()))
		}
	}
	return tokens
}

// AgySignedIn tells whether a connection with its own login has an account.
// The system login is agy's own business: see AgyStatus.
func AgySignedIn(conn Connection) bool {
	home := conn.AgyHome()
	return home != "" && len(agyTokens(home)) > 0
}

// AgyAccountOf is the address that signed in to a connection's own login, as
// agy said it then; "" when it is signed out, and for the system login.
func AgyAccountOf(conn Connection) string {
	if !AgySignedIn(conn) {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(conn.AgyHome(), agyAccountFile))
	if err != nil {
		return ""
	}
	var account struct{ Email string }
	_ = json.Unmarshal(data, &account)
	return account.Email
}

func saveAgyAccount(home, email string) {
	data, _ := json.Marshal(map[string]string{"email": email})
	if err := os.WriteFile(filepath.Join(home, agyAccountFile), data, 0o600); err != nil {
		platform.Devf("agy", "cannot note the account of %s: %v", filepath.Base(home), err)
	}
}

// prepareAgyHome creates a connection's folder. Nothing in it points to the
// user's own ~/.gemini, unlike the system login's (ensureAgyAppData).
func prepareAgyHome(home string) error {
	if err := os.MkdirAll(filepath.Join(home, "antigravity-cli"), 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(home, "config"), 0o700); err != nil {
		return err
	}
	markAgyMigrated(home)
	return nil
}

// agyCommand is agyProcess for a login: home is the connection's own folder,
// "" the system login.
func agyCommand(ctx context.Context, home, dir string, args ...string) (*exec.Cmd, error) {
	if home != "" {
		// Before the subcommand: it holds for each of them.
		args = append([]string{"--gemini_dir=" + home}, args...)
	}
	cmd, err := agyProcess(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	useAgyHome(cmd, home)
	return cmd, nil
}

// useAgyHome keeps an agy process of a connection with its own login off the
// keyring.
func useAgyHome(cmd *exec.Cmd, home string) {
	if home == "" {
		return
	}
	env := cmd.Env[:0:0]
	for _, pair := range cmd.Env {
		if name, _, _ := strings.Cut(pair, "="); name != agyFileTokens && name != "AGY_ADC_AUTH" {
			env = append(env, pair)
		}
	}
	cmd.Env = append(env, agyFileTokens+"=true")
}

var agyStatusLine = regexp.MustCompile(`(?m)^Signed in as (\S+@\S+?)(?: \(.*\))?\.?\s*$`)

// AgyStatus asks agy who is signed in with the connection's login.
func AgyStatus(ctx context.Context, conn Connection) (email string, signedIn bool, err error) {
	return agyStatus(ctx, conn.AgyHome())
}

func agyStatus(ctx context.Context, home string) (email string, signedIn bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd, err := agyCommand(ctx, home, os.TempDir(), "login", "--status")
	if err != nil {
		return "", false, err
	}
	var output outputBuffer
	cmd.Stdout, cmd.Stderr = &output, &output
	err = cmd.Run()
	if match := agyStatusLine.FindStringSubmatch(output.String()); match != nil {
		email = match[1]
	}
	var exit *exec.ExitError
	switch {
	case err == nil:
		return email, true, nil
	case ctx.Err() != nil:
		return "", false, ctx.Err()
	case errors.As(err, &exit) && strings.Contains(strings.ToLower(output.String()), "not signed in"):
		return "", false, nil
	}
	return "", false, fmt.Errorf("Antigravity CLI: %s", FirstLine(strings.TrimSpace(output.String())+" "+err.Error()))
}

// SignOutAgy signs a connection with its own login out of agy. The system
// login is the user's and stays signed in.
func SignOutAgy(ctx context.Context, conn Connection) error {
	home := conn.AgyHome()
	if home == "" || !AgySignedIn(conn) {
		return nil
	}
	forgetAgyLimits(home)
	var output []byte
	cmd, err := agyCommand(ctx, home, os.TempDir(), "logout")
	if err == nil {
		output, err = cmd.CombinedOutput()
	}
	// Whatever agy answered (it may be gone, or offline), no sign-in stays
	// in a folder nothing uses any more.
	for _, file := range agyTokens(home) {
		if removeErr := os.Remove(file); removeErr != nil && !os.IsNotExist(removeErr) {
			if err == nil {
				err = removeErr
			}
			return fmt.Errorf("Antigravity CLI could not sign out: %s", FirstLine(strings.TrimSpace(string(output))+" "+err.Error()))
		}
	}
	_ = os.Remove(filepath.Join(home, agyAccountFile))
	return nil
}

// AgySignInStep is what a sign-in waits for, as agy asks it.
type AgySignInStep struct {
	URL   string   // the page to sign in on; it gives a code
	Plans []string // the plans to choose from, once the code is accepted
}

// AgySignIn follows agy's own sign-in (agy login --no-browser): the page
// gives a code, which goes back to agy. The sign-in stays with agy.
type AgySignIn struct {
	Done  <-chan error
	mu    sync.Mutex
	input io.WriteCloser
}

func (signIn *AgySignIn) send(line string) error {
	signIn.mu.Lock()
	defer signIn.mu.Unlock()
	_, err := io.WriteString(signIn.input, line+"\n")
	if err != nil {
		return fmt.Errorf("The sign-in is no longer waiting: start it again")
	}
	return nil
}

// SubmitCode hands agy the code the sign-in page gave, or that page's whole
// address.
func (signIn *AgySignIn) SubmitCode(code string) error {
	code = strings.TrimSpace(code)
	if code == "" || len(code) > 4096 || strings.ContainsAny(code, "\r\n") {
		return fmt.Errorf("Enter the code from the sign-in page")
	}
	return signIn.send(code)
}

// ChoosePlan picks a plan of AgySignInStep.Plans, from 0.
func (signIn *AgySignIn) ChoosePlan(index int) error {
	return signIn.send(strconv.Itoa(index + 1))
}

var (
	agyLink       = regexp.MustCompile(`https://[^\s\x1b]+`)
	agyPlanLine   = regexp.MustCompile(`^\s+(\d+)\. (.+?)\s*$`)
	agyPlanPrompt = "Enter plan number"
)

// StartAgySignIn signs a connection with its own login in to Google. step
// is called each time agy needs something from the user.
func StartAgySignIn(ctx context.Context, conn Connection, step func(AgySignInStep)) (*AgySignIn, error) {
	home := conn.AgyHome()
	if home == "" {
		return nil, fmt.Errorf("The system agy login is agy's: run agy login in a terminal")
	}
	if err := prepareAgyHome(home); err != nil {
		return nil, err
	}
	if !AgySignedIn(conn) {
		// An agy that does not know the folder or the file would answer for
		// the system login here, and then sign the user out of it.
		if _, signedIn, err := agyStatus(ctx, home); err != nil {
			return nil, err
		} else if signedIn {
			return nil, errAgyTooOld
		}
	}
	cmd, err := agyCommand(ctx, home, os.TempDir(), "login", "--no-browser")
	if err != nil {
		return nil, err
	}
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		input.Close()
		return nil, err
	}
	done := make(chan error, 1)
	signIn := &AgySignIn{Done: done, input: input}
	go func() {
		defer input.Close()
		email, problem := signIn.follow(output, step)
		err := cmd.Wait()
		switch {
		case ctx.Err() != nil:
			err = ctx.Err()
		case err != nil && problem != "":
			err = errors.New(problem)
		case err != nil:
			err = fmt.Errorf("Antigravity CLI sign-in did not complete: %w", err)
		case !AgySignedIn(conn):
			err = errAgyTooOld
		default:
			saveAgyAccount(home, email)
			forgetAgyLimits(home)
		}
		done <- err
		close(done)
	}()
	return signIn, nil
}

// follow reads agy's side of a sign-in: the link, the plans when there are
// several, then the account or what went wrong. Its questions end without a
// line break, so it reads what has come rather than whole lines.
func (signIn *AgySignIn) follow(output io.Reader, step func(AgySignInStep)) (email, problem string) {
	var plans []string
	var pending string
	line := func(text string) {
		if link := agyLink.FindString(text); link != "" && agyAuthorizationURL(link) {
			step(AgySignInStep{URL: link})
			return
		}
		if match := agyPlanLine.FindStringSubmatch(text); match != nil {
			plans = append(plans, match[2])
			return
		}
		if at := strings.LastIndex(text, "Signed in as "); at >= 0 {
			if match := agyStatusLine.FindStringSubmatch(text[at:]); match != nil {
				email = match[1]
			}
			return
		}
		if at := strings.LastIndex(text, "Error: "); at >= 0 {
			problem = strings.TrimSpace(text[at+len("Error: "):])
		}
	}
	buffer := make([]byte, 4096)
	for {
		n, err := output.Read(buffer)
		pending += string(buffer[:n])
		for {
			text, rest, found := strings.Cut(pending, "\n")
			if !found {
				break
			}
			line(strings.TrimRight(text, "\r"))
			pending = rest
		}
		if strings.Contains(pending, agyPlanPrompt) && len(plans) > 0 {
			if len(plans) == 1 {
				_ = signIn.ChoosePlan(0)
			} else {
				step(AgySignInStep{Plans: plans})
			}
			plans, pending = nil, ""
		}
		if len(pending) > 64<<10 {
			pending = ""
		}
		if err != nil {
			line(pending)
			return email, problem
		}
	}
}

func agyAuthorizationURL(link string) bool {
	parsed, err := url.Parse(link)
	return err == nil && parsed.Scheme == "https" && parsed.User == nil && parsed.Host == "accounts.google.com"
}
