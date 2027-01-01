// SPDX-License-Identifier: MPL-2.0

package microphone

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// use replaces the recording tools for a test.
func use(t *testing.T, tools ...[]string) {
	saved, wait := recorders, firstSound
	recorders, firstSound = tools, 300*time.Millisecond
	t.Cleanup(func() { recorders, firstSound = saved, wait })
}

func sound(t *testing.T) string {
	path := t.TempDir() + "/sound"
	if err := os.WriteFile(path, tone(0.5, time.Second), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRecordingFallsBackToTheNextTool(t *testing.T) {
	use(t,
		[]string{"1loop-no-such-tool"},
		[]string{"sh", "-c", "echo broken >&2; exit 1"},
		[]string{"sh", "-c", "exec sleep 30"}, // connected to nothing
		[]string{"sh", "-c", "cat '" + sound(t) + "'; exec sleep 30"})
	levels := make(chan float32, 100)
	recording, err := Start(context.Background(), func(level float32) { levels <- level })
	if err != nil {
		t.Fatal(err)
	}
	for range 20 { // the whole second, in 50 ms
		if level := <-levels; level < 0.5 {
			t.Fatalf("level %v", level)
		}
	}
	began := time.Now()
	wav := recording.Stop()
	if Duration(wav) != time.Second || Silent(wav) {
		t.Fatalf("recorded %v, silent %v", Duration(wav), Silent(wav))
	}
	if took := time.Since(began); took > 900*time.Millisecond {
		t.Fatalf("stopping took %v", took)
	}
}

func TestRecordingEndsWithTheMicrophone(t *testing.T) {
	use(t, []string{"cat", sound(t)})
	recording, err := Start(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-recording.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("still recording")
	}
	if Duration(recording.Stop()) != time.Second {
		t.Fatal("what was heard is lost")
	}
}

func TestNoMicrophoneSaysWhy(t *testing.T) {
	use(t, []string{"sh", "-c", "echo 'Connection refused' >&2; exit 1"})
	if _, err := Start(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "Connection refused") {
		t.Fatalf("got %v", err)
	}
	use(t, []string{"1loop-no-such-tool"})
	if _, err := Start(context.Background(), nil); err == nil || err.Error() != Problem() {
		t.Fatalf("got %v", err)
	}
	use(t, []string{"sleep", "30"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Start(ctx, nil); err == nil {
		t.Fatal("started after the end")
	}
}
