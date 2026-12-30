package painter

import (
	"sync"

	"github.com/go-text/typesetting/shaping"
)

// DropShapers has the next text shaped by a new shaper (1loop).
func DropShapers() {
	shapers = sync.Pool{New: func() any { return &shaping.HarfbuzzShaper{} }}
}
