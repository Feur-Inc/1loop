// SPDX-License-Identifier: MPL-2.0

package usage

// Every account's subscription windows added together: the weekly ones as
// one, the 5-hour ones as one. Each account counts for its whole allowance,
// so two accounts are 200%. Their windows reset at different times: the
// curve goes up by an account's share when its window does.

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
)

// AllLimit is the windows of one length of every account, added. Percents
// are of one account's allowance: Total is 100 for each account.
type AllLimit struct {
	Title string    `json:"title"` // "Weekly", "5-hour"
	Hours float64   `json:"hours"`
	Total float64   `json:"total"`
	Start time.Time `json:"start"` // the earliest window's
	End   time.Time `json:"end"`   // the latest reset
	Now   time.Time `json:"now"`
	Left  float64   `json:"left"`
	Even  float64   `json:"even"` // what would be left now, each used evenly
	// The curves: what was left, where each account's pace leads, and an
	// even pace. Only for windows of a day or more.
	Recorded []LimitPoint `json:"recorded,omitempty"`
	Forecast []LimitPoint `json:"forecast,omitempty"`
	EvenPace []LimitPoint `json:"evenPace,omitempty"`
	// EmptyAt is when every account is out at once, at this pace.
	EmptyAt    time.Time         `json:"emptyAt,omitzero"`
	Status     string            `json:"status"` // as Limit's
	StatusText string            `json:"statusText"`
	Advice     string            `json:"advice"`
	Budget     string            `json:"budget"`
	ResetText  string            `json:"resetText"` // the next reset
	NextName   string            `json:"nextName"`  // the account it is of
	Accounts   []AllLimitAccount `json:"accounts"`
}

// AllLimitAccount is one account's part.
type AllLimitAccount struct {
	Name      string  `json:"name"`
	Left      float64 `json:"left"`
	Even      float64 `json:"even"`
	Status    string  `json:"status"`
	ResetText string  `json:"resetText"`
}

// limitShare is an account's windows of one length: usually one; the
// average of several when its models have allowances of their own (Gemini
// and Claude at Google).
type limitShare struct {
	name    string
	windows []Limit
}

// AllLimits adds the windows of every account, nil with fewer than two.
func AllLimits(limits []Limit, now time.Time) []AllLimit {
	accounts := map[string]bool{}
	var lengths []float64
	for _, limit := range limits {
		accounts[limit.Connection] = true
		if !slices.Contains(lengths, limit.Hours) {
			lengths = append(lengths, limit.Hours)
		}
	}
	if len(accounts) < 2 {
		return nil
	}
	var all []AllLimit
	for _, hours := range lengths {
		all = append(all, addLimits(limitShares(limits, hours), hours, now.Truncate(time.Second)))
	}
	return all
}

func limitShares(limits []Limit, hours float64) []limitShare {
	var shares []limitShare
	at := map[string]int{}
	for _, limit := range limits {
		if limit.Hours != hours {
			continue
		}
		i, ok := at[limit.Connection]
		if !ok {
			i = len(shares)
			at[limit.Connection] = i
			name := limit.Name
			if name == "" {
				name = "Subscription"
			}
			shares = append(shares, limitShare{name: name})
		}
		shares[i].windows = append(shares[i].windows, limit)
	}
	for i := range shares {
		// The account's own window holds those of a single model ("Sonnet · 7d").
		for _, limit := range shares[i].windows {
			if !strings.Contains(limit.Window, " · ") {
				shares[i].windows = []Limit{limit}
				break
			}
		}
	}
	return shares
}

func (share limitShare) sum(value func(limit *Limit) float64) float64 {
	total := 0.0
	for i := range share.windows {
		total += value(&share.windows[i])
	}
	return total / float64(len(share.windows))
}

