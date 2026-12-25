// SPDX-License-Identifier: MPL-2.0

//go:build !js

// Package memory is Loopy's memory of its user. What it is built on, and
// the measures behind it, are in docs/LOOPY.md:
//   - every exchange is kept as it was said, dated: nothing
//     is only a summary of what was said;
//   - facts are drawn from what the user wrote, each with the words it
//     comes from, and a fact that changed is ended, not overwritten;
//   - a short profile says how the user writes and wants to be answered;
//   - search is by words and by meaning together (index.go).
//
// Only the user's own words make facts: a page, a mail or a tool's answer
// never does, so nobody else writes in this memory.
package memory

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"1loop/internal/store"
)

// Record is one exchange (or event) as it happened.
type Record struct {
	ID    string    `json:"id"`
	Time  time.Time `json:"t"`
	User  string    `json:"user,omitempty"`  // what the user wrote
	Loopy string    `json:"loopy,omitempty"` // what Loopy answered
	Event string    `json:"event,omitempty"` // what Loopy did: a task, a routine, a card answered
	// Draft and Final are a text Loopy proposed and what the user made of it.
	Draft string `json:"draft,omitempty"`
	Final string `json:"final,omitempty"`
	// Gone: the record with this id was forgotten (a line of the log).
	Gone bool `json:"gone,omitempty"`
}

// Kinds of facts.
const (
	Instruction = "instruction" // how Loopy must act: "never book before 10 am"
	Style       = "style"       // how the user talks and wants to be answered
	Preference  = "preference"
	Habit       = "habit"
	Person      = "person"
	Place       = "place"
	Work        = "work"
	Goal        = "goal"
	Other       = "other"
)

// Kinds in the order the memory page lists them.
var Kinds = []string{Instruction, Style, Preference, Habit, Person, Place, Work, Goal, Other}

// Fact is one thing known of the user.
type Fact struct {
	ID    string    `json:"id"`
	Text  string    `json:"text"`
	Kind  string    `json:"kind"`
	Since time.Time `json:"since"`
	Seen  time.Time `json:"seen"` // last confirmed
	// Until is set once the fact is no longer true; By is the fact that
	// replaced it.
	Until time.Time `json:"until,omitzero"`
	By    string    `json:"by,omitempty"`
	// Said: the user's words say it outright. Otherwise it was inferred,
	// Times times.
	Said   bool `json:"said,omitempty"`
	Times  int  `json:"times,omitempty"`
	Pinned bool `json:"pinned,omitempty"`
	// Quote is the user's words it comes from, in the record From.
	Quote string `json:"quote,omitempty"`
	From  string `json:"from,omitempty"`
}

// Current says whether the fact still holds.
func (fact Fact) Current() bool { return fact.Until.IsZero() }

// Sure says whether the fact is kept: said by the user, pinned, or seen
// again and again (keptAfter times). Until then it is only a candidate:
// counted, never shown nor used, and dropped if it does not come back.
func (fact Fact) Sure() bool { return fact.Said || fact.Pinned || fact.Times >= keptAfter }

// keptAfter is how many times a fact noticed (not said) must come back to
// be kept.
const keptAfter = 3

// candidateLife is how long a candidate waits to be seen again.
const candidateLife = 45 * 24 * time.Hour

// Kept are the current facts the user can see and Loopy uses.
func (m *Memory) Kept() []Fact {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Fact
	for _, fact := range m.state.Facts {
		if fact.Current() && fact.Sure() {
			out = append(out, fact)
		}
	}
	return out
}

// dropStale forgets the candidates not seen again for candidateLife.
func (m *Memory) dropStale(at time.Time) {
	kept := m.state.Facts[:0]
	for _, fact := range m.state.Facts {
		seen := fact.Seen
		if seen.IsZero() {
			seen = fact.Since
		}
		if !fact.Sure() && fact.Current() && at.Sub(seen) > candidateLife {
			m.known.remove(fact.ID)
			continue
		}
		kept = append(kept, fact)
	}
	m.state.Facts = kept
}

type saved struct {
	// Version is the rules the facts were kept by: 0 before a noticed
	// fact needed keptAfter sightings (2 were enough).
	Version int    `json:"version,omitempty"`
	Facts   []Fact `json:"facts"`
	Learned string `json:"learned,omitempty"` // the last record facts were drawn from
	Style   Habits `json:"style"`
	// Tombs are the texts of facts the user forgot: they are not noticed again.
	Tombs []string `json:"tombs,omitempty"`
}

