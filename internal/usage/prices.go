// SPDX-License-Identifier: MPL-2.0

package usage

import (
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"1loop/internal/core"
)

// Price is what a model costs, in US dollars per million tokens.
type Price struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cacheRead"`
	CacheWrite float64 `json:"cacheWrite"`
}

// Cost is what tokens cost at this price. Reasoning is already in Output.
func (price Price) Cost(tokens Tokens) float64 {
	return (float64(tokens.Input)*price.Input + float64(tokens.Output)*price.Output +
		float64(tokens.CacheRead)*price.CacheRead + float64(tokens.CacheWrite)*price.CacheWrite) / 1e6
}

// PricesAsOf is when the shipped table was last checked against the
// providers' price pages.
const PricesAsOf = "2026-12"

// shipped are the API list prices 1loop knows, by model as Key spells it.
// A model matches the longest entry it starts with, so a dated or suffixed
// id ("claude-sonnet-4-5-20250929", "gpt-5-codex") finds its family.
// Anthropic: cache writes are 1.25× input (5-minute cache), reads 0.1×.
var shipped = map[string]Price{
	// Anthropic
	"claude-fable-5-1":  {10, 50, 0.25, 12.5},
	"claude-mythos-5-1": {10, 50, 0.25, 12.5},
	"claude-fable-5":    {10, 50, 1, 12.5},
	"claude-mythos-5":   {10, 50, 1, 12.5},
	"claude-opus-5-5":   {4, 20, 0.2, 5},
	"claude-opus-5":     {5, 25, 0.5, 6.25},
	"claude-opus-4-8":   {5, 25, 0.5, 6.25},
	"claude-opus-4-7":   {5, 25, 0.5, 6.25},
	"claude-opus-4-6":   {5, 25, 0.5, 6.25},
	"claude-opus-4-5":   {5, 25, 0.5, 6.25},
	"claude-opus-4-1":   {15, 75, 1.5, 18.75},
	"claude-opus-4":     {15, 75, 1.5, 18.75},
	"claude-3-opus":     {15, 75, 1.5, 18.75},
	"claude-sonnet-5-5": {2, 10, 0.1, 2.5},
	"claude-sonnet-5":   {2, 10, 0.2, 2.5},
	"claude-sonnet-4":   {3, 15, 0.3, 3.75},
	"claude-3-7-sonnet": {3, 15, 0.3, 3.75},
	"claude-3-5-sonnet": {3, 15, 0.3, 3.75},
	"claude-haiku-5-5":  {0.1, 0.5, 0.01, 0.125},
	"claude-haiku-4-5":  {1, 5, 0.1, 1.25},
	"claude-3-5-haiku":  {0.8, 4, 0.08, 1},
	// OpenAI: cached input is read from the cache; writing it is free.
	"gpt-5-2":            {1.75, 14, 0.175, 0},
	"gpt-5-1":            {1.25, 10, 0.125, 0},
	"gpt-5-1-codex-mini": {0.25, 2, 0.025, 0},
	"gpt-5":              {1.25, 10, 0.125, 0},
	"gpt-5-codex-mini":   {0.25, 2, 0.025, 0},
	"gpt-5-mini":         {0.25, 2, 0.025, 0},
	"gpt-5-nano":         {0.05, 0.4, 0.005, 0},
	"gpt-5-pro":          {15, 120, 15, 0},
	"gpt-4-1":            {2, 8, 0.5, 0},
	"gpt-4-1-mini":       {0.4, 1.6, 0.1, 0},
	"gpt-4-1-nano":       {0.1, 0.4, 0.025, 0},
	"gpt-4o":             {2.5, 10, 1.25, 0},
	"gpt-4o-mini":        {0.15, 0.6, 0.075, 0},
	"o3":                 {2, 8, 0.5, 0},
	"o3-mini":            {1.1, 4.4, 0.55, 0},
	"o4-mini":            {1.1, 4.4, 0.275, 0},
	// Google (prompts up to 200k tokens)
	"gemini-4-argon":        {4, 20, 0.2, 0},
	"gemini-4-carbon":       {4, 20, 0.2, 0},
	"gemini-4-neon":         {3, 15, 0.15, 0},
	"gemini-4-hydrogen":     {1.5, 7.5, 0.075, 0},
	"gemini-3-8-flash":      {0.75, 3.75, 0.075, 0},
	"gemini-3-7-flash":      {0.75, 3.75, 0.075, 0},
	"gemini-3-6-flash":      {0.75, 3.75, 0.075, 0},
	"gemini-3-5-flash":      {1.5, 9, 0.15, 0},
	"gemini-3-5-flash-lite": {0.3, 2.5, 0.03, 0},
	"gemini-3-1-pro":        {2, 12, 0.2, 0},
	"gemini-3-1-flash-lite": {0.25, 1.5, 0.025, 0},
	"gemini-3-pro":          {2, 12, 0.2, 0},
	"gemini-3-flash":        {0.5, 3, 0.05, 0},
	"gemini-2-5-pro":        {1.25, 10, 0.125, 0},
	"gemini-2-5-flash":      {0.3, 2.5, 0.03, 0},
	"gemini-2-5-flash-lite": {0.1, 0.4, 0.01, 0},
	// DeepSeek
	"deepseek-chat":     {0.28, 0.42, 0.028, 0},
	"deepseek-reasoner": {0.28, 0.42, 0.028, 0},
}

