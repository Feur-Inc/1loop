// SPDX-License-Identifier: MPL-2.0

package usage

import (
	"math"
	"strings"
	"testing"
	"time"
)

// Two accounts are one curve on 200%: it goes up by an account's share when
// its window resets, in the past as in the forecast.
func TestAllLimits(t *testing.T) {
	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	ledger := Open("")
	note := func(account string, at time.Duration, reset time.Duration, left float64) {
		ledger.NoteLimits(account, []LimitWindow{{Label: "7d", Left: left, Reset: now.Add(reset)}}, now.Add(at))
	}
	// a: its window opened four days ago, half used; before, it was at 10%.
	note("a", -5*day, -4*day, 10)
	note("a", 0, 3*day, 50)
	// b: opened a day ago (the one before ended two days ago), 14% used.
	note("b", -3*day, -2*day, 40)
	note("b", 0, 6*day, 86)
	names := func(_, key string) string { return map[string]string{"a": "Home", "b": "Work"}[key] }
	all := AllLimits(ledger.Limits(names, now), now)
	if len(all) != 1 {
		t.Fatalf("%d lengths of window: %+v", len(all), all)
	}
	week := all[0]
	if week.Title != "Weekly" || week.Total != 200 || week.Left != 136 || len(week.Accounts) != 2 {
		t.Errorf("%+v", week)
	}
	if want := 100*3.0/7 + 100*6.0/7; math.Abs(week.Even-want) > 0.01 {
		t.Errorf("even %v, want %v", week.Even, want)
	}
	if !week.Start.Equal(now.Add(-4*day)) || !week.End.Equal(now.Add(6*day)) {
		t.Errorf("from %v to %v", week.Start, week.End)
	}
	at := func(points []LimitPoint, moment time.Time) float64 {
		for i := 1; i < len(points); i++ {
			if a, b := points[i-1], points[i]; !moment.Before(a.Time) && !moment.After(b.Time) {
				return a.Left + (b.Left-a.Left)*moment.Sub(a.Time).Seconds()/b.Time.Sub(a.Time).Seconds()
			}
		}
		t.Fatalf("nothing at %v in %v", moment, points)
		return 0
	}
	near := func(what string, got, want float64) {
		t.Helper()
		if math.Abs(got-want) > 0.6 {
			t.Errorf("%s: %.1f, want %.1f", what, got, want)
		}
	}
	// a uses 12.5 points a day, b 14 a day.
	near("two days ago, before b's reset", at(week.Recorded, now.Add(-2*day-time.Hour)), 75.5+40)
	near("after it", at(week.Recorded, now.Add(-2*day+time.Hour)), 74.5+100)
	near("before a's reset", at(week.Forecast, now.Add(3*day-time.Minute)), 12.5+44)
	near("after it", at(week.Forecast, now.Add(3*day+time.Minute)), 100+44)
	near("even, at the end", at(week.EvenPace, now.Add(6*day-time.Minute)), 100*4.0/7)
	if week.NextName != "Home" || !strings.Contains(week.Advice, "136% of 200% left") || !strings.Contains(week.Advice, "gives 50% back") || !strings.Contains(week.Advice, "Work (86%)") {
		t.Errorf("%s: %s", week.NextName, week.Advice)
	}
	if !week.EmptyAt.IsZero() {
		t.Errorf("runs out %v", week.EmptyAt)
	}
}

// An account counts once: its own window rather than a single model's, the
// average when only its models have some.
func TestAllLimitsCountAnAccountOnce(t *testing.T) {
	now := time.Now()
	limit := func(account, window string, left, hours float64) Limit {
		return Limit{Connection: account, Name: account, Window: window, Hours: hours, Left: left, Start: now.Add(-time.Hour), Reset: now.Add(time.Hour)}
	}
	limits := []Limit{limit("c", "7d", 80, 168), limit("c", "Sonnet · 7d", 5, 168), limit("g", "Gemini · 7d", 90, 168), limit("g", "Claude/GPT · 7d", 30, 168),
		limit("c", "5h", 70, 5)}
	all := AllLimits(limits, now)
	if len(all) != 2 || all[0].Total != 200 || all[0].Left != 140 || all[1].Title != "5-hour" || all[1].Total != 100 || all[1].Left != 70 {
		t.Errorf("%+v", all)
	}
	if AllLimits(limits[:2], now) != nil {
		t.Error("one account alone is added")
	}
}
