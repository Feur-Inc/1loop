// SPDX-License-Identifier: MPL-2.0

package usage

// Subscription limits over time: how much of each usage window (a week,
// 5 hours…) the provider says is left, noted each time 1loop reads it
// (agent.ConnectionLimits), in the database beside the ledger. From
// those notes the Usage page draws the window as it went, the even pace
// that would last exactly until the reset, and where the current pace
// leads: when the window runs out, or what is left at the reset.

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"1loop/internal/platform"
	"1loop/internal/store"
)

// LimitWindow is one usage window of a subscription, as its provider
// reported it: its label ("7d", "Sonnet · 7d"), the percent left, and when
// it resets.
type LimitWindow struct {
	Label string
	Left  float64
	Reset time.Time
}

// limitNote is one reading of one window.
type limitNote struct {
	Time       time.Time `json:"t"`
	Connection string    `json:"conn"`
	Window     string    `json:"window"`
	Left       float64   `json:"left"`
	Reset      time.Time `json:"reset"`
}

// limitLog is the notes, read once and added to.
type limitLog struct {
	mu     sync.Mutex
	db     *store.DB   // nil: in memory only
	notes  []limitNote // by time
	lastAt map[string]time.Time
}

// openLimits reads the notes an earlier version kept at path.
func openLimits(path string) *limitLog {
	log := &limitLog{lastAt: map[string]time.Time{}}
	file, err := os.Open(path)
	if err != nil {
		return log
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var note limitNote
		if json.Unmarshal(scanner.Bytes(), &note) == nil && !note.Time.IsZero() && note.Window != "" {
			log.notes = append(log.notes, note)
		}
	}
	log.arrange()
	return log
}

func (log *limitLog) arrange() {
	sort.SliceStable(log.notes, func(i, j int) bool { return log.notes[i].Time.Before(log.notes[j].Time) })
	for _, note := range log.notes {
		log.lastAt[note.Connection] = note.Time
	}
}

// limitDays is how long notes are kept: longer than the longest window.
const limitDays = 62

