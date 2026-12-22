// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"testing"

	"1loop/internal/core"
)

func TestSlimHistoryImagesKeepsLatestFour(t *testing.T) {
	var history []Message
	for i := 0; i < 6; i++ {
		history = append(history, Message{Role: "tool", Images: []core.ImagePart{{Mime: "image/png", Data: "x"}}})
	}
	slimHistoryImages(history, 4)
	for i := 0; i < 2; i++ {
		if len(history[i].Images) != 0 {
			t.Fatalf("expected oldest message %d images to be trimmed", i)
		}
	}
	for i := 2; i < 6; i++ {
		if len(history[i].Images) != 1 {
			t.Fatalf("expected recent message %d image to be kept", i)
		}
	}
}
