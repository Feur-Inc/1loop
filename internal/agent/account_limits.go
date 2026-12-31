// SPDX-License-Identifier: MPL-2.0

package agent

// Account limits: how much of a subscription's usage windows (5 hours, a
// week…) is left, read from the provider and shown beside the model picker.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"1loop/internal/usage"
)

type AccountLimitWindow struct {
	Label   string
	used    float64
	ResetAt time.Time
	// Group is the model group the window limits (Antigravity's "Gemini",
	// "Claude/GPT"…); empty, it limits every model of the account.
	Group string
	// Scoped is a limit of its own for the models Group names (Claude's
	// weekly limit for Fable): it limits those models only, and leaves the
	// other groups' rule alone.
	Scoped bool
}

// NoLimitsNote is what an account whose provider reports no usage limits
// (an API key, a local model) says instead of its windows.
const NoLimitsNote = "No usage limits for this account"

type AccountLimits struct {
	Windows []AccountLimitWindow
	Note    string
	Checked time.Time
}

// NewAccountLimitWindow is a window read back from a server's /api/limits,
// which says what is left.
func NewAccountLimitWindow(label string, left float64, reset time.Time) AccountLimitWindow {
	return AccountLimitWindow{Label: label, used: 100 - left, ResetAt: reset}
}

func (window AccountLimitWindow) Remaining() float64 {
	return math.Max(0, math.Min(100, 100-window.used))
}

func limitPeriod(seconds int64) string {
	switch {
	case seconds <= 0:
		return "Window"
	case seconds%86400 == 0:
		return fmt.Sprintf("%dd", seconds/86400)
	case seconds%3600 == 0:
		return fmt.Sprintf("%dh", seconds/3600)
	case seconds%60 == 0:
		return fmt.Sprintf("%dmin", seconds/60)
	default:
		return fmt.Sprintf("%ds", seconds)
	}
}

// claudeUsageURL is Claude's usage endpoint (a variable for the tests).
var claudeUsageURL = "https://api.anthropic.com/api/oauth/usage"

func readAccountLimits(ctx context.Context, url string, headers http.Header, target any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	req.Header = headers
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &limitsHTTPError{Status: resp.StatusCode, RetryAfter: retryAfter(resp.Header, time.Now())}
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(target)
}

func (backend *App) ConnectionLimits(ctx context.Context, conn Connection, key string) (AccountLimits, error) {
	if conn.Provider == "claudecode" {
		// Connections on one Claude login share one read (and one pause).
		return claudeLimitsShared(claudeDataDir(conn.ClaudeHome()), func() (AccountLimits, error) {
			return backend.connectionLimits(ctx, conn, key)
		})
	}
	return backend.connectionLimits(ctx, conn, key)
}