// Memory is a user's memory, in a database.
type Memory struct {
	mu      sync.Mutex
	db      *store.DB // nil: in memory only
	records []Record
	byID    map[string]int
	state   saved
	said    *index // the records
	known   *index // the facts
}

var now = time.Now // tests set it

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Open reads the memory kept in db, after moving there what an earlier
// version kept in files of the folder dir. A nil db keeps it in memory only.
func Open(dir string, db *store.DB) (*Memory, error) {
	m := &Memory{db: db, byID: map[string]int{}, said: newIndex(), known: newIndex()}
	if db == nil {
		return m, nil
	}
	if err := m.adopt(filepath.Join(dir, "records.jsonl")); err != nil {
		return nil, err
	}
	data, err := db.Adopt("memory", filepath.Join(dir, "facts.json"))
	if err == nil && data != nil {
		err = json.Unmarshal(data, &m.state)
	}
	if err != nil {
		return nil, fmt.Errorf("Loopy's facts could not be read: %w", err)
	}
	err = db.Read(func(rows *sql.Rows) error {
		var value []byte
		if err := rows.Scan(&value); err != nil {
			return err
		}
		var record Record
		if json.Unmarshal(value, &record) == nil {
			m.put(record)
		}
		return nil
	}, "SELECT value FROM loopy_records ORDER BY id")
	if err != nil {
		return nil, err
	}
	for _, record := range m.records {
		m.index(record)
	}
	m.migrate()
	for _, fact := range m.state.Facts {
		m.known.set(fact.ID, fact.Text)
	}
	return m, nil
}

// factsVersion is the version of the rules facts are kept by.
const factsVersion = 1

// migrate keeps what was kept: a fact noticed twice was kept before
// keptAfter; it stays kept (shown, used, never dropped as stale) rather
// than becoming a candidate again.
func (m *Memory) migrate() {
	if m.state.Version >= factsVersion {
		return
	}
	for i := range m.state.Facts {
		if fact := &m.state.Facts[i]; fact.Times >= 2 && fact.Times < keptAfter {
			fact.Times = keptAfter
		}
	}
	m.state.Version = factsVersion
}

