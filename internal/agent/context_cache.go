// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

type cacheRecord struct {
	Identity string    `json:"identity"`
	LastCall time.Time `json:"lastCall"`
}

// Cache timestamps belong to the chat, not the global connection: two live
// conversations must not refresh each other's inactivity estimates.
type ContextCache struct {
	mu sync.Mutex
	cacheRecord
}

func (cache *ContextCache) snapshot() cacheRecord {
	if cache == nil {
		return cacheRecord{}
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	return cache.cacheRecord
}

func (cache *ContextCache) Copy() *ContextCache {
	if cache == nil {
		return nil
	}
	return &ContextCache{cacheRecord: cache.snapshot()}
}

func (cache *ContextCache) MarshalJSON() ([]byte, error) { return json.Marshal(cache.snapshot()) }
func (cache *ContextCache) UnmarshalJSON(data []byte) error {
	return json.Unmarshal(data, &cache.cacheRecord)
}

func cacheIdentity(cfg Config) string {
	// No API key or access token is included in persisted metadata.
	s := strings.Join([]string{cfg.ContextKey, cfg.Provider, cfg.BaseURL, cfg.ConnectionID, cfg.AuthProfile, cfg.AccountID, cfg.Model}, "\x00")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))
}

func (cache *ContextCache) record(cfg Config, now time.Time) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.cacheRecord = cacheRecord{Identity: cacheIdentity(cfg), LastCall: now}
}

// cacheWarm says whether the last request's cache may still serve cfg. A
// ChatGPT account is known by its number only once a request is under way:
// before that, the age alone tells.
func cacheWarm(cfg Config, now time.Time) bool {
	if cfg.Provider == "openai" && cfg.AccountID == "" {
		last := cfg.Cache.snapshot().LastCall
		return !last.IsZero() && now.Sub(last) < time.Hour
	}
	return cacheStale(cfg, now) == ""
}

func cacheStale(cfg Config, now time.Time) string {
	cacheRecord := cfg.Cache.snapshot()
	if cacheRecord.LastCall.IsZero() {
		return "no saved cache record"
	}
	if cacheRecord.Identity != cacheIdentity(cfg) {
		return "model, account or chat version changed"
	}
	if cfg.Provider == "vllm" {
		return ""
	} // LRU eviction, not a documented inactivity timer.
	// OpenAI API documents a 30-minute minimum for GPT-5.6 and later;
	// older retention modes vary. ChatGPT and arbitrary compatible servers
	// expose no expiry signal. One hour there is an inactivity heuristic,
	// never a claim that their server cache has definitely expired.
	ttl := time.Hour
	if strings.Contains(cfg.BaseURL, "api.openai.com") {
		if newerOpenAIModel(cfg.Model) {
			ttl = 30 * time.Minute
		} else if cfg.Parameters["prompt_cache_retention"] == "24h" || strings.HasPrefix(cfg.Model, "gpt-5.5") {
			ttl = 24 * time.Hour
		}
	}
	if now.Sub(cacheRecord.LastCall) >= ttl {
		return "cache estimated stale after inactivity"
	}
	return ""
}

func newerOpenAIModel(model string) bool {
	var major, minor int
	if _, err := fmt.Sscanf(strings.TrimPrefix(model, "openai/"), "gpt-%d.%d", &major, &minor); err == nil {
		return major > 5 || major == 5 && minor >= 6
	}
	return strings.HasPrefix(model, "gpt-6")
}
