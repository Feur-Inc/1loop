// SPDX-License-Identifier: MPL-2.0

package remoteapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Events nobody follows are counted, not made: a device that comes later
// sees the numbers it would have.
func TestEventsNobodyFollows(t *testing.T) {
	events := NewEvents(context.Background())
	events.Broadcast("item", func() {}) // cannot be JSON: not even tried
	if !events.Skip(3) || events.Seq() != 4 {
		t.Fatalf("after 4 events: %d", events.Seq())
	}
	ctx, stop := context.WithCancel(context.Background())
	answer, ended := httptest.NewRecorder(), make(chan struct{})
	go func() {
		defer close(ended)
		events.Serve(answer, httptest.NewRequest("GET", "/api/events", nil).WithContext(ctx))
	}()
	for deadline := time.Now().Add(5 * time.Second); !events.Listening(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the device does not follow")
		}
	}
	if events.Skip(2) || events.Seq() != 4 {
		t.Fatal("skipped events a device follows")
	}
	events.Broadcast("item", "hello")
	time.Sleep(50 * time.Millisecond)
	stop()
	<-ended
	if body := answer.Body.String(); !strings.Contains(body, "event: item\nid: 5\ndata: \"hello\"") {
		t.Fatalf("the device got %q", body)
	}
}
