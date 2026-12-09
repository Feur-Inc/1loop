// SPDX-License-Identifier: MPL-2.0

package usage

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDirectorySyncPricesPastHistoryAndPersists(t *testing.T) {
	var hits atomic.Int32
	payload := `{
		"google": {
			"models": {
				"gemini-4-neon": {"cost": {"input": 3, "output": 15, "cache_read": 0.15}},
				"gemini-4-neon-20261201": {"cost": {"input": 99, "output": 99}},
				"gemini-4-neon:batch": {"cost": {"input": 1.5, "output": 7.5}},
				"gemini-5-nova": {"cost": {"input": 6, "output": 30, "cache_read": 0.3}}
			}
		},
		"anthropic": {
			"models": {
				"claude-sonnet-5-5": {"cost": {"input": 2, "output": 10, "cache_read": 0.1, "cache_write": 2.5}}
			}
		},
		"some-reseller": {
			"models": {
				"gemini-4-neon": {"cost": {"input": 50, "output": 200}}
			}
		}
	}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("If-None-Match") == `"etag-v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"etag-v1"`)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
			gz := gzip.NewWriter(w)
			_, _ = gz.Write([]byte(payload))
			_ = gz.Close()
			return
		}
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	dir := t.TempDir()
	ledger := Open(filepath.Join(dir, "usage.jsonl"))
	now := time.Now().UTC()
	// Past history recorded BEFORE prices were synced: separated in/out/cr/cw tokens.
	ledger.Add(Record{
		Time:     now.Add(-2 * time.Hour),
		Provider: "antigravity",
		Model:    "gemini-5-nova",
		Tokens:   Tokens{Input: 1_000_000, Output: 500_000, CacheRead: 10_000_000},
	})
	ledger.Add(Record{
		Time:     now.Add(-time.Hour),
		Provider: "antigravity",
		Model:    "gemini-4-neon",
		Tokens:   Tokens{Input: 1_000_000, Output: 100_000, CacheRead: 2_000_000},
	})
	ledger.Add(Record{
		Time:     now.Add(-30 * time.Minute),
		Provider: "vllm",
		Model:    "gemini-5-nova",
		Tokens:   Tokens{Input: 1_000_000},
	})

	pricesPath := filepath.Join(dir, "usage-prices.json")
	prices := OpenPrices(pricesPath)
	prices.directoryURL = srv.URL

	// Before sync, the brand-new model gemini-5-nova has no shipped price.
	if _, ok := prices.For("gemini-5-nova"); ok {
		t.Fatal("gemini-5-nova should not be priced before directory sync")
	}

	changed, err := prices.Sync(context.Background())
	if err != nil || !changed {
		t.Fatalf("Sync() = %v, %v; want true, nil", changed, err)
	}
	if !strings.Contains(prices.AsOf(), "models.dev") {
		t.Fatalf("AsOf() = %q, want models.dev tag", prices.AsOf())
	}

	// Undated canonical price must win over dated/batch/reseller entries.
	neon, ok := prices.For("gemini-4-neon")
	if !ok || !near(neon.Input, 3) || !near(neon.Output, 15) || !near(neon.CacheRead, 0.15) {
		t.Fatalf("gemini-4-neon = %+v %v, want {3 15 0.15 0}", neon, ok)
	}
	// Past history is now automatically priced with exact in/out/cacheRead breakdown:
	// gemini-5-nova: 1M*$6 + 0.5M*$30 + 10M*$0.30 = $6 + $15 + $3 = $24.00
	// gemini-4-neon: 1M*$3 + 0.1M*$15 + 2M*$0.15 = $3 + $1.50 + $0.30 = $4.80
	// vllm local call stays unpriced (1M tokens).
	report := Build(ledger, prices, nil, Query{Period: "all", Group: "model"}, now)
	if !near(report.Totals.Cost, 28.80) {
		t.Fatalf("total cost = %v, want 28.80", report.Totals.Cost)
	}
	if !near(report.Totals.PlanCost, 28.80) {
		t.Fatalf("plan cost = %v, want 28.80", report.Totals.PlanCost)
	}
	if report.Totals.Unpriced != 1_000_000 {
		t.Fatalf("unpriced = %d, want 1000000 (local vllm)", report.Totals.Unpriced)
	}

	// Cached directory persists across reopen and works offline.
	reopened := OpenPrices(pricesPath)
	reopened.directoryURL = srv.URL
	if p, ok := reopened.For("gemini-5-nova"); !ok || !near(p.Input, 6) {
		t.Fatalf("reopened gemini-5-nova = %+v %v, want input 6", p, ok)
	}
	if !strings.Contains(reopened.AsOf(), "models.dev") {
		t.Fatalf("reopened AsOf() = %q", reopened.AsOf())
	}

	// User overrides still beat the directory, and clearing reverts to directory.
	if err := reopened.Set("gemini-5-nova", &Price{Input: 10, Output: 40}); err != nil {
		t.Fatal(err)
	}
	if p, _ := reopened.For("gemini-5-nova"); !near(p.Input, 10) {
		t.Fatalf("override did not win over directory: %+v", p)
	}
	for _, row := range reopened.Table([]string{"gemini-5-nova"}) {
		if row.Model == "gemini-5-nova" && (row.Shipped == nil || !near(row.Shipped.Input, 6)) {
			t.Fatalf("Table Shipped fallback = %+v, want directory price 6", row.Shipped)
		}
	}
	_ = reopened.Set("gemini-5-nova", nil)
	if p, _ := reopened.For("gemini-5-nova"); !near(p.Input, 6) {
		t.Fatalf("cleared override did not return to directory price: %+v", p)
	}

	// Second Sync within TTL must not hit the server.
	beforeHits := hits.Load()
	if changed, err := reopened.Sync(context.Background()); err != nil || changed {
		t.Fatalf("second Sync = %v, %v; want false, nil", changed, err)
	}
	if hits.Load() != beforeHits {
		t.Fatalf("fresh directory hit server again (%d -> %d)", beforeHits, hits.Load())
	}

	// Expire TTL and verify ETag 304 Not Modified keeps cached prices intact.
	reopened.mu.Lock()
	reopened.directoryAt = time.Now().Add(-48 * time.Hour)
	reopened.mu.Unlock()
	if changed, err := reopened.Sync(context.Background()); err != nil || changed {
		t.Fatalf("304 Sync = %v, %v; want false, nil", changed, err)
	}
	if hits.Load() != beforeHits+1 {
		t.Fatalf("expected 1 conditional GET on stale sync, got %d", hits.Load()-beforeHits)
	}
	if p, ok := reopened.For("gemini-5-nova"); !ok || !near(p.Input, 6) {
		t.Fatalf("304 Sync lost cached price: %+v %v", p, ok)
	}

	// HTTP refresh endpoint works and returns the priced table.
	var changedCalled bool
	handlers := Handlers(ledger, reopened, nil, nil, func() { changedCalled = true })
	req := httptest.NewRequest(http.MethodPost, "/api/usage/prices/refresh", nil)
	rec := httptest.NewRecorder()
	handlers["POST /api/usage/prices/refresh"](rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/usage/prices/refresh status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var rows []PriceRow
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	foundNova := false
	for _, row := range rows {
		if row.Model == "gemini-5-nova" && row.Price != nil && near(row.Price.Input, 6) {
			foundNova = true
		}
	}
	if !foundNova {
		t.Fatalf("refresh response missing gemini-5-nova: %+v", rows)
	}
	_ = changedCalled
}
