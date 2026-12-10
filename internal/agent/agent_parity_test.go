// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"testing"
)

func TestAgyRateLimitDetectsGoogleQuotaErrors(t *testing.T) {
	for _, msg := range []string{
		"rpc error: code = RESOURCE_EXHAUSTED desc = Quota exceeded for model",
		"HTTP 429 Too Many Requests",
		"You have hit your rate limit",
	} {
		if _, ok := agyRateLimit(msg); !ok {
			t.Errorf("agyRateLimit(%q) = false, want true", msg)
		}
	}
	if _, ok := agyRateLimit("connection refused"); ok {
		t.Error("agyRateLimit(connection refused) = true, want false")
	}
}