var (
	dateSuffix = regexp.MustCompile(`-(\d{8}|\d{4}-\d{2}-\d{2})$`)
	bracketTag = regexp.MustCompile(`\[[^\]]*\]$`)
)

// Key is how prices name a model: lower case, without the vendor prefix
// ("anthropic/"), a variant tag (":free", "[1m]"), "-latest" or a date,
// with dots as dashes ("gpt-5.1" is "gpt-5-1").
func Key(model string) string {
	key := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(key, "/"); i >= 0 {
		key = key[i+1:]
	}
	if i := strings.Index(key, ":"); i >= 0 {
		key = key[:i]
	}
	key = bracketTag.ReplaceAllString(key, "")
	key = strings.ReplaceAll(key, ".", "-")
	key = strings.TrimSuffix(key, "-latest")
	key = dateSuffix.ReplaceAllString(key, "")
	return key
}

// Billing is how a provider's calls are paid: "api" by the token, "plan"
// by a subscription (the price shown is what the same tokens would cost
// on the API) or "local" on the user's own hardware (never priced).
func Billing(provider string) string {
	switch provider {
	case "openai", "claudecode", "antigravity":
		return "plan"
	case "vllm":
		return "local"
	}
	return "api"
}

// Prices are the automatic public directory and shipped fallback table with
// the user's own prices over them, kept beside the ledger.
type Prices struct {
	mu        sync.Mutex
	path      string
	overrides map[string]Price
	// catalog are the prices a provider lists with its models (OpenRouter,
	// a compatible API that says them), by model id exactly as called:
	// "deepseek/deepseek-chat-v3:free" is not "deepseek/deepseek-chat-v3".
	catalog map[string]Price
	// directory are the official API list prices synced automatically from
	// models.dev (directory.go), keyed by Key(model), cached on disk so past
	// and future calls stay priced offline too.
	directory        map[string]Price
	directoryAsOf    string
	directoryAt      time.Time
	directoryETag    string
	directoryAttempt time.Time
	directoryURL     string
	httpClient       *http.Client
	syncing          bool

	// Of once only.
	from  *Prices
	found map[pricedKind]foundPrice
}

// OpenPrices reads the user's prices and cached price catalogs at path.
func OpenPrices(path string) *Prices {
	prices := &Prices{
		path:      path,
		overrides: map[string]Price{},
		catalog:   map[string]Price{},
		directory: map[string]Price{},
	}
	if data, err := os.ReadFile(path); err == nil {
		var saved struct {
			Overrides     map[string]Price `json:"overrides"`
			Catalog       map[string]Price `json:"catalog"`
			Directory     map[string]Price `json:"directory"`
			DirectoryAsOf string           `json:"directoryAsOf"`
			DirectoryAt   time.Time        `json:"directoryAt"`
			DirectoryETag string           `json:"directoryETag"`
		}
		if json.Unmarshal(data, &saved) == nil {
			for model, price := range saved.Overrides {
				prices.overrides[Key(model)] = price
			}
			for model, price := range saved.Catalog {
				prices.catalog[catalogKey(model)] = price
			}
			for model, price := range saved.Directory {
				if key := Key(model); key != "" && validPrice(price) {
					prices.directory[key] = price
				}
			}
			prices.directoryAsOf = saved.DirectoryAsOf
			prices.directoryAt = saved.DirectoryAt
			prices.directoryETag = saved.DirectoryETag
		}
	}
	return prices
}

