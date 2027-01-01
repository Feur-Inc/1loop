// SPDX-License-Identifier: MPL-2.0

package microphone

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Supported says whether 1loop can record on this system at all.
const Supported = true

// recorders are the sound servers' own tools, the first installed one that
// hears something is used. Each writes bare samples to its output.
var recorders = [][]string{
	{"parec", "--format=s16le", "--rate=16000", "--channels=1", "--latency-msec=40", "--client-name=1loop", "--stream-name=Dictation"},
	{"pw-record", "--raw", "--format=s16", "--rate=16000", "--channels=1", "--latency=40ms", "-"},
	{"arecord", "-q", "-t", "raw", "-f", "S16_LE", "-r", "16000", "-c", "1"},
}

// firstSound is how long a tool may take to give its first samples: a
// Bluetooth headset switches to its microphone first.
var firstSound = 3 * time.Second

// Problem is why nothing can be recorded here, "" when it can.
func Problem() string {
	for _, recorder := range recorders {
		if _, err := exec.LookPath(recorder[0]); err == nil {
			return ""
		}
	}
	return "Install pulseaudio-utils, pipewire-bin or alsa-utils to use the microphone."
}

// Recording is the microphone being recorded.
type Recording struct {
	cancel context.CancelFunc
	done   chan struct{}

	mu  sync.Mutex
	pcm []byte
}

// Start records the default microphone until Stop, MaxDuration or the end
// of ctx. It returns once the first sound came in; level is then called
// about 20 times a second, from another goroutine.
func Start(ctx context.Context, level func(float32)) (*Recording, error) {
	if problem := Problem(); problem != "" {
		return nil, errors.New(problem)
	}
	var failures []string
	for _, recorder := range recorders {
		if _, err := exec.LookPath(recorder[0]); err != nil {
			continue
		}
		recording, err := start(ctx, recorder, level)
		if err == nil {
			return recording, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		failures = append(failures, recorder[0]+": "+err.Error())
	}
	return nil, fmt.Errorf("The microphone gives no sound. Check that one is connected and chosen in the system's sound settings.\n\n%s", strings.Join(failures, "\n"))
}

func start(ctx context.Context, recorder []string, level func(float32)) (*Recording, error) {
	ctx, cancel := context.WithCancel(ctx)
	command := exec.CommandContext(ctx, recorder[0], recorder[1:]...)
	command.WaitDelay = time.Second
	var problem bytes.Buffer
	command.Stderr = &problem
	output, err := command.StdoutPipe()
	if err == nil {
		err = command.Start()
	}
	if err != nil {
		cancel()
		return nil, err
	}
	recording := &Recording{cancel: cancel, done: make(chan struct{})}
	heard := make(chan struct{})
	go func() {
		defer close(recording.done)
		defer cancel()
		recording.read(output, heard, level)
		cancel()
		_ = command.Wait() // stopped by us, or its own problem, in problem
	}()
	wait := time.NewTimer(firstSound)
	defer wait.Stop()
	select {
	case <-heard:
		return recording, nil
	case <-recording.done:
		if lines := strings.Split(strings.TrimSpace(problem.String()), "\n"); lines[len(lines)-1] != "" {
			return nil, errors.New(lines[len(lines)-1])
		}
		return nil, errors.New("stopped at once")
	case <-wait.C:
		cancel()
		<-recording.done
		return nil, errors.New("no sound")
	}
}

// read keeps the samples as they come, and tells the level of each 50 ms.
func (recording *Recording) read(output io.Reader, heard chan struct{}, level func(float32)) {
	const limit = int(MaxDuration/time.Second) * bytesPerSecond
	chunk := make([]byte, bytesPerSecond/20)
	first := true
	for total := 0; total < limit; {
		n, err := io.ReadFull(output, chunk)
		if n > 0 {
			recording.mu.Lock()
			recording.pcm = append(recording.pcm, chunk[:n]...)
			recording.mu.Unlock()
			total += n
			if first {
				first = false
				close(heard)
			}
			if level != nil {
				level(Level(chunk[:n]))
			}
		}
		if err != nil {
			return
		}
	}
}

// Done is closed once the recording ended: by Stop, at MaxDuration, or
// because the microphone went away.
func (recording *Recording) Done() <-chan struct{} { return recording.done }

// Stop ends the recording and gives it as a WAV file.
func (recording *Recording) Stop() []byte {
	recording.cancel()
	<-recording.done
	recording.mu.Lock()
	defer recording.mu.Unlock()
	return WAV(recording.pcm)
}
