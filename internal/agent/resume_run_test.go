// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakePlan is a set of accounts of one provider, each with its own usage
// limit, and a host that keeps the chat as the desktop and the server do.
type fakePlan struct {
	t        *testing.T
	mu       sync.Mutex
	accounts map[string]*fakeAccount
	served   []string // "account/model/effort" of each answer, in order
	refused  int
	notes    []string
	waits    int
	chat     Config
	history  []Message
	items    []ChatItem
	server   *httptest.Server
	policy   AutoResume
	backend  *App
	answer   func(w http.ResponseWriter, account string)
}

type fakeAccount struct {
	until   time.Time // at its limit till then
	left    float64   // what its usage says otherwise
	models  []string
	efforts []string
	broken  bool // refuses its key
	out     bool // signed out
	silent  bool // its usage cannot be read
}

func newFakePlan(t *testing.T, policy AutoResume, accounts map[string]*fakeAccount) *fakePlan {
	t.Helper()
	fastRetries(t)
	hold, tick, back, home, recheck, brief := leastHold, resumeTick, limitBackoff, homeCheckEvery, resumeRecheck, briefLimit
	leastHold, resumeTick, limitBackoff, homeCheckEvery, briefLimit = time.Millisecond, 5*time.Millisecond, time.Millisecond, 20*time.Millisecond, 0
	t.Cleanup(func() {
		leastHold, resumeTick, limitBackoff, homeCheckEvery, resumeRecheck, briefLimit = hold, tick, back, home, recheck, brief
	})
	plan := &fakePlan{t: t, accounts: accounts, policy: policy, backend: &App{}}
	plan.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.Split(r.URL.Path, "/")[1]
		var body struct {
			Model  string `json:"model"`
			Effort string `json:"reasoning_effort"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		plan.mu.Lock()
		account := plan.accounts[id]
		limited, broken := time.Now().Before(account.until), account.broken
		if limited {
			plan.refused++
		} else if !broken {
			plan.served = append(plan.served, id+"/"+body.Model+"/"+body.Effort)
		}
		plan.mu.Unlock()
		switch {
		case broken:
			http.Error(w, `{"error":{"message":"bad key"}}`, http.StatusUnauthorized)
		case limited:
			w.WriteHeader(http.StatusTooManyRequests)
			// In the past: the test's clock is finer than the provider's seconds.
			fmt.Fprintf(w, `{"error":{"type":"usage_limit_reached","message":"limit","resets_at":%d}}`, account.until.Unix())
		case plan.answer != nil:
			plan.answer(w, id)
		default:
			streamAnswer(w, "from "+id)
		}
	}))
	t.Cleanup(plan.server.Close)
	return plan
}

func (plan *fakePlan) config(id, model, effort string) Config {
	cfg := Config{Provider: "compatible", ConnectionID: id, ConnectionName: "Account " + id, BaseURL: plan.server.URL + "/" + id + "/v1",
		Model: model, Effort: effort, Workspace: plan.t.TempDir(), ContextKey: "chat", Cache: plan.chat.Cache, Home: plan.chat.Home,
		Session: plan.chat.Session, SessionMark: plan.chat.SessionMark, OtherSessions: plan.chat.OtherSessions}
	if cfg.Cache == nil {
		cfg.Cache = &ContextCache{}
	}
	policy := plan.policy
	cfg.AutoResume = &policy
	cfg.ResumeModel = func(_ context.Context, step ResumeStep) (Config, error) {
		plan.mu.Lock()
		defer plan.mu.Unlock()
		account := plan.accounts[step.ConnectionID]
		if account == nil || account.models != nil && !slices.Contains(account.models, step.Model) {
			return Config{}, errors.New("the selected model is no longer available")
		}
		effort := "medium"
		if account.efforts == nil || slices.Contains(account.efforts, step.Effort) {
			effort = step.Effort
		}
		return plan.config(step.ConnectionID, step.Model, effort), nil
	}
	cfg.ResumeSwitched = func(_ context.Context, next Config) error {
		plan.mu.Lock()
		defer plan.mu.Unlock()
		plan.chat = ResumeStoredConfig(next)
		plan.chat.ConnectionID, plan.chat.Cache = next.ConnectionID, next.Cache
		return nil
	}
	cfg.ResumeLimits = func(_ context.Context, id string) (AccountLimits, error) {
		plan.mu.Lock()
		defer plan.mu.Unlock()
		account := plan.accounts[id]
		switch {
		case account.out:
			return AccountLimits{}, errClaudeSignedOut
		case account.silent:
			return AccountLimits{}, errors.New("unreadable")
		case time.Now().Before(account.until):
			return AccountLimits{Windows: []AccountLimitWindow{NewAccountLimitWindow("5h", 0, account.until)}}, nil
		}
		return AccountLimits{Windows: []AccountLimitWindow{NewAccountLimitWindow("5h", account.left, time.Now().Add(time.Hour))}}, nil
	}
	cfg.Recall = func(context.Context) ([]ChatItem, error) {
		plan.mu.Lock()
		defer plan.mu.Unlock()
		return append([]ChatItem(nil), plan.items...), nil
	}
	return cfg
}

// say sends a message in the chat, as a host does.
func (plan *fakePlan) say(text string) error {
	plan.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	plan.history = append(plan.history, Message{Role: "user", Content: text})
	cfg := plan.config(plan.chat.ConnectionID, plan.chat.Model, plan.chat.Effort)
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	return plan.backend.Run(ctx, cfg, append([]Message(nil), plan.history...), inbox, func(kind string, value any) {
		plan.mu.Lock()
		defer plan.mu.Unlock()
		switch kind {
		case "history":
			plan.history = append([]Message(nil), value.([]Message)...)
		case "wait_note":
			item := value.(ChatItem)
			plan.items = append(plan.items, item)
			plan.notes = append(plan.notes, item.Text)
			if item.Until != 0 {
				plan.waits++
			}
		case "context_note":
			plan.notes = append(plan.notes, value.(string))
		}
	})
}

func (plan *fakePlan) limit(id string, wait time.Duration) {
	plan.mu.Lock()
	defer plan.mu.Unlock()
	plan.accounts[id].until = time.Now().Add(wait)
}

func (plan *fakePlan) wantServed(want ...string) {
	plan.t.Helper()
	plan.mu.Lock()
	defer plan.mu.Unlock()
	if !slices.Equal(plan.served, want) {
		plan.t.Fatalf("answered by %q, want %q\nnotes: %q", plan.served, want, plan.notes)
	}
}

func waitPolicy(plan ResumePlan, models ...ResumeStep) AutoResume {
	return AutoResume{Enabled: true, Steps: append(models, ResumeStep{Action: "wait"}), Plan: &plan}
}

// One wait is every wait: the hundredth limit of a run is waited out like
// the first, whatever the model.
func TestResumeWaitsEveryTime(t *testing.T) {
	plan := newFakePlan(t, waitPolicy(ResumePlan{}), map[string]*fakeAccount{"a": {left: 50, silent: true}})
	plan.chat = Config{ConnectionID: "a", Model: "m", Effort: "high"}
	refusals := 0
	inner := plan.server.Config.Handler
	plan.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if refusals++; refusals <= 100 {
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprintf(w, `{"error":{"type":"usage_limit_reached","resets_at":%d}}`, time.Now().Add(-time.Second).Unix())
			return
		}
		inner.ServeHTTP(w, r)
	})
	maxed := limitBackoff
	limitBackoff = time.Microsecond
	defer func() { limitBackoff = maxed }()
	if err := plan.say("go"); err != nil {
		t.Fatalf("after %d limits: %v", refusals, err)
	}
	if refusals != 101 {
		t.Fatalf("%d requests, want 100 refused and one answered", refusals)
	}
	asked := 0
	for _, message := range plan.history {
		if message.Internal && strings.HasPrefix(message.Content, resumeText) {
			asked++
		}
	}
	if asked != 1 {
		t.Errorf("the model is asked %d times to go on, want once", asked)
	}
	plan.wantServed("a/m/high")
}

// With two accounts, the second takes over with the same model and effort,
// and the first takes over again when it reset while the second was used up,
// in the same run. The next message goes back to the chat's own account.
func TestResumeAccountsTakeOver(t *testing.T) {
	plan := newFakePlan(t, waitPolicy(ResumePlan{Accounts: []string{"a", "b"}}), map[string]*fakeAccount{"a": {left: 80}, "b": {left: 80}})
	plan.chat = Config{ConnectionID: "a", Model: "m", Effort: "xhigh"}
	plan.limit("a", 400*time.Millisecond)
	if err := plan.say("one"); err != nil {
		t.Fatal(err)
	}
	plan.wantServed("b/m/xhigh")
	if plan.waits != 0 {
		t.Fatalf("waited although the other account had usage: %q", plan.notes)
	}
	// Still away: a second message stays there, and nothing asks a.
	before := plan.refused
	if err := plan.say("two"); err != nil {
		t.Fatal(err)
	}
	plan.wantServed("b/m/xhigh", "b/m/xhigh")
	if plan.refused != before {
		t.Error("an account known to be at its limit was asked again")
	}
	// b is used up after a's reset: back to a at once.
	time.Sleep(420 * time.Millisecond)
	plan.limit("b", time.Hour)
	if err := plan.say("three"); err != nil {
		t.Fatal(err)
	}
	plan.wantServed("b/m/xhigh", "b/m/xhigh", "a/m/xhigh")
	if plan.chat.ConnectionID != "a" || plan.chat.Home != nil {
		t.Errorf("the chat is on %q with home %+v", plan.chat.ConnectionID, plan.chat.Home)
	}
	if notes := strings.Join(plan.notes, "\n"); !strings.Contains(notes, "Usage limit reached on Account a. Going on with Account b: same model, same reasoning.") || !strings.Contains(notes, "Back on Account a: it has usage again.") {
		t.Errorf("notes: %q", plan.notes)
	}
}

// Both at their limit: the wait is for the first that comes back.
func TestResumeWaitsForTheFirstAccountBack(t *testing.T) {
	plan := newFakePlan(t, waitPolicy(ResumePlan{Accounts: []string{"a", "b"}}), map[string]*fakeAccount{"a": {left: 80}, "b": {left: 80}})
	brief := plan.accounts
	brief["a"].until, brief["b"].until = time.Now().Add(time.Hour), time.Now().Add(3*time.Minute)
	plan.chat = Config{ConnectionID: "a", Model: "m"}
	go func() { // b's limit is lifted before its time, and a recheck sees it
		time.Sleep(150 * time.Millisecond)
		plan.limit("b", 0)
	}()
	resumeRecheck = 30 * time.Millisecond
	if err := plan.say("go"); err != nil {
		t.Fatal(err)
	}
	plan.wantServed("b/m/")
	if plan.waits != 1 || !strings.Contains(plan.notes[0], "Rate limit reached on m (2 accounts). Waiting 3 min before continuing.") {
		t.Errorf("notes: %q", plan.notes)
	}
}

// Accounts that share the work: a new chat goes to the one with the most
// left, a chat at work stays where its cache is, and a limit goes to the one
// with the most left too.
func TestResumeSharesAccounts(t *testing.T) {
	accounts := map[string]*fakeAccount{"a": {left: 20}, "b": {left: 90}, "c": {left: 60}}
	plan := newFakePlan(t, waitPolicy(ResumePlan{Accounts: []string{"a", "b", "c"}, Share: true}), accounts)
	plan.chat = Config{ConnectionID: "a", Model: "m", Effort: "low"}
	if err := plan.say("one"); err != nil {
		t.Fatal(err)
	}
	plan.wantServed("b/m/low")
	accounts["b"].left = 10
	if err := plan.say("two"); err != nil {
		t.Fatal(err)
	}
	plan.wantServed("b/m/low", "b/m/low")
	plan.limit("b", time.Hour)
	if err := plan.say("three"); err != nil {
		t.Fatal(err)
	}
	plan.wantServed("b/m/low", "b/m/low", "c/m/low")
	if plan.chat.Home != nil {
		t.Errorf("accounts that share have no home: %+v", plan.chat.Home)
	}
}

// An account changes before it is empty when the user asks so, and is not
// left while the others have no more.
func TestResumeChangesAccountEarly(t *testing.T) {
	accounts := map[string]*fakeAccount{"a": {left: 8}, "b": {left: 50}}
	plan := newFakePlan(t, waitPolicy(ResumePlan{Accounts: []string{"a", "b"}, Early: 10}), accounts)
	plan.chat = Config{ConnectionID: "a", Model: "m"}
	if err := plan.say("one"); err != nil {
		t.Fatal(err)
	}
	plan.wantServed("b/m/")
	accounts["b"].left = 5
	if err := plan.say("two"); err != nil {
		t.Fatal(err)
	}
	plan.wantServed("b/m/", "b/m/")
	accounts["a"].left = 100
	if err := plan.say("three"); err != nil {
		t.Fatal(err)
	}
	plan.wantServed("b/m/", "b/m/", "a/m/")
}

// Only an account that offers exactly the same model and effort, is listed,
// signed in and works takes over.
func TestResumeSkipsAccountsThatCannot(t *testing.T) {
	accounts := map[string]*fakeAccount{"a": {left: 50}, "other": {left: 50, models: []string{"x"}}, "effort": {left: 50, efforts: []string{"low"}},
		"out": {left: 50, out: true}, "broken": {left: 50, broken: true}, "unlisted": {left: 100}, "good": {left: 50}}
	plan := newFakePlan(t, waitPolicy(ResumePlan{Accounts: []string{"a", "gone", "other", "effort", "out", "broken", "good"}}), accounts)
	plan.chat = Config{ConnectionID: "a", Model: "m", Effort: "high"}
	plan.limit("a", time.Hour)
	if err := plan.say("go"); err != nil {
		t.Fatal(err)
	}
	plan.wantServed("good/m/high")
	if !strings.Contains(strings.Join(plan.notes, "\n"), "Account broken could not go on: ") {
		t.Errorf("notes: %q", plan.notes)
	}

	plan = newFakePlan(t, AutoResume{Enabled: true, Plan: &ResumePlan{Accounts: []string{"b", "c"}}}, map[string]*fakeAccount{"a": {}, "b": {left: 90}, "c": {left: 90}})
	plan.chat = Config{ConnectionID: "a", Model: "m"}
	plan.limit("a", time.Hour)
	var limit *RateLimitError
	if err := plan.say("go"); !errors.As(err, &limit) {
		t.Fatalf("a chat on an account that is not listed: %v", err)
	}
	plan.wantServed()
}

// Another model comes after the accounts, and gives the work back between
// two steps once the chat's own model has usage again.
func TestResumeOtherModelGivesBack(t *testing.T) {
	t.Run("at its reset", func(t *testing.T) { testOtherModelGivesBack(t, false) })
	t.Run("before its reset", func(t *testing.T) { testOtherModelGivesBack(t, true) })
}

func testOtherModelGivesBack(t *testing.T, early bool) {
	other := ResumeStep{Action: "switch", ConnectionID: "z", Model: "other", Effort: "low", Handoff: "as_is"}
	plan := newFakePlan(t, waitPolicy(ResumePlan{Accounts: []string{"a", "b"}}, other), map[string]*fakeAccount{"a": {left: 80}, "b": {left: 80}, "z": {left: 80}})
	plan.chat = Config{ConnectionID: "a", Model: "m", Effort: "high"}
	plan.limit("a", 700*time.Millisecond)
	plan.limit("b", time.Hour)
	reset := plan.accounts["a"].until
	if early { // the provider lifts a limit announced for later
		resumeRecheck = 50 * time.Millisecond
		plan.limit("a", time.Hour)
	}
	steps := 0
	plan.answer = func(w http.ResponseWriter, account string) {
		if account != "z" {
			streamAnswer(w, "done by "+account)
			return
		}
		if steps++; steps == 2 { // a resets while the other model works
			if early {
				plan.limit("a", 0)
			}
			time.Sleep(time.Until(reset) + 200*time.Millisecond)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c%d\",\"function\":{\"name\":\"list_directory\",\"arguments\":\"{\\\"path\\\":\\\".\\\"}\"}}]}}]}\n\n", steps)
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
	}
	if err := plan.say("go"); err != nil {
		t.Fatal(err)
	}
	if last := plan.served[len(plan.served)-1]; last != "a/m/high" || plan.served[0] != "z/other/low" || len(plan.served) != 3 {
		t.Fatalf("answered by %q\nnotes %q", plan.served, plan.notes)
	}
	if plan.chat.ConnectionID != "a" || plan.chat.Model != "m" || plan.chat.Effort != "high" || plan.chat.Home != nil {
		t.Errorf("the chat is left on %+v", plan.chat)
	}
}

// Patience waits for the model rather than change it; the longest wait stops
// the run instead.
func TestResumePatienceAndLongestWait(t *testing.T) {
	other := ResumeStep{Action: "switch", ConnectionID: "z", Model: "other", Handoff: "as_is"}
	accounts := func(reset time.Duration) map[string]*fakeAccount {
		return map[string]*fakeAccount{"a": {left: 80, until: time.Now().Add(reset)}, "z": {left: 80}}
	}
	plan := newFakePlan(t, waitPolicy(ResumePlan{Patience: 60}, other), accounts(3*time.Hour))
	plan.chat = Config{ConnectionID: "a", Model: "m"}
	if err := plan.say("go"); err != nil {
		t.Fatal(err)
	}
	plan.wantServed("z/other/")

	plan = newFakePlan(t, waitPolicy(ResumePlan{Patience: 60}, other), accounts(30*time.Minute))
	plan.chat = Config{ConnectionID: "a", Model: "m"}
	resumeRecheck = 30 * time.Millisecond
	time.AfterFunc(200*time.Millisecond, func() { plan.limit("a", 0) })
	if err := plan.say("go"); err != nil {
		t.Fatal(err)
	}
	plan.wantServed("a/m/")

	plan = newFakePlan(t, waitPolicy(ResumePlan{MaxWait: 60}), accounts(3*time.Hour))
	plan.chat = Config{ConnectionID: "a", Model: "m"}
	var limit *RateLimitError
	if err := plan.say("go"); !errors.As(err, &limit) {
		t.Fatalf("a wait longer than allowed: %v", err)
	}
	if len(plan.notes) != 1 || !strings.HasPrefix(plan.notes[0], "Usage comes back in 3 h, longer than your longest wait (1 h)") {
		t.Errorf("notes: %q", plan.notes)
	}
}

// A model or account the user chose since a limit moved the chat is kept.
func TestResumeHomeEndsWithTheUsersChoice(t *testing.T) {
	home := &ResumeHome{ConnectionID: "a", Model: "m", At: "b", AtModel: "m"}
	if homeOf(Config{ConnectionID: "b", Model: "m", Home: home}) == nil {
		t.Error("the home is lost")
	}
	if homeOf(Config{ConnectionID: "c", Model: "m", Home: home}) != nil || homeOf(Config{ConnectionID: "b", Model: "x", Home: home}) != nil {
		t.Error("a choice of the user is undone")
	}
}

// A limit of a minute or two is waited out where it is: another account would
// read the whole conversation again.
func TestResumeWaitsOutABriefLimit(t *testing.T) {
	plan := newFakePlan(t, waitPolicy(ResumePlan{Accounts: []string{"a", "b"}}), map[string]*fakeAccount{"a": {left: 80}, "b": {left: 80}})
	briefLimit = 2 * time.Minute
	plan.chat = Config{ConnectionID: "a", Model: "m"}
	plan.limit("a", 300*time.Millisecond)
	if err := plan.say("go"); err != nil {
		t.Fatal(err)
	}
	plan.wantServed("a/m/")
}

// Holds: a refusal right after a reset waits longer each time, and one
// without a reset time is tried again later, never given up.
func TestLimitHoldsBackOff(t *testing.T) {
	var holds limitHolds
	now := time.Now()
	if got := holds.refuse("k", now.Add(time.Hour), now); !got.Equal(now.Add(time.Hour).Round(0)) {
		t.Fatalf("a known reset: %v", got.Sub(now))
	}
	last := time.Duration(0)
	for i := range 12 {
		now = holds.until("k", now).Add(time.Second)
		wait := holds.refuse("k", now, now).Sub(now)
		if wait < last || wait > maxLimitBackoff || i == 0 && wait != limitBackoff {
			t.Fatalf("refusal %d waits %v after %v", i, wait, last)
		}
		last = wait
	}
	if last != maxLimitBackoff {
		t.Errorf("it never reaches %v: %v", maxLimitBackoff, last)
	}
	if got := holds.refuse("unknown", time.Time{}, now).Sub(now.Round(0)); got != unknownReset {
		t.Errorf("without a reset time: %v", got)
	}
}

// What an older 1loop saved or sends still means something, and keeps the
// accounts it does not know.
func TestAutoResumeUpgrade(t *testing.T) {
	wait, other := ResumeStep{Action: "wait"}, ResumeStep{Action: "switch", ConnectionID: "z", Model: "other", Handoff: "as_is"}
	got := AutoResume{Enabled: true, Steps: []ResumeStep{wait, wait, wait, wait}}.Upgrade(nil)
	if !got.Enabled || !slices.Equal(got.Steps, []ResumeStep{wait}) || got.Plan == nil || got.Plan.Patience != 0 {
		t.Errorf("only waits: %+v", got)
	}
	got = AutoResume{Steps: []ResumeStep{wait, other, wait, other}}.Upgrade(nil)
	if got.Enabled || !slices.Equal(got.Steps, []ResumeStep{other, wait}) || got.Plan.Patience != 300 {
		t.Errorf("a wait first: %+v %+v", got, got.Plan)
	}
	current := waitPolicy(ResumePlan{Accounts: []string{"a", "b"}, Share: true})
	got = AutoResume{Enabled: true, Steps: []ResumeStep{other}}.Upgrade(&current)
	if got.Waits() || !got.Plan.Share || len(got.Plan.Accounts) != 2 {
		t.Errorf("an older client: %+v %+v", got, got.Plan)
	}
	var none *AutoResume
	if on := none.Turned(true); !on.Enabled || !on.Waits() || on.Validate() != nil {
		t.Errorf("turned on before any choice: %+v", on)
	}
	if (AutoResume{Enabled: true, Plan: &ResumePlan{Accounts: []string{"a"}}}).Validate() == nil {
		t.Error("one account alone is nothing to do")
	}
	accepted, err := (AutoResume{Enabled: true, Steps: []ResumeStep{wait}, Plan: &ResumePlan{Accounts: []string{"a", "gone", "b"}}}).Accept(nil, []Connection{{ID: "a"}, {ID: "b"}}, nil)
	if err != nil || !slices.Equal(accepted.Plan.Accounts, []string{"a", "b"}) {
		t.Errorf("a removed account: %+v %v", accepted.Plan, err)
	}
}

// Notes that name the user's accounts never reach a model.
func TestAccountNotesStayPrivate(t *testing.T) {
	items := []ChatItem{{Kind: "note", Text: "Going on with secret@example.test", Private: true}, {Kind: "note", Text: "Context compacted"}}
	if text := itemsText(items); strings.Contains(text, "secret") || !strings.Contains(text, "compacted") {
		t.Errorf("sent to a model: %q", text)
	}
}

// A chat that changes Claude account goes on in the same session, whole, and
// brings it back with what the other account added.
func TestResumeCarriesClaudeSession(t *testing.T) {
	dir := fakeClaude(t, `    printf '%s %s\n' "$CLAUDE_CONFIG_DIR" "$*" >> "$(dirname "$0")/runs"
    folder="$CLAUDE_CONFIG_DIR/projects/-work"; mkdir -p "$folder"
    printf '{"entry":"%s"}\n' "$(basename "$CLAUDE_CONFIG_DIR")" >> "$folder/s1.jsonl"
    printf '%s\n' '{"type":"system","subtype":"init","session_id":"s1","apiKeySource":"none"}'
    if [ -e "$(dirname "$0")/limit-$(basename "$CLAUDE_CONFIG_DIR")" ]; then
    printf '%s\n' '{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":4102444800}}'
    printf '%s\n' '{"type":"result","subtype":"error","is_error":true,"result":"limit","session_id":"s1"}'
    else
    printf '%s\n' '{"type":"assistant","message":{"id":"m1","model":"x","content":[{"type":"text","text":"done"}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"done","session_id":"s1"}'
    fi`)
	limit := func(id string, on bool) {
		path := filepath.Join(dir, "limit-"+id)
		if on {
			os.WriteFile(path, nil, 0o600)
		} else {
			os.Remove(path)
		}
	}
	policy := waitPolicy(ResumePlan{Accounts: []string{"aa", "bb"}})
	backend, work := &App{}, t.TempDir()
	chat := Config{ConnectionID: "aa", ClaudeHome: filepath.Join(ClaudeAccountsDir(), "aa")}
	items := []ChatItem{{Kind: "user", Text: "earlier"}, {Kind: "assistant", Text: "answer"}}
	config := func(id string) Config {
		cfg := Config{Provider: "claudecode", ConnectionID: id, Model: "opus", Effort: "max", Workspace: work,
			ClaudeHome: filepath.Join(ClaudeAccountsDir(), id), AutoResume: &policy, Home: chat.Home}
		cfg.InheritSession(chat)
		cfg.Recall = func(context.Context) ([]ChatItem, error) { return append([]ChatItem(nil), items...), nil }
		return cfg
	}
	say := func() {
		t.Helper()
		cfg := config(chat.ConnectionID)
		cfg.ResumeModel = func(_ context.Context, step ResumeStep) (Config, error) { return config(step.ConnectionID), nil }
		cfg.ResumeSwitched = func(_ context.Context, next Config) error {
			chat = ResumeStoredConfig(next)
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
		err := backend.Run(ctx, cfg, []Message{{Role: "user", Content: "earlier"}, {Role: "assistant", Content: "answer"}, {Role: "user", Content: "go"}}, inbox, func(kind string, value any) {
			switch kind {
			case "session":
				chat.SetClaudeSession(value.(string))
			case "session_synced":
				chat.SyncClaudeSession(len(items))
			}
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	session := func(id string) string {
		data, _ := os.ReadFile(filepath.Join(ClaudeAccountsDir(), id, "projects", "-work", "s1.jsonl"))
		return string(data)
	}
	limit("aa", true)
	say()
	if chat.ConnectionID != "bb" || chat.ClaudeSession() != "s1" {
		t.Fatalf("the chat is on %q in session %q", chat.ConnectionID, chat.ClaudeSession())
	}
	if want := "{\"entry\":\"aa\"}\n{\"entry\":\"bb\"}\n"; session("bb") != want {
		t.Fatalf("bb's session: %q, want %q", session("bb"), want)
	}
	runs, _ := os.ReadFile(filepath.Join(dir, "runs"))
	if _, second, _ := strings.Cut(string(runs), "/bb -p "); strings.Count(string(runs), " -p ") != 2 || !strings.Contains(second, "--resume s1") || !strings.Contains(second, "--model opus --effort max") {
		t.Fatalf("runs: %s", runs)
	}
	if input, _ := os.ReadFile(filepath.Join(dir, "input.jsonl")); strings.Contains(string(input), "continued with another model") {
		t.Errorf("the session was told of its own work: %s", input)
	}
	limit("aa", false)
	limit("bb", true)
	backend.holds.release(holdKey("aa", "opus"))
	say()
	if chat.ConnectionID != "aa" || chat.Home != nil {
		t.Fatalf("not back: %+v", chat)
	}
	if want := "{\"entry\":\"aa\"}\n{\"entry\":\"bb\"}\n{\"entry\":\"aa\"}\n"; session("aa") != want {
		t.Fatalf("aa's session: %q, want %q", session("aa"), want)
	}
}

// Two sessions that went their own ways are both kept.
func TestClaudeSessionCopyLosesNothing(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "a.jsonl"), filepath.Join(dir, "sub", "b.jsonl")
	write := func(path, text string) {
		os.MkdirAll(filepath.Dir(path), 0o700)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(from, "1\n2\n3")
	if !copyClaudeSession(from, to) {
		t.Fatal("not copied")
	}
	if data, _ := os.ReadFile(to); string(data) != "1\n2\n" {
		t.Errorf("copied %q", data)
	}
	write(to, "1\nother\n")
	if copyClaudeSession(from, to) {
		t.Error("another conversation was overwritten")
	}
	if data, _ := os.ReadFile(to); string(data) != "1\nother\n" {
		t.Errorf("the other conversation is now %q", data)
	}
}

// A plan's other model may be Default: once it cannot run, it is not tried
// again and again under that name.
func TestResumeDefaultModelThatCannot(t *testing.T) {
	step := ResumeStep{Action: "switch", ConnectionID: "z", Model: "default", Handoff: "as_is"}
	plan := newFakePlan(t, AutoResume{Enabled: true, Steps: []ResumeStep{step}, Plan: &ResumePlan{}},
		map[string]*fakeAccount{"a": {left: 80}, "z": {left: 80, broken: true}})
	plan.limit("a", time.Hour)
	asked := 0
	cfg := plan.config("a", "opus", "")
	cfg.ResumeModel = func(_ context.Context, step ResumeStep) (Config, error) {
		if step.ConnectionID != "z" {
			return plan.config(step.ConnectionID, step.Model, step.Effort), nil
		}
		if asked++; asked > 20 {
			return Config{}, errors.New("asked again and again")
		}
		next := plan.config("z", "sonnet", "")
		selected := next
		selected.Model, selected.DefaultPreset = "default", true
		next.presetSelection = &selected
		return next, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	err := plan.backend.Run(ctx, cfg, []Message{{Role: "user", Content: "hi"}}, inbox, func(string, any) {})
	if err == nil || ctx.Err() != nil || asked > 3 {
		t.Errorf("asked for Default %d times, ended with %v", asked, err)
	}
}

// A chat that changes Claude account before a message sends it once, and
// it is not lost when that account cannot run.
func TestResumeSendsTheMessageOnce(t *testing.T) {
	for _, broken := range []bool{false, true} {
		dir := fakeClaude(t, `    folder="$CLAUDE_CONFIG_DIR/projects/-work"; mkdir -p "$folder"
    if [ -e "$(dirname "$0")/broken-$(basename "$CLAUDE_CONFIG_DIR")" ]; then echo "signed out" >&2; exit 1; fi
    printf '{"entry":"%s"}\n' "$(basename "$CLAUDE_CONFIG_DIR")" >> "$folder/s1.jsonl"
    printf '%s\n' '{"type":"system","subtype":"init","session_id":"s1","apiKeySource":"none"}'
    printf '%s\n' '{"type":"assistant","message":{"id":"m1","model":"x","content":[{"type":"text","text":"done"}]}}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"done","session_id":"s1"}'`)
		work := t.TempDir()
		first := filepath.Join(ClaudeAccountsDir(), "aa", "projects", "-work")
		if err := errors.Join(os.MkdirAll(first, 0o700), os.WriteFile(filepath.Join(first, "s1.jsonl"), []byte("{\"entry\":\"aa\"}\n"), 0o600)); err != nil {
			t.Fatal(err)
		}
		if broken {
			os.WriteFile(filepath.Join(dir, "broken-bb"), nil, 0o600)
		}
		policy := waitPolicy(ResumePlan{Accounts: []string{"aa", "bb"}, Early: 10})
		chat := Config{ConnectionID: "aa", ClaudeHome: filepath.Join(ClaudeAccountsDir(), "aa"), Session: "s1@aa", SessionMark: 2}
		items := []ChatItem{{Kind: "user", Text: "earlier"}, {Kind: "assistant", Text: "answer"}, {Kind: "user", Text: "the new message"}}
		var config func(id string) Config
		config = func(id string) Config {
			cfg := Config{Provider: "claudecode", ConnectionID: id, ConnectionName: id, Model: "opus", Effort: "high", Workspace: work,
				ClaudeHome: filepath.Join(ClaudeAccountsDir(), id), AutoResume: &policy, Home: chat.Home}
			cfg.InheritSession(chat)
			cfg.Recall = func(context.Context) ([]ChatItem, error) { return append([]ChatItem(nil), items...), nil }
			cfg.ResumeLimits = func(_ context.Context, id string) (AccountLimits, error) {
				left := map[string]float64{"aa": 5, "bb": 80}[id]
				return AccountLimits{Windows: []AccountLimitWindow{NewAccountLimitWindow("5h", left, time.Now().Add(time.Hour))}}, nil
			}
			cfg.ResumeModel = func(_ context.Context, step ResumeStep) (Config, error) { return config(step.ConnectionID), nil }
			cfg.ResumeSwitched = func(_ context.Context, next Config) error { chat = ResumeStoredConfig(next); return nil }
			return cfg
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
		var history []Message
		err := (&App{}).Run(ctx, config("aa"), []Message{{Role: "user", Content: "earlier"}, {Role: "assistant", Content: "answer"}, {Role: "user", Content: "the new message"}}, inbox, func(kind string, value any) {
			switch kind {
			case "history":
				history = value.([]Message)
			case "wait_note":
				items = append(items, value.(ChatItem))
			case "session":
				chat.SetClaudeSession(value.(string))
			case "session_synced":
				chat.SyncClaudeSession(len(items))
			}
		})
		if want := map[bool]string{false: "bb", true: "aa"}[broken]; err != nil || chat.ConnectionID != want {
			t.Fatalf("broken %v: on %q, %v", broken, chat.ConnectionID, err)
		}
		data, _ := os.ReadFile(filepath.Join(dir, "input.jsonl"))
		var sent []string
		for _, line := range strings.Split(string(data), "\n") {
			if strings.Contains(line, `"role":"user"`) {
				sent = append(sent, line)
			}
		}
		last := ""
		if len(sent) > 0 {
			last = sent[len(sent)-1]
		}
		if strings.Count(last, "the new message") != 1 || strings.Contains(last, "another model") || strings.Contains(last, resumeText) {
			t.Errorf("broken %v: sent %q", broken, sent)
		}
		asked := 0
		for _, message := range history {
			if message.Content == "the new message" {
				asked++
			}
		}
		if asked != 1 {
			t.Errorf("broken %v: %d times in the history: %+v", broken, asked, history)
		}
	}
}

// What a harness is told it missed ends before the prompt it gets.
func TestMissedUntil(t *testing.T) {
	user, note, answer := ChatItem{Kind: "user"}, ChatItem{Kind: "note"}, ChatItem{Kind: "assistant"}
	for _, test := range []struct {
		items    []ChatItem
		internal bool
		want     int
	}{
		{[]ChatItem{answer, user}, false, 1},
		{[]ChatItem{answer, user, note, note}, false, 1},
		{[]ChatItem{answer, user, note}, true, 3}, // told to go on: it has to read that message
		{[]ChatItem{user, answer, note}, false, 3},
		{[]ChatItem{note}, false, 1},
		{nil, false, 0},
	} {
		if got := missedUntil(test.items, Message{Internal: test.internal}); got != test.want {
			t.Errorf("%+v, internal %v: %d, want %d", test.items, test.internal, got, test.want)
		}
	}
}

// Accounts that share the work keep a ChatGPT chat where its cache is, though
// the account's number is only known once a request is under way.
func TestResumeSharedChatGPTKeepsItsCache(t *testing.T) {
	plan := newFakePlan(t, waitPolicy(ResumePlan{Accounts: []string{"a", "b"}, Share: true}), map[string]*fakeAccount{"a": {left: 40}, "b": {left: 80}})
	account := func(id string) Config {
		cfg := plan.config(id, "gpt-5", "")
		cfg.Provider = "openai"
		return cfg
	}
	for age, want := range map[time.Duration]string{time.Second: "a", 2 * time.Hour: "b"} {
		used := account("a")
		used.AccountID = "number"
		cache := &ContextCache{}
		cache.record(used, time.Now().Add(-age))
		cfg := account("a")
		cfg.Cache = cache
		cfg.ResumeModel = func(_ context.Context, step ResumeStep) (Config, error) { return account(step.ConnectionID), nil }
		run := &resumeRun{backend: plan.backend, policy: plan.policy, plan: *plan.policy.Plan, emit: func(string, any) {}, limits: cfg.ResumeLimits, blocked: map[string]bool{}}
		next, _ := run.start(context.Background(), cfg, []Message{{Role: "user", Content: "one"}, {Role: "assistant", Content: "two"}, {Role: "user", Content: "three"}})
		if next.ConnectionID != want {
			t.Errorf("%v after its last request, the chat is on %q, want %q", age, next.ConnectionID, want)
		}
	}
}

// A run paused to go back to its own model, which then cannot take the
// conversation, goes on with the one it was on, or ends on its limit: never
// as if the user had paused it.
func TestResumeWayHomeFails(t *testing.T) {
	for _, limited := range []bool{false, true} {
		step := ResumeStep{Action: "switch", ConnectionID: "z", Model: "other", Handoff: "as_is"}
		plan := newFakePlan(t, AutoResume{Enabled: true, Steps: []ResumeStep{step}, Plan: &ResumePlan{}}, map[string]*fakeAccount{"a": {left: 80}, "z": {left: 80}})
		plan.limit("a", 150*time.Millisecond)
		steps := 0
		plan.answer = func(w http.ResponseWriter, account string) {
			if steps++; steps > 3 {
				streamAnswer(w, "from "+account)
				return
			}
			time.Sleep(150 * time.Millisecond) // a has usage again
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c%d\",\"function\":{\"name\":\"list_directory\",\"arguments\":\"{\\\"path\\\":\\\".\\\"}\"}}]}}]}\n\n", steps)
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
		}
		cfg := plan.config("a", "m", "high")
		failed := 0
		host := cfg.ResumeSwitched
		cfg.ResumeSwitched = func(ctx context.Context, next Config) error {
			if next.ConnectionID == "a" {
				failed++
				if limited {
					plan.limit("z", time.Hour)
				}
				return errors.New("disk full")
			}
			return host(ctx, next)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
		err := plan.backend.Run(ctx, cfg, []Message{{Role: "user", Content: "go"}}, inbox, func(string, any) {})
		var limit *RateLimitError
		if failed != 1 || errors.As(err, &limit) != limited || !limited && (err != nil || steps != 4) {
			t.Errorf("limited %v: ended with %v after %d steps, %d tries to go back", limited, err, steps, failed)
		}
	}
}

// A stop during a wait ends its note, which would count down to a run that
// no longer comes.
func TestResumeStopEndsTheWaitNote(t *testing.T) {
	plan := newFakePlan(t, waitPolicy(ResumePlan{}), map[string]*fakeAccount{"a": {silent: true}})
	plan.limit("a", 2*time.Hour)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var items []ChatItem
	inbox := Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}
	err := plan.backend.Run(ctx, plan.config("a", "m", ""), []Message{{Role: "user", Content: "go"}}, inbox, func(kind string, value any) {
		switch kind {
		case "wait_note":
			items = append(items, value.(ChatItem))
			stop()
		case "wait_over":
			EndLimitWait(items, time.Now(), value == true)
		}
	})
	if !errors.Is(err, context.Canceled) || len(items) != 1 {
		t.Fatalf("%v, %+v", err, items)
	}
	if got := LiveNoteText(items[0], time.Now()); got != "Rate limit reached on m. This wait has ended." {
		t.Errorf("after a stop the note says %q", got)
	}
}

// A signed-out account of the plan does not hide that the chat's own has
// usage again before its time.
func TestResumeGoesHomeEarlyDespiteASignedOutAccount(t *testing.T) {
	other := ResumeStep{Action: "switch", ConnectionID: "z", Model: "other", Handoff: "as_is"}
	plan := newFakePlan(t, waitPolicy(ResumePlan{Accounts: []string{"a", "b"}}, other),
		map[string]*fakeAccount{"a": {left: 80}, "b": {left: 80, out: true}, "z": {left: 80}})
	plan.chat = Config{ConnectionID: "a", Model: "m"}
	plan.limit("a", time.Hour)
	resumeRecheck = 50 * time.Millisecond
	steps := 0
	plan.answer = func(w http.ResponseWriter, account string) {
		if steps++; account != "z" || steps > 40 {
			streamAnswer(w, "done")
			return
		}
		if steps == 1 {
			plan.limit("a", 0) // lifted while z works
		}
		time.Sleep(20 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c%d\",\"function\":{\"name\":\"list_directory\",\"arguments\":\"{\\\"path\\\":\\\".\\\"}\"}}]}}]}\n\n", steps)
		fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
	}
	if err := plan.say("go"); err != nil {
		t.Fatal(err)
	}
	if plan.chat.ConnectionID != "a" {
		t.Errorf("the chat stayed on %q: %q", plan.chat.ConnectionID, plan.notes)
	}
}

// Another model that meets its own limit while it writes the summary is
// waited for like any other, not given up.
func TestResumeWaitsForTheSummarysModel(t *testing.T) {
	other := ResumeStep{Action: "switch", ConnectionID: "z", Model: "other", Handoff: "summary", Level: LevelEverything}
	plan := newFakePlan(t, waitPolicy(ResumePlan{}, other), map[string]*fakeAccount{"a": {silent: true}, "z": {silent: true}})
	plan.chat = Config{ConnectionID: "a", Model: "m"}
	plan.limit("a", 5*time.Second)
	plan.limit("z", 200*time.Millisecond)
	if err := plan.say("go"); err != nil {
		t.Fatal(err)
	}
	if plan.chat.ConnectionID != "z" {
		t.Errorf("answered by %q: %q", plan.served, plan.notes)
	}
}