func (backend *App) connectionLimits(ctx context.Context, conn Connection, key string) (AccountLimits, error) {
	limits := AccountLimits{Note: NoLimitsNote}
	switch conn.Provider {
	case "openai":
		cfg, err := backend.openAIConfig(ctx, conn.Config(""))
		if err != nil {
			return limits, err
		}
		headers := http.Header{"Authorization": {"Bearer " + cfg.APIKey}, "User-Agent": {"1loop/" + openAIClientVersion}, "Originator": {"1loop"}}
		if cfg.AccountID != "" {
			headers.Set("ChatGPT-Account-Id", cfg.AccountID)
		}
		if cfg.Residency != "" {
			headers.Set("x-openai-internal-codex-residency", cfg.Residency)
		}
		type window struct {
			Used    *float64 `json:"used_percent"`
			Seconds int64    `json:"limit_window_seconds"`
			ResetAt int64    `json:"reset_at"`
		}
		type rateLimit struct {
			Primary   *window `json:"primary_window"`
			Secondary *window `json:"secondary_window"`
		}
		var data struct {
			RateLimit  rateLimit `json:"rate_limit"`
			Additional []struct {
				Name      string    `json:"limit_name"`
				RateLimit rateLimit `json:"rate_limit"`
			} `json:"additional_rate_limits"`
		}
		// The ChatGPT account endpoint is outside the Codex inference base URL.
		if err := readAccountLimits(ctx, "https://chatgpt.com/backend-api/wham/usage", headers, &data); err != nil {
			return limits, err
		}
		appendWindows := func(name string, rateLimitValue rateLimit) {
			for _, windowValue := range []*window{rateLimitValue.Primary, rateLimitValue.Secondary} {
				if windowValue == nil || windowValue.Used == nil {
					continue
				}
				label := limitPeriod(windowValue.Seconds)
				if name != "" {
					label = name + " · " + label
				}
				reset := time.Time{}
				if windowValue.ResetAt > 0 {
					reset = time.Unix(windowValue.ResetAt, 0)
				}
				limits.Windows = append(limits.Windows, AccountLimitWindow{Label: label, used: *windowValue.Used, ResetAt: reset, Group: name, Scoped: name != ""})
			}
		}
		appendWindows("", data.RateLimit)
		for _, extra := range data.Additional {
			appendWindows(extra.Name, extra.RateLimit)
		}
	case "claudecode":
		// The connection's own Claude Code login (claude_accounts.go).
		access, err := claudeAccessToken(ctx, conn.ClaudeHome(), false)
		if err != nil {
			return limits, err
		}
		type window struct {
			Used    *float64  `json:"utilization"`
			ResetAt time.Time `json:"resets_at"`
		}
		var usage struct {
			FiveHour *window `json:"five_hour"`
			Week     *window `json:"seven_day"`
			Sonnet   *window `json:"seven_day_sonnet"`
			Opus     *window `json:"seven_day_opus"`
			// Limits are the account's meters as the server lists them now,
			// a model's own weekly limit (Fable) among them; the fields
			// above are the older form, read when it is missing.
			Limits []claudeLimitRow `json:"limits"`
		}
		read := func(token string) error {
			headers := http.Header{"Authorization": {"Bearer " + token}, "Anthropic-Beta": {"oauth-2025-04-20"}}
			return readAccountLimits(ctx, claudeUsageURL, headers, &usage)
		}
		err = read(access)
		var httpErr *limitsHTTPError
		if errors.As(err, &httpErr) && httpErr.Status == http.StatusUnauthorized && conn.ClaudeHome() != "" {
			// The server refused a token that looked valid: refresh it once.
			if fresh, refreshErr := claudeAccessToken(ctx, conn.ClaudeHome(), true); refreshErr == nil {
				err = read(fresh)
			}
		}
		if err != nil {
			return limits, err
		}
		if len(usage.Limits) > 0 {
			limits.Windows = claudeLimitWindows(usage.Limits)
			break
		}
		for _, item := range []struct {
			label, model string
			windowValue  *window
		}{{"5h", "", usage.FiveHour}, {"7d", "", usage.Week}, {"Sonnet · 7d", "Sonnet", usage.Sonnet}, {"Opus · 7d", "Opus", usage.Opus}} {
			if item.windowValue != nil && item.windowValue.Used != nil {
				limits.Windows = append(limits.Windows, AccountLimitWindow{Label: item.label, used: *item.windowValue.Used, ResetAt: item.windowValue.ResetAt, Group: item.model, Scoped: item.model != ""})
			}
		}
	case "antigravity":
		return agyLimits(ctx)
	case "openrouter":
		cfg := conn.Config("")
		cfg.APIKey = key
		base, token, err := Endpoint(cfg)
		if err != nil {
			return limits, err
		}
		var data struct {
			Data struct {
				Daily *struct {
					Limit     float64  `json:"limit"`
					Remaining *float64 `json:"remaining"`
				} `json:"free_model_daily_requests"`
			} `json:"data"`
		}
		if err := readAccountLimits(ctx, base+"/key", http.Header{"Authorization": {"Bearer " + token}}, &data); err != nil {
			return limits, err
		}
		if d := data.Data.Daily; d != nil && d.Limit > 0 && d.Remaining != nil {
			limits.Windows = append(limits.Windows, AccountLimitWindow{Label: "Free/day", used: 100 * (1 - *d.Remaining/d.Limit), Group: "Free", Scoped: true}) // the ":free" models
		}
	}
	if len(limits.Windows) > 0 {
		limits.Note = "" // numbers to show, nothing to explain
	}
	return limits, nil
}

// appliesTo says whether the window limits model. A window without group
// limits every model. A group applies when the model's name contains one of
// its words ("Claude/GPT": claude or gpt); a model matching a named group
// ("Argon") is limited by that one, not by the family's ("Gemini"). A model
// no group names is limited by all of them.
func (window AccountLimitWindow) appliesTo(model string, all []AccountLimitWindow) bool {
	if window.Group == "" {
		return true
	}
	model = strings.ToLower(model)
	if window.Scoped {
		return strings.Contains(model, strings.ToLower(window.Group))
	}
	matches := func(group string) (named, family bool) {
		for _, word := range strings.FieldsFunc(strings.ToLower(group), func(r rune) bool { return r == '/' || r == ' ' }) {
			if strings.Contains(model, word) {
				if word == "gemini" {
					family = true
				} else {
					named = true
				}
			}
		}
		return named, family
	}
	anyNamed, anyMatch := false, false
	for _, other := range all {
		if other.Group == "" || other.Scoped {
			continue
		}
		named, family := matches(other.Group)
		anyNamed = anyNamed || named
		anyMatch = anyMatch || named || family
	}
	if !anyMatch {
		return true
	}
	named, family := matches(window.Group)
	if anyNamed {
		return named
	}
	return family
}