// AsOf describes when the active list prices were last updated: the synced
// models.dev date when cached, else PricesAsOf for the shipped fallback table.
func (prices *Prices) AsOf() string {
	if prices != nil {
		prices.mu.Lock()
		asOf := prices.directoryAsOf
		prices.mu.Unlock()
		if asOf != "" {
			return asOf
		}
	}
	return PricesAsOf
}

// For finds a model's price: the most specific entry of the user's,
// the synced directory and the shipped table, the user's on a tie; ok is
// false for a model 1loop does not know, which is shown in tokens only.
func (prices *Prices) For(model string) (price Price, ok bool) {
	price, _, ok = prices.listed(model)
	return price, ok
}

// listPrice finds the best automatic/shipped list price for key, ignoring
// user overrides. The synced directory wins over shipped on a tie.
func (prices *Prices) listPrice(key string) (string, Price, bool) {
	entry, price, ok := match(shipped, key)
	if prices != nil {
		prices.mu.Lock()
		dirEntry, dirPrice, dirFound := match(prices.directory, key)
		prices.mu.Unlock()
		if dirFound && len(dirEntry) >= len(entry) {
			entry, price, ok = dirEntry, dirPrice, true
		}
	}
	return entry, price, ok
}

// listed is For with where the price comes from: "yours" or "list".
func (prices *Prices) listed(model string) (Price, string, bool) {
	key := Key(model)
	if key == "" {
		return Price{}, "", false
	}
	entry, price, ok := prices.listPrice(key)
	if prices != nil {
		prices.mu.Lock()
		own, ownPrice, found := match(prices.overrides, key)
		prices.mu.Unlock()
		if found && len(own) >= len(entry) {
			return ownPrice, "yours", true
		}
	}
	return price, "list", ok
}

func catalogKey(model string) string { return strings.ToLower(strings.TrimSpace(model)) }

// Learn keeps the prices a provider listed with its models, for the calls
// it does not cost itself; they are saved, so past calls keep them.
func (prices *Prices) Learn(listed map[string]Price) {
	if prices == nil || len(listed) == 0 {
		return
	}
	prices.mu.Lock()
	changed := false
	for model, price := range listed {
		key := catalogKey(model)
		if key != "" && prices.catalog[key] != price {
			prices.catalog[key] = price
			changed = true
		}
	}
	prices.mu.Unlock()
	if changed {
		prices.save()
	}
}

// PriceSource says how a call is costed: "reported" (its provider said
// what it cost), "yours", "provider" (its catalog's price), "free" (a
// ":free" model), "list" (1loop's table), or "" when it cannot be.
func (prices *Prices) PriceSource(record Record) string {
	if record.Cost != nil {
		return "reported"
	}
	_, source, _ := prices.price(record)
	return source
}

// pricedKind is all a price depends on.
type pricedKind struct{ model, provider string }

type foundPrice struct {
	price  Price
	source string
	ok     bool
}

// once is prices for adding calls up: each model's is found once. It goes
// through the whole table: found for each call, a long chat's total held the
// window for a tenth of a second each time it was shown.
func (prices *Prices) once() *Prices {
	return &Prices{from: prices, found: map[pricedKind]foundPrice{}}
}

// price is the price a call is costed at, and where it comes from.
func (prices *Prices) price(record Record) (Price, string, bool) {
	if prices != nil && prices.found != nil {
		kind := pricedKind{record.Model, record.Provider}
		found, met := prices.found[kind]
		if !met {
			found.price, found.source, found.ok = prices.from.price(record)
			prices.found[kind] = found
		}
		return found.price, found.source, found.ok
	}
	own, source, ok := prices.listed(record.Model)
	if ok && source == "yours" {
		return own, source, true
	}
	if prices != nil {
		prices.mu.Lock()
		price, found := prices.catalog[catalogKey(record.Model)]
		prices.mu.Unlock()
		if found {
			return price, "provider", true
		}
	}
	if strings.HasSuffix(catalogKey(record.Model), ":free") {
		return Price{}, "free", true
	}
	if !ok || Billing(record.Provider) == "local" { // a local model has only a price the user set
		return Price{}, "", false
	}
	return own, source, true
}