// read takes the notes from the database, without those too old to be of a
// window still shown; the last one of each window stays.
func (log *limitLog) read(now time.Time) error {
	old := now.AddDate(0, 0, -limitDays).UnixMilli()
	err := log.db.Write(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM usage_limits WHERE at < ? AND id NOT IN (
			SELECT max(id) FROM usage_limits GROUP BY json_extract(value, '$.conn'), json_extract(value, '$.window'))`, old)
		return err
	})
	if err != nil {
		return err
	}
	err = log.db.Read(func(rows *sql.Rows) error {
		var value []byte
		if err := rows.Scan(&value); err != nil {
			return err
		}
		var note limitNote
		if json.Unmarshal(value, &note) == nil {
			log.notes = append(log.notes, note)
		}
		return nil
	}, "SELECT value FROM usage_limits ORDER BY at")
	log.arrange()
	return err
}

func insertNotes(tx *sql.Tx, notes []limitNote) error {
	for _, note := range notes {
		value, err := store.Encode(note)
		if err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO usage_limits (at, value) VALUES (?, ?)", note.Time.UnixMilli(), string(value)); err != nil {
			return err
		}
	}
	return nil
}

// NoteLimits keeps a connection's windows as read at at. A window with no
// reset time is not kept: without it, where the window started is unknown.
// A reading equal to the last one is kept only once an hour, enough to draw
// the flat parts.
func (ledger *Ledger) NoteLimits(connection string, windows []LimitWindow, at time.Time) {
	if ledger == nil || ledger.limits == nil || connection == "" {
		return
	}
	log := ledger.limits
	at = at.UTC().Truncate(time.Second)
	log.mu.Lock()
	defer log.mu.Unlock()
	log.lastAt[connection] = at
	var added []limitNote
	for _, window := range windows {
		if window.Reset.IsZero() || windowHours(window.Label) <= 0 {
			continue
		}
		note := limitNote{Time: at, Connection: connection, Window: window.Label, Left: math.Round(window.Left*10) / 10, Reset: window.Reset.UTC().Truncate(time.Second)}
		if last, ok := log.last(connection, window.Label); ok && last.Left == note.Left && sameReset(last.Reset, note.Reset) && at.Sub(last.Time) < time.Hour {
			continue
		}
		log.notes, added = append(log.notes, note), append(added, note)
	}
	if len(added) == 0 {
		return
	}
	if err := log.db.Write(func(tx *sql.Tx) error { return insertNotes(tx, added) }); err != nil {
		platform.Devf("usage", "a limit was not kept: %v", err)
	}
}

// LimitsDue says whether a connection's limits were last read longer than
// every ago: a turn reads them again only then.
func (ledger *Ledger) LimitsDue(connection string, every time.Duration, now time.Time) bool {
	if ledger == nil || ledger.limits == nil {
		return false
	}
	ledger.limits.mu.Lock()
	defer ledger.limits.mu.Unlock()
	return now.Sub(ledger.limits.lastAt[connection]) >= every
}

func (log *limitLog) last(connection, window string) (limitNote, bool) {
	for i := len(log.notes) - 1; i >= 0; i-- {
		if note := log.notes[i]; note.Connection == connection && note.Window == window {
			return note, true
		}
	}
	return limitNote{}, false
}

// sameReset: providers round a window's reset time differently from one
// reading to the next; within a few minutes it is the same window.
func sameReset(a, b time.Time) bool { return a.Sub(b).Abs() <= 5*time.Minute }

var windowLength = regexp.MustCompile(`(\d+)\s*(min|h|d)$`)

// windowHours is a window's length from its label's end: "7d", "5h",
// "Sonnet · 7d". 0 when the label says none ("Free/day" has no reset).
func windowHours(label string) float64 {
	match := windowLength.FindStringSubmatch(strings.TrimSpace(label))
	if match == nil {
		return 0
	}
	n, _ := strconv.ParseFloat(match[1], 64)
	switch match[2] {
	case "min":
		return n / 60
	case "h":
		return n
	}
	return n * 24
}

// Limit is one subscription window as the Usage page shows it. Percents are
// of the window's whole allowance; times are UTC.
type Limit struct {
	Connection string    `json:"connection"`
	Name       string    `json:"name"`   // the connection's name
	Window     string    `json:"window"` // its label: "7d", "Sonnet · 7d"
	Hours      float64   `json:"hours"`  // the window's length
	Start      time.Time `json:"start"`
	Reset      time.Time `json:"reset"`
	Checked    time.Time `json:"checked"` // the last reading
	// Renewed: the window reset since the last reading, which was of the
	// one before; Left is then the whole allowance, nothing read yet.
	Renewed bool    `json:"renewed,omitempty"`
	Left    float64 `json:"left"` // percent left at Checked
	// Even is what would be left at Checked using the window evenly, to
	// reach 0 exactly at the reset.
	Even   float64      `json:"even"`
	Points []LimitPoint `json:"points"` // the readings in this window
	// Rate is the percent used an hour since the window started; Recent the
	// same over the last day of readings, 0 when there are too few.
	Rate   float64 `json:"rate"`
	Recent float64 `json:"recent,omitempty"`
	// EmptyAt is when the window runs out at Rate, when that is before the
	// reset; LeftAtReset what is left then at Rate (0 when it runs out).
	EmptyAt     time.Time `json:"emptyAt,omitzero"`
	LeftAtReset float64   `json:"leftAtReset"`
	// PerHour is the percent an hour that can be used from Checked on and
	// still last until the reset.
	PerHour float64 `json:"perHour"`
	// The words both the desktop and the phone show, in the time zone of
	// the computer that keeps the ledger.
	Title      string `json:"title"`      // "Weekly", "5-hour", "Sonnet · weekly"
	Status     string `json:"status"`     // "out", "fast", "on", "spare"
	StatusText string `json:"statusText"` // "Runs out early"…
	Advice     string `json:"advice"`     // where the pace leads, and how much to use
	Budget     string `json:"budget"`     // "21% a day", "9% an hour": what lasts until the reset
	ResetText  string `json:"resetText"`  // "Sun 14:00 · in 2 d 6 h"
	// CatchUp is when an even pace comes down to what is left now, for a
	// window used faster than even: pausing until then puts it back on pace.
	CatchUp time.Time `json:"catchUp,omitzero"`
	// Days are the window's calendar days: what each used, and from now
	// on the most each can use for the window to last.
	Days []LimitDay `json:"days"`
}

// LimitDay is one calendar day of a window. Percents are of the window's
// whole allowance.
type LimitDay struct {
	Date  string  `json:"date"`  // 2006-01-02
	Label string  `json:"label"` // "Thu"
	Used  float64 `json:"used"`  // used that day, from the readings
	Even  float64 `json:"even"`  // an even pace's share of the day
	// Plan is the most to use that day (the rest of it, today) for the
	// window to last until the reset, at an even pace from now on.
	Plan  float64 `json:"plan"`
	Today bool    `json:"today,omitempty"`
	Ahead bool    `json:"ahead,omitempty"` // the day is still to come
}

// LimitPoint is one reading drawn on the chart.
type LimitPoint struct {
	Time time.Time `json:"t"`
	Left float64   `json:"left"`
}

// Limits are the subscription windows last read, with their pace at now:
// the weekly windows first, then the shorter ones, each connection's
// together.
func (ledger *Ledger) Limits(names Names, now time.Time) []Limit {
	if ledger == nil || ledger.limits == nil {
		return nil
	}
	log := ledger.limits
	log.mu.Lock()
	notes := append([]limitNote(nil), log.notes...)
	log.mu.Unlock()
	type key struct{ connection, window string }
	latest := map[key]limitNote{}
	var order []key
	for _, note := range notes {
		k := key{note.Connection, note.Window}
		if _, ok := latest[k]; !ok {
			order = append(order, k)
		}
		latest[k] = note
	}
	var limits []Limit
	for _, k := range order {
		last := latest[k]
		hours := windowHours(k.window)
		window := time.Duration(hours * float64(time.Hour))
		limit := Limit{Connection: k.connection, Window: k.window, Hours: hours, Reset: last.Reset, Checked: last.Time, Left: last.Left}
		if names != nil {
			limit.Name = names("connection", k.connection)
			if limit.Name == "" && k.connection != "" {
				continue // removed from Settings: its windows say nothing of now (#593)
			}
		}
		if !last.Reset.After(now) {
			// Reset since: a new window, untouched as far as 1loop knows.
			limit.Renewed, limit.Left = true, 100
			for !limit.Reset.After(now) {
				limit.Reset = limit.Reset.Add(window)
			}
			limit.Checked = limit.Reset.Add(-window)
		}
		limit.Start = limit.Reset.Add(-window)
		if !limit.Renewed {
			for _, note := range notes {
				if note.Connection == k.connection && note.Window == k.window && sameReset(note.Reset, last.Reset) && !note.Time.Before(limit.Start) {
					limit.Points = append(limit.Points, LimitPoint{Time: note.Time, Left: note.Left})
				}
			}
		}
		limit.pace(now)
		limit.days(now)
		limit.describe(now)
		limits = append(limits, limit)
	}
	sort.SliceStable(limits, func(i, j int) bool {
		if limits[i].Hours != limits[j].Hours {
			return limits[i].Hours > limits[j].Hours
		}
		return limits[i].Name < limits[j].Name
	})
	return limits
}

// HideLimits takes the windows of the connections hidden says out of the
// report: a disabled account's last readings stay in the file but are not
// read again, so they say nothing of now. What it spent stays.
func (report *Report) HideLimits(hidden func(connection string) bool) {
	report.Limits = slices.DeleteFunc(report.Limits, func(limit Limit) bool { return hidden(limit.Connection) })
}

// pace works the window's pace out from its readings.
func (limit *Limit) pace(now time.Time) {
	total := limit.Reset.Sub(limit.Start).Hours()
	toReset := limit.Reset.Sub(limit.Checked).Hours()
	if total <= 0 {
		return
	}
	limit.Even = math.Max(0, math.Min(100, 100*toReset/total))
	if elapsed := limit.Checked.Sub(limit.Start).Hours(); elapsed > 0.05 {
		limit.Rate = math.Max(0, 100-limit.Left) / elapsed
	}
	// The last day of readings, when they span at least two hours.
	if n := len(limit.Points); n >= 2 {
		last := limit.Points[n-1]
		for _, point := range limit.Points {
			if span := last.Time.Sub(point.Time).Hours(); span >= 2 && span <= 24 {
				limit.Recent = math.Max(0, point.Left-last.Left) / span
				break
			}
		}
	}
	if toReset > 0 {
		limit.PerHour = limit.Left / toReset
	}
	limit.LeftAtReset = limit.Left
	if limit.Rate > 0 {
		limit.LeftAtReset = math.Max(0, limit.Left-limit.Rate*toReset)
		if hours := limit.Left / limit.Rate; hours < toReset {
			limit.EmptyAt = limit.Checked.Add(time.Duration(hours * float64(time.Hour))).UTC().Truncate(time.Minute)
		}
	}
}

// describe words the window's pace.
func (limit *Limit) describe(now time.Time) {
	daily := limit.Hours >= 24
	unit, scale := "an hour", 1.0
	if daily {
		unit, scale = "a day", 24
	}
	rate := func(perHour float64) string { return Percent(perHour*scale) + " " + unit }
	limit.Title = windowTitle(limit.Window)
	limit.Budget = rate(limit.PerHour)
	reset := limit.Reset.In(now.Location())
	limit.ResetText = clock(reset, now) + " · in " + span(limit.Reset.Sub(now))
	gap := limit.Even - limit.Left
	switch {
	case limit.Renewed:
		limit.Status, limit.StatusText = "spare", "Just reset"
		limit.Advice = "This window reset " + clock(limit.Start.In(now.Location()), now) + ". Its pace shows once 1loop reads it again, after your next turn."
		return
	case !limit.EmptyAt.IsZero():
		limit.Status, limit.StatusText = "out", "Runs out early"
		limit.Advice = fmt.Sprintf("At your pace since the window opened (%s), it runs out %s, %s before the reset. To make it last, keep under %s.",
			rate(limit.Rate), clock(limit.EmptyAt.In(now.Location()), now), span(limit.Reset.Sub(limit.EmptyAt)), limit.Budget)
	case gap > 5:
		limit.Status, limit.StatusText = "fast", "Faster than even"
		limit.Advice = fmt.Sprintf("You are %s ahead of an even pace. At this pace, about %s is left at the reset; to stay even, keep under %s.",
			Points(gap), Percent(limit.LeftAtReset), limit.Budget)
	case gap < -10:
		limit.Status, limit.StatusText = "spare", "Room to spare"
		limit.Advice = fmt.Sprintf("You are %s under an even pace: about %s would be left unused at the reset. You can use up to %s.",
			Points(-gap), Percent(limit.LeftAtReset), limit.Budget)
	default:
		limit.Status, limit.StatusText = "on", "On pace"
		limit.Advice = fmt.Sprintf("Close to an even pace: about %s is left at the reset. Up to %s lasts until then.", Percent(limit.LeftAtReset), limit.Budget)
	}
	// Used faster than even: the even pace comes down to what is left at
	// the moment the window has that much of its time left.
	if total := limit.Reset.Sub(limit.Start); gap > 0.5 && total > 0 {
		catchUp := limit.Reset.Add(-time.Duration(limit.Left / 100 * float64(total)))
		if catchUp.After(limit.Checked) {
			limit.CatchUp = catchUp.UTC().Truncate(time.Minute)
			limit.Advice += " Or pause until " + clock(catchUp.In(now.Location()), now) + ": the even pace catches up with you then."
		}
	}
	if daily && limit.Status != "spare" {
		for _, day := range limit.Days {
			if day.Today && day.Plan > 0 {
				limit.Advice += " Today, up to " + Percent(day.Plan) + " more; then up to " + Percent(limit.PerHour*24) + " a full day."
				break
			}
		}
	}
	if limit.Recent > 0 {
		limit.Advice += " Over the last day of readings: " + rate(limit.Recent) + "."
	}
}

// windowTitle names a window from its label: "7d" is "Weekly", "Sonnet ·
// 7d" "Sonnet · weekly".
func windowTitle(label string) string {
	prefix, length := "", strings.TrimSpace(label)
	if i := strings.LastIndex(label, " · "); i >= 0 {
		prefix, length = label[:i]+" · ", label[i+len(" · "):]
	}
	name := map[string]string{"7d": "weekly", "1d": "daily", "5h": "5-hour", "30d": "monthly"}[length]
	if name == "" {
		name = length + " window"
	}
	if prefix == "" {
		return strings.ToUpper(name[:1]) + name[1:]
	}
	return prefix + name
}

// Percent is a share of a window: "64%", "0.5%".
func Percent(value float64) string {
	if value > 0 && value < 1 {
		return fmt.Sprintf("%.1f%%", value)
	}
	return fmt.Sprintf("%.0f%%", value)
}

// Points is a difference of percents: "6 points".
func Points(value float64) string {
	if value < 1.5 {
		return fmt.Sprintf("%.1f points", value)
	}
	return fmt.Sprintf("%.0f points", value)
}

// clock is a moment: "14:20" today, "Sat 18:40" within the week, else a date.
func clock(at, now time.Time) string {
	switch {
	case at.Year() == now.Year() && at.YearDay() == now.YearDay():
		return "today " + at.Format("15:04")
	case at.Sub(now).Abs() < 6*24*time.Hour:
		return at.Format("Mon 15:04")
	}
	return at.Format("2 Jan 15:04")
}

// span is a duration in days and hours, or hours and minutes: "2 d 6 h".
func span(d time.Duration) string {
	d = d.Abs().Round(time.Minute)
	days, hours, minutes := int(d.Hours())/24, int(d.Hours())%24, int(d.Minutes())%60
	switch {
	case days > 0 && hours > 0:
		return fmt.Sprintf("%d d %d h", days, hours)
	case days > 0:
		return fmt.Sprintf("%d d", days)
	case hours > 0 && minutes > 0:
		return fmt.Sprintf("%d h %d min", hours, minutes)
	case hours > 0:
		return fmt.Sprintf("%d h", hours)
	}
	return fmt.Sprintf("%d min", minutes)
}

// leftAt is what the readings say was left at a moment: the window starts
// whole, and is straight between two readings.
func (limit *Limit) leftAt(at time.Time) float64 {
	previous := LimitPoint{Time: limit.Start, Left: 100}
	for _, point := range limit.Points {
		if !point.Time.After(at) {
			previous = point
			continue
		}
		span := point.Time.Sub(previous.Time).Seconds()
		if span <= 0 {
			return point.Left
		}
		share := at.Sub(previous.Time).Seconds() / span
		return previous.Left + (point.Left-previous.Left)*share
	}
	if limit.Renewed {
		return 100
	}
	return math.Min(previous.Left, limit.Left)
}

// days cuts the window into calendar days (in now's time zone).
func (limit *Limit) days(now time.Time) {
	total := limit.Reset.Sub(limit.Start)
	if total <= 0 || limit.Hours < 24 {
		return
	}
	start := limit.Start.In(now.Location())
	day := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, now.Location())
	for ; day.Before(limit.Reset); day = day.AddDate(0, 0, 1) {
		from, to := day, day.AddDate(0, 0, 1)
		if from.Before(limit.Start) {
			from = limit.Start
		}
		if to.After(limit.Reset) {
			to = limit.Reset
		}
		entry := LimitDay{Date: day.Format("2006-01-02"), Label: day.Format("Mon"),
			Even: 100 * to.Sub(from).Seconds() / total.Seconds()}
		if from.Before(limit.Checked) {
			end := to
			if end.After(limit.Checked) {
				end = limit.Checked
			}
			entry.Used = math.Max(0, limit.leftAt(from)-limit.leftAt(end))
		}
		if to.After(limit.Checked) {
			planFrom := from
			if planFrom.Before(limit.Checked) {
				planFrom = limit.Checked
			}
			entry.Plan = limit.PerHour * to.Sub(planFrom).Hours()
			entry.Today = !from.After(limit.Checked)
			entry.Ahead = from.After(limit.Checked)
		}
		limit.Days = append(limit.Days, entry)
	}
}