// Windows are the limits as the usage ledger keeps them over time
// (usage.Ledger.NoteLimits): the Usage page's pace of each window.
func (limits AccountLimits) UsageWindows() []usage.LimitWindow {
	var windows []usage.LimitWindow
	for _, window := range limits.Windows {
		label := window.Label
		if window.Group != "" && !strings.HasPrefix(label, window.Group) {
			label = window.Group + " · " + label
		}
		windows = append(windows, usage.LimitWindow{Label: label, Left: window.Remaining(), Reset: window.ResetAt})
	}
	return windows
}

// SubscriptionLimits says whether a connection's provider reports the usage
// windows of a subscription (a week, 5 hours…).
func SubscriptionLimits(provider string) bool {
	return provider == "openai" || provider == "claudecode" || provider == "antigravity"
}

// TurnLimitsInterval is how often a finished turn may read subscription limits
// into the usage ledger. Antigravity is capped at 5 minutes and only refreshed
// after a turn or when the Usage page opens, never on an idle timer.
func TurnLimitsInterval(provider string) time.Duration {
	if provider == "antigravity" {
		return agyNoteLimitsMinInterval
	}
	return 10 * time.Minute
}

// NoteLimits reads a subscription's limits into the usage ledger, at most
// every interval for a connection: after a turn, or when the Usage page
// opens. ok is false when nothing was read (not due, not a subscription,
// or the provider did not answer).
func (backend *App) NoteLimits(ctx context.Context, conn Connection, key string, ledger *usage.Ledger, every time.Duration) (limits AccountLimits, ok bool) {
	if conn.Provider == "antigravity" && every < agyNoteLimitsMinInterval {
		every = agyNoteLimitsMinInterval
	}
	if ledger == nil || !conn.Enabled || !SubscriptionLimits(conn.Provider) || !ledger.LimitsDue(conn.ID, every, time.Now()) {
		return limits, false
	}
	limits, err := backend.ConnectionLimits(ctx, conn, key)
	if err != nil || len(limits.Windows) == 0 {
		return limits, false
	}
	if limits.Checked.IsZero() {
		limits.Checked = time.Now()
	}
	ledger.NoteLimits(conn.ID, limits.UsageWindows(), limits.Checked)
	return limits, true
}

// claudeLimitRow is one meter of Claude's usage endpoint ("limits"): the
// session, the whole week, or a week scoped to a model or a surface.
type claudeLimitRow struct {
	Kind    string    `json:"kind"`
	Percent *float64  `json:"percent"`
	ResetAt time.Time `json:"resets_at"`
	Scope   *struct {
		Model   json.RawMessage `json:"model"`
		Surface json.RawMessage `json:"surface"`
	} `json:"scope"`
}

// claudeLimitWindows turns the meters into windows, in the server's order:
// "5h", "7d", and "Fable · 7d" for a model's own week, which limits that
// model only.
func claudeLimitWindows(rows []claudeLimitRow) []AccountLimitWindow {
	var windows []AccountLimitWindow
	for _, row := range rows {
		if row.Percent == nil {
			continue
		}
		window := AccountLimitWindow{used: *row.Percent, ResetAt: row.ResetAt}
		switch row.Kind {
		case "session":
			window.Label = "5h"
		case "weekly_all":
			window.Label = "7d"
		default: // weekly_scoped, and meters added since
			period := "7d"
			if row.Kind != "weekly_scoped" {
				period = strings.ReplaceAll(row.Kind, "_", " ")
			}
			var model, surface string
			if row.Scope != nil {
				model, surface = claudeScopeName(row.Scope.Model), claudeScopeName(row.Scope.Surface)
			}
			switch {
			case model != "":
				window.Label, window.Group, window.Scoped = model+" · "+period, model, true
			case surface != "":
				window.Label = surface + " · " + period
			default:
				window.Label = period
			}
		}
		windows = append(windows, window)
	}
	return windows
}

// claudeScopeName is a scope's display name: {"display_name": "Fable"}, or
// a plain name.
func claudeScopeName(raw json.RawMessage) string {
	var named struct {
		DisplayName string `json:"display_name"`
		ID          string `json:"id"`
	}
	if json.Unmarshal(raw, &named) == nil {
		if named.DisplayName != "" {
			return named.DisplayName
		}
		return named.ID
	}
	var plain string
	if json.Unmarshal(raw, &plain) == nil {
		return plain
	}
	return ""
}