func lookup(table map[string]Price, key string) (Price, bool) {
	_, price, ok := match(table, key)
	return price, ok
}

func match(table map[string]Price, key string) (string, Price, bool) {
	best := ""
	for entry := range table {
		if (key == entry || strings.HasPrefix(key, entry+"-")) && len(entry) > len(best) {
			best = entry
		}
	}
	if best == "" {
		return "", Price{}, false
	}
	return best, table[best], true
}

// Shipped is 1loop's own price for a model, ignoring the user's.
func Shipped(model string) (Price, bool) { return lookup(shipped, Key(model)) }

// Overrides are the user's prices, by model.
func (prices *Prices) Overrides() map[string]Price {
	prices.mu.Lock()
	defer prices.mu.Unlock()
	out := make(map[string]Price, len(prices.overrides))
	for model, price := range prices.overrides {
		out[model] = price
	}
	return out
}

// Set keeps the user's price for a model; nil goes back to the shipped one.
func (prices *Prices) Set(model string, price *Price) error {
	key := Key(model)
	prices.mu.Lock()
	if price == nil {
		delete(prices.overrides, key)
	} else {
		prices.overrides[key] = *price
	}
	prices.mu.Unlock()
	return prices.save()
}

// save writes the user's prices, provider catalogs, and synced directory.
func (prices *Prices) save() error {
	prices.mu.Lock()
	payload := map[string]any{
		"overrides": prices.overrides,
		"catalog":   prices.catalog,
	}
	if len(prices.directory) > 0 {
		payload["directory"] = prices.directory
	}
	if prices.directoryAsOf != "" {
		payload["directoryAsOf"] = prices.directoryAsOf
	}
	if !prices.directoryAt.IsZero() {
		payload["directoryAt"] = prices.directoryAt
	}
	if prices.directoryETag != "" {
		payload["directoryETag"] = prices.directoryETag
	}
	data, _ := json.MarshalIndent(payload, "", "  ")
	path := prices.path
	prices.mu.Unlock()
	if path == "" {
		return nil
	}
	return core.WriteFileSafely(path, 0600, false, data)
}

// Cost prices a call: what its provider reported; else the user's price,
// the provider's listed price for that exact model, nothing for a ":free"
// model, or the table's price (for a plan, what the API would have cost).
// ok is false when the call cannot be priced: an unknown model, or a local
// one the user gave no price.
func (prices *Prices) Cost(record Record) (cost float64, ok bool) {
	if record.Cost != nil {
		return *record.Cost, true
	}
	price, _, ok := prices.price(record)
	if !ok {
		return 0, false
	}
	return price.Cost(record.Tokens), true
}

// PriceRow is a model as Settings lists it.
type PriceRow struct {
	Model   string `json:"model"`
	Price   *Price `json:"price,omitempty"`   // nil: unknown, tokens only
	Shipped *Price `json:"shipped,omitempty"` // 1loop's own, when the user changed it
	Custom  bool   `json:"custom,omitempty"`
	// Listed: the price is the one the provider lists for the model.
	Listed bool `json:"listed,omitempty"`
}

// Table lists the models used (from the ledger) and the user's own, with
// their prices.
func (prices *Prices) Table(used []string) []PriceRow {
	seen := map[string]bool{}
	var rows []PriceRow
	add := func(model string) {
		key := Key(model)
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		row := PriceRow{Model: key}
		if price, ok := prices.For(key); ok {
			row.Price = &price
		}
		prices.mu.Lock()
		_, row.Custom = prices.overrides[key]
		if row.Price == nil {
			for model, price := range prices.catalog {
				if Key(model) == key && !strings.HasSuffix(model, ":free") {
					row.Price, row.Listed = &price, true
					break
				}
			}
		}
		prices.mu.Unlock()
		if _, listPrice, ok := prices.listPrice(key); ok && row.Custom {
			row.Shipped = &listPrice
		}
		rows = append(rows, row)
	}
	for _, model := range used {
		add(model)
	}
	for model := range prices.Overrides() {
		add(model)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Model < rows[j].Model })
	return rows
}
