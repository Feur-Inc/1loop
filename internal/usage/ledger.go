// SPDX-License-Identifier: MPL-2.0

// Package usage keeps 1loop's own record of what every model call cost:
// a small ledger of token counts in 1loop's database, priced from a table shipped
// with 1loop (or the user's overrides), and the reports the Usage page
// shows. It holds numbers and identifiers only, never what was said, and
// lives beside the chats on this computer or on the server that ran them,
// so deleting or compacting a chat keeps its history of spend.
package usage

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"1loop/internal/core"
	"1loop/internal/platform"
	"1loop/internal/store"
)

// Record is one model call. Input counts the prompt tokens read fresh: the
// ones read from the provider's cache are CacheRead, the ones written to
// it CacheWrite. Reasoning is the part of Output spent thinking.
type Record struct {
	Time       time.Time `json:"t"`
	Connection string    `json:"conn,omitempty"` // the connection's id
	Provider   string    `json:"provider,omitempty"`
	Model      string    `json:"model"`
	Chat       string    `json:"chat,omitempty"`
	Parent     string    `json:"parent,omitempty"` // a subchat's parent chat
	Turn       string    `json:"turn,omitempty"`   // one run of the chat: a prompt and the work it caused
	Project    string    `json:"project,omitempty"`
	Branch     string    `json:"branch,omitempty"`
	Tokens
	// Cost is what the provider itself said the call cost (OpenRouter), in
	// US dollars; nil prices it from the table.
	Cost *float64 `json:"cost,omitempty"`
	// Calls is how many calls this record adds up, for those of one day kept
	// together once they are old (rollUp); 0 for a call.
	Calls int `json:"calls,omitempty"`
}

// Tokens are a call's token counts, as its provider reported them.
type Tokens struct {
	Input      int `json:"in,omitempty"`
	Output     int `json:"out,omitempty"`
	CacheRead  int `json:"cr,omitempty"`
	CacheWrite int `json:"cw,omitempty"`
	Reasoning  int `json:"rs,omitempty"`
}

// Total is every token the call read or wrote.
func (tokens Tokens) Total() int {
	return tokens.Input + tokens.Output + tokens.CacheRead + tokens.CacheWrite
}

func (tokens *Tokens) add(other Tokens) {
	tokens.Input += other.Input
	tokens.Output += other.Output
	tokens.CacheRead += other.CacheRead
	tokens.CacheWrite += other.CacheWrite
	tokens.Reasoning += other.Reasoning
}

// Ledger is the record of calls. The last detailDays keep each call; the
// ones before are added up by day.
type Ledger struct {
	mu      sync.Mutex
	db      *store.DB          // nil: in memory only
	records []Record           // by time
	byChat  map[string][]int32 // where a chat's calls are in records, and its subchats' under the parent's id with "/"
	added   []func(Record)
	limits  *limitLog // the subscription windows read over time (limits.go)
}

// Open reads the ledger an earlier version kept at path, usage.jsonl; a
// missing file is an empty ledger, and a line that cannot be read (a write
// cut short) is skipped. What is added to it stays in memory.
func Open(path string) *Ledger {
	ledger := &Ledger{limits: openLimits("")}
	if path != "" {
		ledger.limits = openLimits(filepath.Join(filepath.Dir(path), limitsFile))
	}
	file, err := os.Open(path)
	if err != nil {
		return ledger
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		var record Record
		if json.Unmarshal(scanner.Bytes(), &record) == nil && !record.Time.IsZero() {
			ledger.records = append(ledger.records, record)
		}
	}
	ledger.arrange()
	return ledger
}

const ledgerFile, limitsFile = "usage.jsonl", "usage-limits.jsonl"

// OpenIn reads the ledger kept in db, after moving there what an earlier
// version kept in files of the folder dir.
func OpenIn(db *store.DB, dir string, now time.Time) (*Ledger, error) {
	if db == nil {
		return Open(""), nil
	}
	if err := adopt(db, dir); err != nil {
		return Open(""), err
	}
	ledger := Open("")
	ledger.db, ledger.limits.db = db, db
	err := db.Read(func(rows *sql.Rows) error {
		var value []byte
		if err := rows.Scan(&value); err != nil {
			return err
		}
		var record Record
		if json.Unmarshal(value, &record) == nil {
			ledger.records = append(ledger.records, record)
		}
		return nil
	}, "SELECT value FROM usage_calls ORDER BY at")
	if err == nil {
		err = ledger.limits.read(now)
	}
	if err == nil {
		err = ledger.rollUp(now)
	}
	ledger.arrange()
	return ledger, err
}

