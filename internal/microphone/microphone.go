// SPDX-License-Identifier: MPL-2.0

// Package microphone records what the user says, for the composer's
// dictation: the system's default microphone, in mono at 16 kHz, kept in
// memory only.
package microphone

import (
	"encoding/binary"
	"math"
	"time"
)

const (
	// Rate is the samples a second: what speech recognition works with.
	Rate = 16000
	// MaxDuration ends a recording: what ChatGPT's desktop app allows.
	MaxDuration = 10 * time.Minute

	bytesPerSecond = Rate * 2
	// silence is the loudest sample of a recording that holds nothing: a
	// muted microphone gives zeros, a live one its own noise at least.
	silence = 0.002
)

// Level is how loud 16-bit samples are, from 0 (quiet) to 1 (loud), on a
// scale that moves with speech as the ear hears it.
func Level(pcm []byte) float32 {
	count := len(pcm) / 2
	if count == 0 {
		return 0
	}
	sum := 0.0
	for i := 0; i < count; i++ {
		sample := float64(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) / 32768
		sum += sample * sample
	}
	loudness := 20 * math.Log10(math.Sqrt(sum/float64(count))+1e-9)
	return float32(min(1, max(0, (loudness+55)/45)))
}

// peak is the loudest of 16-bit samples, from 0 to 1.
func peak(pcm []byte) float64 {
	loudest := 0.0
	for i := 0; i+1 < len(pcm); i += 2 {
		loudest = max(loudest, math.Abs(float64(int16(binary.LittleEndian.Uint16(pcm[i:])))/32768))
	}
	return loudest
}

// Silent says whether a WAV file from this package holds no sound at all.
func Silent(wav []byte) bool { return len(wav) <= 44 || peak(wav[44:]) < silence }

// Duration is how long a WAV file from this package lasts.
func Duration(wav []byte) time.Duration {
	return time.Duration(max(0, len(wav)-44)) * time.Second / bytesPerSecond
}

// WAV puts the samples in a file of their own.
func WAV(pcm []byte) []byte {
	pcm = pcm[:len(pcm)&^1]
	wav := make([]byte, 0, 44+len(pcm))
	wav = append(wav, "RIFF"...)
	wav = binary.LittleEndian.AppendUint32(wav, uint32(36+len(pcm)))
	wav = append(wav, "WAVEfmt "...)
	wav = binary.LittleEndian.AppendUint32(wav, 16)
	wav = binary.LittleEndian.AppendUint16(wav, 1) // PCM
	wav = binary.LittleEndian.AppendUint16(wav, 1) // mono
	wav = binary.LittleEndian.AppendUint32(wav, Rate)
	wav = binary.LittleEndian.AppendUint32(wav, bytesPerSecond)
	wav = binary.LittleEndian.AppendUint16(wav, 2)
	wav = binary.LittleEndian.AppendUint16(wav, 16)
	wav = append(wav, "data"...)
	wav = binary.LittleEndian.AppendUint32(wav, uint32(len(pcm)))
	return append(wav, pcm...)
}
