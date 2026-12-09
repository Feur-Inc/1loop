// SPDX-License-Identifier: MPL-2.0

package usage

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
)

// DefaultDirectoryURL is the public model pricing catalog 1loop syncs
// automatically so newly released models (e.g. Gemini 4, Claude 5.5, GPT-6)
// get official API list prices without manual entry or an app update.
const DefaultDirectoryURL = "https://models.dev/api.json"

const (
	directoryTTL       = 24 * time.Hour
	directoryRetryWait = 15 * time.Minute
	directoryMaxBytes  = 32 << 20
)

// canonicalDirectoryProviders are first-party model vendors in models.dev
// whose listed costs reflect official API list prices (rather than reseller
// markups). Earlier entries win only on tie; all entries here are first-party.
var canonicalDirectoryProviders = []string{
	"google",
	"anthropic",
	"openai",
	"deepseek",
	"xai",
	"mistral",
	"cohere",
	"moonshotai",
	"zhipuai",
	"alibaba",
	"minimax",
	"perplexity",
}

// Sync refreshes the cached automatic price directory from models.dev if it
// has never been fetched or is older than 24 hours. It returns true if prices
// changed. Offline or transient failures leave the cached directory and
// shipped table intact.
func (prices *Prices) Sync(ctx context.Context) (bool, error) {
	if prices == nil {
		return false, nil
	}
	prices.mu.Lock()
	url := prices.directoryURL
	if url == "" {
		url = DefaultDirectoryURL
	}
	// In-memory test tables without a custom URL never hit the network unless
	// Refresh is called explicitly.
	if prices.path == "" && url == DefaultDirectoryURL {
		prices.mu.Unlock()
		return false, nil
	}
	now := time.Now()
	fresh := len(prices.directory) > 0 && now.Sub(prices.directoryAt) < directoryTTL
	recentFail := !prices.directoryAttempt.IsZero() && now.Sub(prices.directoryAttempt) < directoryRetryWait
	prices.mu.Unlock()
	if fresh || recentFail {
		return false, nil
	}
	return prices.fetchDirectory(ctx, false)
}

// Refresh forces an immediate check against the automatic price directory
// (using ETag conditional GET when possible). It returns true if the cached
// prices were updated.
func (prices *Prices) Refresh(ctx context.Context) (bool, error) {
	if prices == nil {
		return false, nil
	}
	return prices.fetchDirectory(ctx, true)
}

func (prices *Prices) fetchDirectory(ctx context.Context, force bool) (bool, error) {
	prices.mu.Lock()
	if prices.syncing {
		prices.mu.Unlock()
		return false, nil
	}
	prices.syncing = true
	prices.directoryAttempt = time.Now()
	url := prices.directoryURL
	if url == "" {
		url = DefaultDirectoryURL
	}
	etag := prices.directoryETag
	if len(prices.directory) == 0 {
		etag = ""
	}
	client := prices.httpClient
	prices.mu.Unlock()

	defer func() {
		prices.mu.Lock()
		prices.syncing = false
		prices.mu.Unlock()
	}()

	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("User-Agent", "1loop")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "gzip")
	if etag != "" && !force {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	now := time.Now().UTC()
	if resp.StatusCode == http.StatusNotModified {
		prices.mu.Lock()
		prices.directoryAt = now
		prices.directoryAsOf = now.Format("2006-01-02") + " (models.dev)"
		prices.mu.Unlock()
		_ = prices.save()
		return false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("price directory returned HTTP %d", resp.StatusCode)
	}

	var reader io.Reader = io.LimitReader(resp.Body, directoryMaxBytes)
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
		gz, err := gzip.NewReader(reader)
		if err != nil {
			return false, err
		}
		defer gz.Close()
		reader = io.LimitReader(gz, directoryMaxBytes)
	}
	parsed, err := parseModelsDevDirectory(reader)
	if err != nil {
		return false, err
	}
	if len(parsed) == 0 {
		return false, errors.New("price directory returned no model prices")
	}

	prices.mu.Lock()
	changed := !equalPriceMap(prices.directory, parsed)
	prices.directory = parsed
	prices.directoryAt = now
	prices.directoryAsOf = now.Format("2006-01-02") + " (models.dev)"
	if nextETag := strings.TrimSpace(resp.Header.Get("ETag")); nextETag != "" {
		prices.directoryETag = nextETag
	}
	prices.mu.Unlock()
	if err := prices.save(); err != nil {
		return changed, err
	}
	return changed, nil
}

// parseModelsDevDirectory reads models.dev's /api.json format and extracts
// official API list prices (US dollars per million tokens) for canonical
// first-party providers, keyed by usage.Key.
func parseModelsDevDirectory(r io.Reader) (map[string]Price, error) {
	var raw map[string]struct {
		Models map[string]struct {
			Cost *struct {
				Input      float64 `json:"input"`
				Output     float64 `json:"output"`
				CacheRead  float64 `json:"cache_read"`
				CacheWrite float64 `json:"cache_write"`
			} `json:"cost"`
		} `json:"models"`
	}
	if err := json.NewDecoder(r).Decode(&raw); err != nil {
		return nil, err
	}
	prices := map[string]Price{}
	exact := map[string]bool{} // undated entries take precedence over dated snapshots
	for _, provider := range canonicalDirectoryProviders {
		entry, ok := raw[provider]
		if !ok {
			continue
		}
		for modelID, info := range entry.Models {
			if info.Cost == nil {
				continue
			}
			// Skip variant tags like ":batch" or ":free" so they don't overwrite standard pricing.
			if strings.Contains(modelID, ":") {
				continue
			}
			p := Price{
				Input:      info.Cost.Input,
				Output:     info.Cost.Output,
				CacheRead:  info.Cost.CacheRead,
				CacheWrite: info.Cost.CacheWrite,
			}
			if !validPrice(p) || (p.Input == 0 && p.Output == 0) {
				continue
			}
			key := Key(modelID)
			if key == "" {
				continue
			}
			normalized := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(modelID)), ".", "-")
			dated := dateSuffix.MatchString(normalized)
			if _, exists := prices[key]; exists && dated && exact[key] {
				continue
			}
			prices[key] = p
			if !dated {
				exact[key] = true
			}
		}
	}
	return prices, nil
}

func validPrice(p Price) bool {
	for _, v := range []float64{p.Input, p.Output, p.CacheRead, p.CacheWrite} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return false
		}
	}
	return true
}

func equalPriceMap(a, b map[string]Price) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}