// adopt moves the files into the database, all of both or nothing. A call
// already there, from a move cut off before the files went, is not counted
// twice.
func adopt(db *store.DB, dir string) error {
	calls, limits := filepath.Join(dir, ledgerFile), filepath.Join(dir, limitsFile)
	old := Open(calls)
	if len(old.records)+len(old.limits.notes) > 0 {
		known := map[string]bool{}
		err := db.Read(func(rows *sql.Rows) error {
			var value string
			err := rows.Scan(&value)
			known[value] = true
			return err
		}, "SELECT value FROM usage_calls UNION ALL SELECT value FROM usage_limits")
		if err != nil {
			return err
		}
		there := func(v any) bool {
			value, _ := store.Encode(v)
			return known[string(value)]
		}
		err = db.Write(func(tx *sql.Tx) error {
			if err := insertCalls(tx, slices.DeleteFunc(old.records, func(record Record) bool { return there(record) })); err != nil {
				return err
			}
			return insertNotes(tx, slices.DeleteFunc(old.limits.notes, func(note limitNote) bool { return there(note) }))
		})
		if err != nil {
			return err
		}
	}
	return errors.Join(remove(calls), remove(limits))
}

func remove(path string) error {
	if err := os.Remove(path); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func insertCalls(tx *sql.Tx, records []Record) error {
	insert, err := tx.Prepare("INSERT INTO usage_calls (at, value) VALUES (?, ?)")
	if err != nil {
		return err
	}
	defer insert.Close()
	for _, record := range records {
		value, err := store.Encode(record)
		if err != nil {
			return err
		}
		if _, err := insert.Exec(record.Time.UnixMilli(), string(value)); err != nil {
			return err
		}
	}
	return nil
}

// detailDays is how long each call is kept: the longest period of the Usage
// page, a month, beside the one before it.
const detailDays = 92

// rollUp adds up the calls older than detailDays, those of one day that a
// report never tells apart: the same chat, model, connection, project and
// branch. Costs stay the same, a price being by token.
func (ledger *Ledger) rollUp(now time.Time) error {
	limit := time.Date(now.Year(), now.Month(), now.Day()-detailDays, 0, 0, 0, 0, now.Location())
	type key struct {
		day    string
		record Record
		priced bool
	}
	days := map[key]*Record{}
	var kept, rolled []Record
	single := false
	for _, record := range ledger.records {
		if !record.Time.Before(limit) {
			kept = append(kept, record)
			continue
		}
		single = single || record.Calls == 0
		same := record
		same.Time, same.Turn, same.Tokens, same.Cost, same.Calls = time.Time{}, "", Tokens{}, nil, 0
		at := key{record.Time.In(now.Location()).Format(time.DateOnly), same, record.Cost != nil}
		day := days[at]
		if day == nil {
			day = &same
			if at.priced {
				day.Cost = new(float64)
			}
			days[at] = day
		}
		day.Tokens.add(record.Tokens)
		day.Calls += max(record.Calls, 1)
		if at.priced {
			*day.Cost += *record.Cost
		}
		if record.Time.After(day.Time) {
			day.Time = record.Time
		}
	}
	if !single {
		return nil
	}
	for _, day := range days {
		rolled = append(rolled, *day)
	}
	sort.Slice(rolled, func(i, j int) bool { return rolled[i].Time.Before(rolled[j].Time) })
	err := ledger.db.Write(func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM usage_calls WHERE at < ?", limit.UnixMilli()); err != nil {
			return err
		}
		return insertCalls(tx, rolled)
	})
	if err == nil {
		ledger.records = append(rolled, kept...)
	}
	return err
}

// arrange puts the records in order and finds each chat's.
func (ledger *Ledger) arrange() {
	sort.SliceStable(ledger.records, func(i, j int) bool { return ledger.records[i].Time.Before(ledger.records[j].Time) })
	ledger.byChat = map[string][]int32{}
	for i := range ledger.records {
		ledger.index(i)
	}
}

