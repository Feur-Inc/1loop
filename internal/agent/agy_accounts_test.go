// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// agyWithAccounts puts testdata/fake_agy.py on the PATH as agy, with "carol"
// signed in to the system login, in its keyring.
func agyWithAccounts(t *testing.T) (keyring string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX script")
	}
	script, err := os.ReadFile(filepath.Join("testdata", "fake_agy.py"))
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "agy"), script, 0o755); err != nil {
		t.Fatal(err)
	}
	keyring = filepath.Join(bin, "keyring")
	if err := os.WriteFile(keyring, []byte("carol"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAKE_AGY_KEYRING", keyring)
	t.Setenv("ONELOOP_FLATPAK", "")
	t.Setenv("ONELOOP_PROJECT_LAUNCHER", "")
	resetAgyLimitsCache(t)
	return keyring
}

func ownAgy(id string) Connection {
	return Connection{ID: id, Name: id, Provider: "antigravity", AgyLogin: AgyOwnLogin, Enabled: true, AllModels: true}
}

// agySignIn signs a connection in with the code the page gives and, when
// asked, the plan.
func agySignIn(t *testing.T, conn Connection, code string, plan int) (plans []string, err error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	steps := make(chan AgySignInStep, 4)
	signIn, err := StartAgySignIn(ctx, conn, func(step AgySignInStep) { steps <- step })
	if err != nil {
		return nil, err
	}
	for {
		select {
		case step := <-steps:
			if step.URL != "" {
				if err := signIn.SubmitCode(" " + code + "\n"); err != nil {
					t.Fatal(err)
				}
				continue
			}
			plans = step.Plans
			if err := signIn.ChoosePlan(plan); err != nil {
				t.Fatal(err)
			}
		case err := <-signIn.Done:
			return plans, err
		}
	}
}

func keyringAccount(t *testing.T, keyring string) string {
	t.Helper()
	data, _ := os.ReadFile(keyring)
	return string(data)
}

func TestAgyHomePerConnection(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	system, own := Connection{ID: "a1", Provider: "antigravity"}, ownAgy("b2")
	if system.AgyHome() != "" || own.AgyHome() != filepath.Join(AgyAccountsDir(), "b2") {
		t.Fatalf("folders: system %q, own %q", system.AgyHome(), own.AgyHome())
	}
	if ownAgy("../x").AgyHome() != "" || (Connection{ID: "c3", Provider: "claudecode", AgyLogin: AgyOwnLogin}).AgyHome() != "" {
		t.Error("a folder outside 1loop's, or of another provider")
	}
	if own.Config("/w").AgyHome != own.AgyHome() || ResumeStoredConfig(own.Config("/w")).AgyHome != own.AgyHome() {
		t.Error("a run does not get its connection's folder")
	}
	if got := ResumeConfig(system.Config("/w"), ModelChoice{Connection: own, ID: "m"}, "", ""); got.AgyHome != own.AgyHome() {
		t.Error("going on with the other account keeps the folder of the first")
	}
	for _, test := range []struct {
		name     string
		existing []Connection
		want     string
	}{{"first", nil, ""}, {"second", []Connection{system}, AgyOwnLogin}, {"the system login is free", []Connection{own}, ""}, {"itself", []Connection{{ID: "new", Provider: "antigravity"}}, ""}} {
		conn := Connection{ID: "new", Provider: "antigravity", ClaudeLogin: ClaudeOwnLogin}
		conn.SetNewLogin(test.existing)
		if conn.AgyLogin != test.want || conn.ClaudeLogin != "" {
			t.Errorf("%s: login %q, want %q", test.name, conn.AgyLogin, test.want)
		}
	}
}

// Two accounts and the system login side by side: each connection sees its
// own models and limits, and the system login is never touched.
func TestAgyAccountsStaySeparate(t *testing.T) {
	keyring := agyWithAccounts(t)
	t.Setenv("AGY_ADC_AUTH", "true") // would sign every agy in to one Google Cloud account
	backend, ctx := &App{}, context.Background()
	system, alice, bob := Connection{ID: "sys", Provider: "antigravity"}, ownAgy("a"), ownAgy("b")

	for _, run := range []func() error{
		func() error { _, err := backend.ConnectionModels(ctx, alice, ""); return err },
		func() error { _, err := backend.ConnectionLimits(ctx, alice, ""); return err },
		func() error { _, err := agyIsolatedArgs(alice.AgyHome(), agyProfileLocal); return err },
	} {
		if err := run(); err != errAgySignedOut {
			t.Errorf("signed out, got %v", err)
		}
	}
	for name, conn := range map[string]Connection{"alice": alice, "bob": bob} {
		if plans, err := agySignIn(t, conn, "code-"+name, 0); err != nil || plans != nil {
			t.Fatalf("sign-in of %s: plans %v, %v", name, plans, err)
		}
	}
	for _, test := range []struct {
		conn  Connection
		name  string
		email string
		left  float64
	}{{system, "carol", "", 10}, {alice, "alice", "alice@example.com", 90}, {bob, "bob", "bob@example.com", 40}} {
		models, err := backend.ConnectionModels(ctx, test.conn, "")
		if err != nil || len(models) != 2 || models[1].ID != "only-"+test.name || models[0].Account != test.email {
			t.Errorf("%s: models %+v, %v", test.name, models, err)
		}
		for range 2 { // the second time from what was read
			limits, err := backend.ConnectionLimits(ctx, test.conn, "")
			if err != nil || len(limits.Windows) != 1 || int(limits.Windows[0].Remaining()+.5) != int(test.left) {
				t.Errorf("%s: limits %+v, %v", test.name, limits, err)
			}
		}
		if email, signedIn, err := AgyStatus(ctx, test.conn); email != test.name+"@example.com" || !signedIn || err != nil {
			t.Errorf("%s: status %q %v %v", test.name, email, signedIn, err)
		}
		if got := AgyAccountOf(test.conn); got != test.email {
			t.Errorf("%s: account %q", test.name, got)
		}
	}
	if got := keyringAccount(t, keyring); got != "carol" {
		t.Errorf("the system login became %q", got)
	}

	// Signing out: that account only, and never the system one.
	for _, conn := range []Connection{alice, system} {
		if err := SignOutAgy(ctx, conn); err != nil {
			t.Fatal(err)
		}
	}
	if AgySignedIn(alice) || AgyAccountOf(alice) != "" || !AgySignedIn(bob) || keyringAccount(t, keyring) != "carol" {
		t.Error("signing one account out changed another")
	}
	if _, err := backend.ConnectionLimits(ctx, alice, ""); err != errAgySignedOut {
		t.Errorf("limits of a signed-out account: %v", err)
	}
	t.Setenv("PATH", t.TempDir()) // agy is gone: its sign-in must not stay
	if err := SignOutAgy(ctx, bob); err != nil || AgySignedIn(bob) {
		t.Errorf("without agy: %v, signed in %v", err, AgySignedIn(bob))
	}
}

func TestAgySignInPlansAndRefusal(t *testing.T) {
	agyWithAccounts(t)
	conn := ownAgy("a")
	if _, err := agySignIn(t, conn, "nonsense", 0); err == nil || err.Error() != "the authorization code is not valid" {
		t.Errorf("a wrong code: %v", err)
	}
	if AgySignedIn(conn) {
		t.Error("signed in with a wrong code")
	}
	plans, err := agySignIn(t, conn, "code-team", 1)
	if err != nil || strings.Join(plans, ",") != "Google AI Pro,Team plan" || AgyAccountOf(conn) != "team@example.com" {
		t.Errorf("several plans: %v, %v, %q", plans, err, AgyAccountOf(conn))
	}
	if _, err := agySignIn(t, conn, "code-bob", 0); err != nil || AgyAccountOf(conn) != "bob@example.com" {
		t.Errorf("another account on the same connection: %v, %q", err, AgyAccountOf(conn))
	}
	if _, err := StartAgySignIn(context.Background(), Connection{ID: "s", Provider: "antigravity"}, nil); err == nil {
		t.Error("the system login was signed in from here")
	}
}

// An agy that knows no second place for a sign-in would replace the user's
// own: it is asked first, and nothing is started.
func TestAgyTooOldForASecondAccount(t *testing.T) {
	keyring := agyWithAccounts(t)
	t.Setenv("FAKE_AGY_OLD", "1")
	if _, err := agySignIn(t, ownAgy("a"), "code-alice", 0); err != errAgyTooOld {
		t.Errorf("got %v", err)
	}
	if got := keyringAccount(t, keyring); got != "carol" {
		t.Errorf("the system login became %q", got)
	}
}

// A chat that goes from one account to the other and back: each resumes its
// own conversation and is told what the other did.
func TestAgyChatMovesBetweenAccounts(t *testing.T) {
	agyWithAccounts(t)
	backend := &App{Approvals: map[string]chan ApprovalAnswer{}}
	conns := map[string]Connection{"alice": ownAgy("a"), "bob": ownAgy("b"), "carol": {ID: "sys", Provider: "antigravity"}}
	for _, name := range []string{"alice", "bob"} {
		if _, err := agySignIn(t, conns[name], "code-"+name, 0); err != nil {
			t.Fatal(err)
		}
	}
	workspace := t.TempDir()
	var chat Config
	var items []ChatItem
	var history []Message
	turn := func(name, question string) (session string) {
		t.Helper()
		cfg := conns[name].Config(workspace)
		cfg.InheritSession(chat)
		cfg.Recall = func(context.Context) ([]ChatItem, error) { return items, nil }
		items = append(items, ChatItem{Kind: "user", Text: question})
		history = append(history, Message{Role: "user", Content: question})
		answer := ""
		err := backend.runAntigravity(context.Background(), cfg, history, Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}, func(kind string, value any) {
			switch kind {
			case "delta":
				answer += value.(string)
			case "session":
				cfg.SetClaudeSession(value.(string))
			case "session_synced":
				items = append(items, ChatItem{Kind: "assistant", Text: answer})
				cfg.SyncClaudeSession(value.(string), len(items))
			}
		})
		if err != nil || answer != "answer of "+name {
			t.Fatalf("%s: %q, %v", name, answer, err)
		}
		history = append(history, Message{Role: "assistant", Content: answer})
		chat = cfg
		return HarnessSession(cfg)
	}
	said := func(name, session string) string {
		home := conns[name].AgyHome()
		if home == "" {
			home, _ = agyGeminiDir()
		}
		data, err := os.ReadFile(filepath.Join(home, "antigravity-cli", "conversations", session))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	first := turn("alice", "one")
	second := turn("bob", "two")
	if first == second || second == "" {
		t.Fatalf("sessions %q and %q", first, second)
	}
	if again := turn("alice", "three"); again != first {
		t.Errorf("alice went on in %q, not in %q", again, first)
	}
	if got := said("alice", first); !strings.Contains(got, "two") || !strings.Contains(got, "answer of bob") {
		t.Errorf("alice was not told what bob did: %s", got)
	}
	system := turn("carol", "four")
	if again := turn("bob", "five"); again != second {
		t.Errorf("bob went on in %q, not in %q", again, second)
	}
	if got := said("bob", second); !strings.Contains(got, "answer of carol") || !strings.Contains(got, "three") || strings.Count(got, "answer of bob") != 0 {
		t.Errorf("bob was not told exactly what he missed: %s", got)
	}
	if again := turn("carol", "six"); again != system {
		t.Errorf("the system login went on in %q, not in %q", again, system)
	}
}
