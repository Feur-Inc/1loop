// SPDX-License-Identifier: MPL-2.0

package microphone

import (
	"encoding/binary"
	"math"
	"testing"
	"time"
)

func tone(amplitude float64, d time.Duration) []byte {
	pcm := []byte{}
	for i := range int(d.Seconds() * Rate) {
		sample := int16(amplitude * 32767 * math.Sin(2*math.Pi*440*float64(i)/Rate))
		pcm = binary.LittleEndian.AppendUint16(pcm, uint16(sample))
	}
	return pcm
}

func TestWAVHeaderAndDuration(t *testing.T) {
	pcm := tone(0.5, 1500*time.Millisecond)
	wav := WAV(append(pcm, 7)) // half a sample at the end is left out
	if string(wav[:4]) != "RIFF" || string(wav[8:16]) != "WAVEfmt " || string(wav[36:40]) != "data" {
		t.Fatalf("header %q", wav[:44])
	}
	if got := binary.LittleEndian.Uint32(wav[40:]); int(got) != len(pcm) || len(wav) != 44+len(pcm) {
		t.Fatalf("data %d bytes in a file of %d, for %d", got, len(wav), len(pcm))
	}
	if got := binary.LittleEndian.Uint32(wav[4:]); int(got) != len(wav)-8 {
		t.Fatalf("RIFF size %d of %d", got, len(wav))
	}
	if got := binary.LittleEndian.Uint32(wav[24:]); got != Rate {
		t.Fatalf("rate %d", got)
	}
	if got := Duration(wav); got != 1500*time.Millisecond {
		t.Fatalf("lasts %v", got)
	}
}

func TestLevelFollowsTheVoice(t *testing.T) {
	quiet, speech, loud := Level(tone(0.001, time.Second)), Level(tone(0.05, time.Second)), Level(tone(0.9, time.Second))
	if !(quiet < 0.1 && speech > 0.3 && speech < 0.8 && loud > 0.95) {
		t.Fatalf("levels %v %v %v", quiet, speech, loud)
	}
	if Level(nil) != 0 {
		t.Fatal("no sound has no level")
	}
	if !Silent(WAV(make([]byte, 32000))) || !Silent(nil) || Silent(WAV(tone(0.05, time.Second))) {
		t.Fatal("only a recording without sound is silent")
	}
}
