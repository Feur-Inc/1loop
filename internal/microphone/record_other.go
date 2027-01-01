// SPDX-License-Identifier: MPL-2.0

//go:build !linux

package microphone

import (
	"context"
	"errors"
)

// Supported says whether 1loop can record on this system at all.
const Supported = false

// Problem is why nothing can be recorded here, "" when it can.
func Problem() string { return "1loop cannot use the microphone on this system yet." }

// Recording is the microphone being recorded.
type Recording struct{}

// Start records the default microphone: not on this system yet.
func Start(context.Context, func(float32)) (*Recording, error) { return nil, errors.New(Problem()) }

// Done is closed once the recording ended.
func (*Recording) Done() <-chan struct{} { return nil }

// Stop ends the recording and gives it as a WAV file.
func (*Recording) Stop() []byte { return nil }