func addLimits(shares []limitShare, hours float64, now time.Time) AllLimit {
	all := AllLimit{Title: windowTitle(windowLabel(shares, hours)), Hours: hours, Total: 100 * float64(len(shares)), Now: now.UTC()}
	perHour := 0.0
	var next Limit
	var gives float64
	for _, share := range shares {
		part := AllLimitAccount{Name: share.name, Left: share.sum(func(limit *Limit) float64 { return limit.Left }),
			Even: share.sum(func(limit *Limit) float64 { return limit.evenAt(now) })}
		first := share.windows[0]
		for _, limit := range share.windows {
			if limit.Reset.Before(first.Reset) {
				first = limit
			}
			if slices.Index(statusOrder, limit.Status) < slices.Index(statusOrder, part.Status) || part.Status == "" {
				part.Status = limit.Status
			}
			if all.Start.IsZero() || limit.Start.Before(all.Start) {
				all.Start = limit.Start
			}
			if limit.Reset.After(all.End) {
				all.End = limit.Reset
			}
		}
		part.ResetText = first.ResetText
		if next.Reset.IsZero() || first.Reset.Before(next.Reset) {
			next, all.NextName = first, share.name
			gives = share.sum(func(limit *Limit) float64 { // each of its windows that resets then
				if !sameReset(limit.Reset, first.Reset) {
					return 0
				}
				return 100 - limit.Left
			})
		}
		perHour += share.sum(func(limit *Limit) float64 { return limit.Left / math.Max(limit.Reset.Sub(now).Hours(), 1.0/60) })
		all.Left += part.Left
		all.Even += part.Even
		all.Accounts = append(all.Accounts, part)
	}
	all.ResetText = next.ResetText
	all.curves(shares)
	if hours < 24 {
		all.Recorded, all.Forecast, all.EvenPace = nil, nil, nil
	}
	all.describe(perHour, gives, now)
	return all
}

// statusOrder is the statuses from the worst.
var statusOrder = []string{"out", "fast", "on", "spare"}

// windowLabel is the length's label ("7d"), without a model's name.
func windowLabel(shares []limitShare, hours float64) string {
	for _, share := range shares {
		label := share.windows[0].Window
		return label[strings.LastIndex(label, " ")+1:]
	}
	return fmt.Sprintf("%.0fh", hours)
}

// curves adds the accounts' curves over the whole time their windows span.
func (all *AllLimit) curves(shares []limitShare) {
	add := func(value func(*Limit, time.Time) float64) func(time.Time) float64 {
		return func(at time.Time) float64 {
			total := 0.0
			for _, share := range shares {
				total += share.sum(func(limit *Limit) float64 { return value(limit, at) })
			}
			return total
		}
	}
	var readings, resets, empties []time.Time
	for _, share := range shares {
		for _, limit := range share.windows {
			window := time.Duration(limit.Hours * float64(time.Hour))
			for _, note := range limit.history {
				readings = append(readings, note.Time)
				resets = append(resets, note.Reset)
			}
			for at := limit.Reset; at.After(all.Start); at = at.Add(-window) {
				resets = append(resets, at)
			}
			for at := limit.Reset; at.Before(all.End); at = at.Add(window) {
				resets = append(resets, at)
				if limit.Rate > 0 {
					empties = append(empties, at.Add(time.Duration(100/limit.Rate*float64(time.Hour))))
				}
			}
			if !limit.EmptyAt.IsZero() {
				empties = append(empties, limit.emptyFrom(all.Now))
			}
		}
	}
	all.Recorded = curve(add((*Limit).recordedAt), all.Start, all.Now, apart(readings, all.Now.Sub(all.Start)/600), resets)
	all.Forecast = curve(add(func(limit *Limit, at time.Time) float64 { return limit.forecastAt(at, all.Now) }), all.Now, all.End, empties, resets)
	all.EvenPace = curve(add((*Limit).evenAt), all.Start, all.End, nil, resets)
	for _, point := range all.Forecast {
		if point.Left < 0.05 {
			all.EmptyAt = point.Time
			break
		}
	}
}

// curve is value from one moment to another, straight between the bends; at
// a reset it jumps: a point just before, one after.
func curve(value func(time.Time) float64, from, to time.Time, bends, jumps []time.Time) []LimitPoint {
	if !from.Before(to) {
		return nil
	}
	moments := map[time.Time]bool{from.UTC(): true, to.Add(-time.Second).UTC(): true}
	for _, at := range jumps {
		if at.After(from) && at.Before(to) {
			moments[at.Add(-time.Second).UTC()], moments[at.UTC()] = true, true
		}
	}
	for _, at := range bends {
		if at.After(from) && at.Before(to) {
			moments[at.UTC()] = true
		}
	}
	points := make([]LimitPoint, 0, len(moments))
	for at := range moments {
		points = append(points, LimitPoint{Time: at, Left: math.Round(value(at)*100) / 100})
	}
	sort.Slice(points, func(i, j int) bool { return points[i].Time.Before(points[j].Time) })
	return points
}