// Add keeps a call. A call that used no tokens is not one.
func (ledger *Ledger) Add(record Record) {
	if ledger == nil || record.Total() == 0 {
		return
	}
	if record.Time.IsZero() {
		record.Time = time.Now()
	}
	record.Time = record.Time.UTC().Truncate(time.Millisecond)
	ledger.mu.Lock()
	ledger.records = append(ledger.records, record)
	if last := len(ledger.records) - 1; last > 0 && record.Time.Before(ledger.records[last-1].Time) {
		ledger.arrange()
	} else {
		ledger.index(last)
	}
	listeners := append([]func(Record){}, ledger.added...)
	ledger.mu.Unlock()
	if err := ledger.db.Write(func(tx *sql.Tx) error { return insertCalls(tx, []Record{record}) }); err != nil {
		platform.Devf("usage", "a call was not kept: %v", err)
	}
	for _, listener := range listeners {
		listener(record)
	}
}

// OnAdd calls listener after each call is kept (the tray's today, a
// chat's total).
func (ledger *Ledger) OnAdd(listener func(Record)) {
	ledger.mu.Lock()
	ledger.added = append(ledger.added, listener)
	ledger.mu.Unlock()
}

// Between returns the calls made from from (included) to to (excluded);
// a zero bound is open.
func (ledger *Ledger) Between(from, to time.Time) []Record {
	if ledger == nil {
		return nil
	}
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	start := 0
	if !from.IsZero() {
		start = sort.Search(len(ledger.records), func(i int) bool { return !ledger.records[i].Time.Before(from) })
	}
	end := len(ledger.records)
	if !to.IsZero() {
		end = sort.Search(len(ledger.records), func(i int) bool { return !ledger.records[i].Time.Before(to) })
	}
	if start >= end {
		return nil
	}
	return append([]Record(nil), ledger.records[start:end]...)
}

func (ledger *Ledger) index(i int) {
	record := &ledger.records[i]
	if record.Chat == "" {
		return
	}
	if ledger.byChat == nil {
		ledger.byChat = map[string][]int32{}
	}
	ledger.byChat[record.Chat] = append(ledger.byChat[record.Chat], int32(i))
	if record.Parent != "" {
		ledger.byChat[record.Parent+"/"] = append(ledger.byChat[record.Parent+"/"], int32(i))
	}
}

// ofChat are the calls index keeps under key.
func (ledger *Ledger) ofChat(key string) []Record {
	places := ledger.byChat[key]
	records := make([]Record, len(places))
	for i, place := range places {
		records[i] = ledger.records[place]
	}
	return records
}

// ChatSpend is what a chat spent since it began, and what its subchats did.
type ChatSpend struct {
	Totals
	Subchats *Totals `json:"subchats,omitempty"`
}

// ChatSpend adds a chat's calls up; nil for a chat that made none.
func (ledger *Ledger) ChatSpend(prices *Prices, chat string) *ChatSpend {
	if ledger == nil || chat == "" {
		return nil
	}
	ledger.mu.Lock()
	own, subchats := ledger.ofChat(chat), ledger.ofChat(chat+"/")
	ledger.mu.Unlock()
	if len(own) == 0 && len(subchats) == 0 {
		return nil
	}
	spend := &ChatSpend{Totals: Sum(prices, own)}
	if len(subchats) > 0 {
		totals := Sum(prices, subchats)
		spend.Subchats = &totals
	}
	return spend
}

// Text is the chat's line under its context breakdown.
func (spend *ChatSpend) Text() string {
	if spend == nil {
		return ""
	}
	text := "Spent in this chat: " + amount(spend.Totals)
	if spend.Calls > 0 {
		text += fmt.Sprintf(" · %s tokens in %d model calls", core.CompactCount(spend.Total()), spend.Calls)
	}
	if spend.Subchats != nil {
		text += " · its subchats: " + amount(*spend.Subchats)
	}
	return text
}

// amount is a cost, said to be API-equivalent when a plan paid for it, or
// the tokens when nothing could be priced.
func amount(totals Totals) string {
	if totals.Cost == 0 && totals.Unpriced > 0 {
		return core.CompactCount(totals.Total()) + " tokens, no known price"
	}
	text := Money(totals.Cost)
	if totals.PlanCost > 0 && totals.PlanCost >= totals.Cost*0.99 {
		text += " API-equivalent"
	}
	return text
}