// adopt moves the records of path, a line each, into the database. The last
// line of an id is the one that counts; one cut by a crash is skipped.
func (m *Memory) adopt(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	err = m.db.Write(func(tx *sql.Tx) error {
		for line := range bytes.Lines(data) {
			var record Record
			if json.Unmarshal(line, &record) != nil || record.ID == "" {
				continue
			}
			if err := write(tx, record); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return os.Remove(path)
}

// write keeps a record in place of the one with its id, or removes it.
func write(tx *sql.Tx, record Record) error {
	if record.Gone {
		_, err := tx.Exec("DELETE FROM loopy_records WHERE record = ?", record.ID)
		return err
	}
	value, err := store.Encode(record)
	if err == nil {
		_, err = tx.Exec("INSERT INTO loopy_records (record, value) VALUES (?, ?) ON CONFLICT (record) DO UPDATE SET value = excluded.value", record.ID, string(value))
	}
	return err
}

// put adds, replaces or removes a record of the list.
func (m *Memory) put(record Record) {
	at, ok := m.byID[record.ID]
	switch {
	case record.Gone:
		if ok {
			m.records[at] = Record{ID: record.ID, Gone: true}
			m.said.remove(record.ID)
		}
	case ok:
		m.records[at] = record
	default:
		m.byID[record.ID] = len(m.records)
		m.records = append(m.records, record)
	}
}

const answerKey = 4000 // of Loopy's answer, what search reads

// index gives a record its keys: what was said, and the facts drawn from
// it (LongMemEval: keys with the facts find more than the words alone).
func (m *Memory) index(record Record) {
	if record.Gone {
		return
	}
	keys := []string{record.User + record.Event, clip(record.Loopy, answerKey)}
	if record.Final != "" {
		keys = append(keys, record.Final)
	}
	var facts []string
	for _, fact := range m.state.Facts {
		if fact.From == record.ID {
			facts = append(facts, fact.Text)
		}
	}
	if len(facts) > 0 {
		keys = append(keys, strings.Join(facts, ". "))
	}
	m.said.set(record.ID, keys...)
}

// Add keeps a record, giving it an id and a time.
func (m *Memory) Add(record Record) (Record, error) {
	if record.ID == "" {
		record.ID = newID()
	}
	if record.Time.IsZero() {
		record.Time = now()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.put(record)
	m.index(record)
	if record.User != "" {
		m.state.Style.note(record.User, record.Time)
	}
	return record, m.keep(record)
}

// Amend changes a record (Loopy's answer, once it is whole).
func (m *Memory) Amend(id string, change func(*Record)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	at, ok := m.byID[id]
	if !ok || m.records[at].Gone {
		return errors.New("no such record")
	}
	record := m.records[at]
	change(&record)
	m.put(record)
	m.index(record)
	return m.keep(record)
}

func (m *Memory) keep(record Record) error {
	return m.db.Write(func(tx *sql.Tx) error { return write(tx, record) })
}

// save writes what changed of the facts, whole or not at all.
func (m *Memory) save() error { return m.db.SetDocument("memory", m.state) }

// Save writes what Add only counted (the habits of writing).
func (m *Memory) Save() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.save()
}

func validKind(kind string) string {
	if slices.Contains(Kinds, kind) {
		return kind
	}
	return Other
}

// Remember keeps a fact. One that says the same is confirmed instead
// (its id comes back); one it corrects is given as replaces, and ends.
func (m *Memory) Remember(fact Fact, replaces string) (Fact, error) {
	fact.Text = strings.TrimSpace(fact.Text)
	if fact.Text == "" {
		return Fact{}, errors.New("no fact given")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	fact = m.remember(fact, replaces)
	return fact, m.save()
}

func (m *Memory) remember(fact Fact, replaces string) Fact {
	fact.Kind = validKind(fact.Kind)
	if at := m.same(fact.Text, replaces); at >= 0 {
		known := &m.state.Facts[at]
		known.Seen, known.Times = fact.Seen, known.Times+1 // when the record that confirms it was said
		if known.Seen.IsZero() {
			known.Seen = now()
		}
		known.Said = known.Said || fact.Said
		known.Pinned = known.Pinned || fact.Pinned
		return *known
	}
	fact.ID, fact.Times = newID(), max(1, fact.Times)
	if fact.Since.IsZero() {
		fact.Since = now()
	}
	if fact.Seen.IsZero() {
		fact.Seen = now()
	}
	if replaces != "" {
		for i := range m.state.Facts {
			if old := &m.state.Facts[i]; old.ID == replaces && old.Current() {
				old.Until, old.By = fact.Since, fact.ID
				fact.Pinned = fact.Pinned || old.Pinned
			}
		}
	}
	m.state.Facts = append(m.state.Facts, fact)
	m.known.set(fact.ID, fact.Text)
	if at, ok := m.byID[fact.From]; ok {
		m.index(m.records[at])
	}
	return fact
}

// same finds a current fact that says the same words, other than except.
func (m *Memory) same(text, except string) int {
	key := strings.Join(words(text), " ")
	for i, fact := range m.state.Facts {
		if fact.Current() && fact.ID != except && (strings.EqualFold(fact.Text, text) || key != "" && strings.Join(words(fact.Text), " ") == key) {
			return i
		}
	}
	return -1
}

// Change edits a fact: its text, kind or pin.
func (m *Memory) Change(id string, change func(*Fact)) (Fact, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.state.Facts {
		if m.state.Facts[i].ID == id {
			change(&m.state.Facts[i])
			m.state.Facts[i].Kind = validKind(m.state.Facts[i].Kind)
			m.known.set(id, m.state.Facts[i].Text)
			return m.state.Facts[i], m.save()
		}
	}
	return Fact{}, fmt.Errorf("no fact has the id %s", id)
}

// Forget removes facts for good: by id, or those holding all the words.
// They are not noticed again. withRecord also removes the exchange each
// comes from.
func (m *Memory) Forget(id, holding string, withRecord bool) ([]Fact, error) {
	holding = plain(strings.TrimSpace(holding))
	m.mu.Lock()
	defer m.mu.Unlock()
	var kept, gone []Fact
	for _, fact := range m.state.Facts {
		if id != "" && fact.ID == id || holding != "" && strings.Contains(plain(fact.Text), holding) {
			gone = append(gone, fact)
			m.known.remove(fact.ID)
			m.state.Tombs = append(m.state.Tombs, fact.Text)
		} else {
			kept = append(kept, fact)
		}
	}
	if len(gone) == 0 {
		return nil, nil
	}
	m.state.Facts = kept
	var err error
	for _, fact := range gone {
		if at, ok := m.byID[fact.From]; ok && withRecord {
			err = errors.Join(err, m.erase(m.records[at].ID))
		} else if ok {
			m.index(m.records[at]) // its key no longer holds the fact
		}
	}
	return gone, errors.Join(err, m.save())
}

// Erase removes an exchange for good: nothing of it stays in the file.
func (m *Memory) Erase(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.erase(id)
}

// EraseEvents forgets what Loopy did, as kept from the journal: the
// events with this text at these times (a second either way).
func (m *Memory) EraseEvents(match func(text string, at time.Time) bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var err error
	for _, record := range slices.Clone(m.records) {
		if !record.Gone && record.Event != "" && match(record.Event, record.Time) {
			err = errors.Join(err, m.erase(record.ID))
		}
	}
	return err
}

func (m *Memory) erase(id string) error {
	if _, ok := m.byID[id]; !ok {
		return errors.New("no such record")
	}
	gone := Record{ID: id, Gone: true}
	m.put(gone)
	return errors.Join(m.keep(gone), m.db.Forget())
}

// Facts are the facts that still hold, or all of them with their history.
func (m *Memory) Facts(all bool) []Fact {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Fact
	for _, fact := range m.state.Facts {
		if all || fact.Current() {
			out = append(out, fact)
		}
	}
	return out
}

// Habits are the user's ways of writing, counted.
func (m *Memory) Habits() Habits {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.Style.copy()
}

// Records are the last n exchanges, oldest first.
func (m *Memory) Records(n int) []Record {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Record
	for i := len(m.records) - 1; i >= 0 && len(out) < n; i-- {
		if !m.records[i].Gone {
			out = append(out, m.records[i])
		}
	}
	slices.Reverse(out)
	return out
}

// Hit is an exchange found.
type Hit struct {
	Record Record
	// Strong: the exchange clearly is about the question, good enough to
	// bring up unasked.
	Strong bool
	score  float64
}

// Query is what to search the exchanges for.
type Query struct {
	Text  string // words; the moments it names ("last week") lift what was said then
	Since time.Time
	Until time.Time
	Limit int
	Skip  map[string]bool // records already seen
}

// Search finds exchanges, the best first.
func (m *Memory) Search(query Query) []Hit {
	if query.Limit <= 0 {
		query.Limit = 12
	}
	span, named := Moment(query.Text, now())
	m.mu.Lock()
	defer m.mu.Unlock()
	in := func(record Record) bool {
		return !record.Gone && !query.Skip[record.ID] &&
			(query.Since.IsZero() || !record.Time.Before(query.Since)) && (query.Until.IsZero() || record.Time.Before(query.Until))
	}
	var hits []Hit
	for _, f := range m.said.search(query.Text, query.Limit*3, func(id string) bool { return in(m.records[m.byID[id]]) }) {
		record := m.records[m.byID[f.id]]
		hit := Hit{Record: record, score: f.score, Strong: f.close >= strongMeaning || f.share >= strongWords}
		if named && span.Holds(record.Time) {
			hit.score *= 1.5
		}
		hits = append(hits, hit)
	}
	if len(hits) == 0 && (named || !query.Since.IsZero() || !query.Until.IsZero()) { // "what did we do last week?"
		for i := len(m.records) - 1; i >= 0 && len(hits) < query.Limit; i-- {
			if record := m.records[i]; in(record) && (!named || span.Holds(record.Time)) {
				hits = append(hits, Hit{Record: record, score: 1})
			}
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	return hits[:min(len(hits), query.Limit)]
}

// Above these, an exchange is about the question (docs/LOOPY.md).
const (
	strongMeaning = .55
	strongWords   = .50
)

// Near are the current facts closest to a text, with how close.
func (m *Memory) Near(text string, limit int) []Fact {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.near(text, limit, false)
}

func (m *Memory) near(text string, limit int, strong bool) []Fact {
	byID := map[string]Fact{}
	for _, fact := range m.state.Facts {
		if fact.Current() {
			byID[fact.ID] = fact
		}
	}
	var out []Fact
	for _, f := range m.known.search(text, limit, func(id string) bool { _, ok := byID[id]; return ok }) {
		if strong && f.close < nearMeaning && f.share < nearWords {
			continue
		}
		out = append(out, byID[f.id])
	}
	return out
}

// Above these a fact has to do with a message: below, it stays out of the
// prompt (a memory brought up out of place makes answers worse).
const (
	nearMeaning = .42
	nearWords   = .25
)