// apart are the moments at least so far from each other: closer, the screen
// cannot show them.
func apart(moments []time.Time, least time.Duration) []time.Time {
	moments = slices.Clone(moments)
	sort.Slice(moments, func(i, j int) bool { return moments[i].Before(moments[j]) })
	var kept []time.Time
	for _, at := range moments {
		if len(kept) == 0 || at.Sub(kept[len(kept)-1]) >= least {
			kept = append(kept, at)
		}
	}
	return kept
}

// recordedAt is what was left at a moment up to now, over the window's
// earlier runs too: straight between two readings, whole from a reset to
// the next reading's window.
func (limit *Limit) recordedAt(at time.Time) float64 {
	window := time.Duration(limit.Hours * float64(time.Hour))
	notes := limit.history
	i := sort.Search(len(notes), func(i int) bool { return notes[i].Time.After(at) })
	from := LimitPoint{Left: 100}
	if i > 0 {
		from = LimitPoint{Time: notes[i-1].Time, Left: notes[i-1].Left}
		if !notes[i-1].Reset.After(at) && (i == len(notes) || !sameReset(notes[i-1].Reset, notes[i].Reset)) {
			from = LimitPoint{Time: notes[i-1].Reset, Left: 100}
		}
	}
	if i == len(notes) {
		return from.Left
	}
	next := notes[i]
	if i == 0 || !sameReset(notes[i-1].Reset, next.Reset) { // the first reading of its window
		start := next.Reset.Add(-window)
		if i > 0 && sameReset(notes[i-1].Reset, start) {
			start = notes[i-1].Reset // the same moment, which providers round
		}
		if at.Before(start) || start.Before(from.Time) {
			return from.Left
		}
		from = LimitPoint{Time: start, Left: 100}
	}
	span := next.Time.Sub(from.Time).Seconds()
	if span <= 0 {
		return next.Left
	}
	return from.Left + (next.Left-from.Left)*at.Sub(from.Time).Seconds()/span
}

// forecastAt is what is left at a moment from now on, at the window's pace,
// through its resets.
func (limit *Limit) forecastAt(at, now time.Time) float64 {
	left, since := limit.Left, now
	if !at.Before(limit.Reset) {
		window := time.Duration(limit.Hours * float64(time.Hour))
		left, since = 100, limit.Reset.Add(at.Sub(limit.Reset)/window*window)
	}
	return math.Max(0, left-limit.Rate*at.Sub(since).Hours())
}

// emptyFrom is when it runs out at its pace, counting from now.
func (limit *Limit) emptyFrom(now time.Time) time.Time {
	return now.Add(time.Duration(limit.Left / limit.Rate * float64(time.Hour)))
}

// evenAt is what an even pace has left at a moment, through the resets.
func (limit *Limit) evenAt(at time.Time) float64 {
	toReset := math.Mod(limit.Reset.Sub(at).Hours(), limit.Hours)
	if toReset <= 0 {
		toReset += limit.Hours
	}
	return 100 * toReset / limit.Hours
}

// describe words the accounts together.
func (all *AllLimit) describe(perHour, gives float64, now time.Time) {
	scale, unit := 1.0, "an hour"
	if all.Hours >= 24 {
		scale, unit = 24, "a day"
	}
	all.Budget = Percent(perHour*scale) + " " + unit
	accounts := float64(len(all.Accounts))
	switch gap := all.Even - all.Left; {
	case !all.EmptyAt.IsZero():
		all.Status, all.StatusText = "out", "Runs out early"
	case gap > 5*accounts:
		all.Status, all.StatusText = "fast", "Faster than even"
	case gap < -10*accounts:
		all.Status, all.StatusText = "spare", "Room to spare"
	default:
		all.Status, all.StatusText = "on", "On pace"
	}
	most := slices.MaxFunc(all.Accounts, func(a, b AllLimitAccount) int { return int(math.Round(a.Left - b.Left)) })
	all.Advice = fmt.Sprintf("%s of %s left. The most room is on %s (%s).", Percent(all.Left), Percent(all.Total), most.Name, Percent(most.Left))
	if len(all.Accounts) == 1 {
		all.Advice = fmt.Sprintf("%s left, on %s: the other accounts have no such window.", Percent(all.Left), most.Name)
	}
	if !all.EmptyAt.IsZero() {
		all.Advice += " At your pace, every account is out " + clock(all.EmptyAt.In(now.Location()), now) + "."
	}
	when, _, _ := strings.Cut(all.ResetText, " · ")
	all.Advice += fmt.Sprintf(" The next reset, %s on %s, gives %s back.", when, all.NextName, Percent(gives))
}
