// SPDX-License-Identifier: MPL-2.0

package projectsync

// Chats that changed since the last transfer: only what is new of them
// travels. A chat is written as one file and cut into pieces where its content
// says so, not every so many bytes: one more message moves everything after it,
// and the other pieces stay the same. The target takes those from its own copy.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"io"
	"os"
	"path/filepath"

	"1loop/internal/agent"
)

// A piece has at least pieceLeast bytes, about 1 MB more on average, and at
// most pieceMost.
const (
	pieceLeast = 256 << 10
	pieceMost  = 4 << 20
	pieceBits  = 20
	rollWindow = 64 // bytes the place of a cut depends on
)

// rollValues are what each byte counts for in the rolling sum. Both devices
// must have the same.
var rollValues = func() (values [256]uint64) {
	seed := uint64(0x1100b)
	for i := range values { // splitmix64
		seed += 0x9e3779b97f4a7c15
		z := seed
		z = (z ^ z>>30) * 0xbf58476d1ce4e5b9
		z = (z ^ z>>27) * 0x94d049bb133111eb
		values[i] = z ^ z>>31
	}
	return values
}()

// cutter cuts what is written to it. each, if any, is given every piece.
type cutter struct {
	each  func(hash string, piece []byte) error
	whole hash.Hash
	state FileState
	piece []byte
	roll  uint64
}

func newCutter(each func(hash string, piece []byte) error) *cutter {
	return &cutter{each: each, whole: sha256.New()}
}

func (cut *cutter) Write(p []byte) (int, error) {
	written := len(p)
	cut.whole.Write(p)
	for len(p) > 0 {
		n, ends := 0, false
		if quiet := pieceLeast - rollWindow - len(cut.piece); quiet > 0 { // no cut depends on these
			n, cut.roll = min(quiet, len(p)), 0
		} else {
			for n < len(p) && !ends {
				cut.roll = cut.roll<<1 + rollValues[p[n]]
				n++
				size := len(cut.piece) + n
				ends = size >= pieceMost || size >= pieceLeast && cut.roll>>(64-pieceBits) == 0
			}
		}
		cut.piece = append(cut.piece, p[:n]...)
		if p = p[n:]; ends {
			if err := cut.flush(); err != nil {
				return 0, err
			}
		}
	}
	return written, nil
}

func (cut *cutter) flush() error {
	if len(cut.piece) == 0 {
		return nil
	}
	sum := sha256.Sum256(cut.piece)
	name := hex.EncodeToString(sum[:])
	cut.state.Parts = append(cut.state.Parts, name)
	cut.state.Sizes = append(cut.state.Sizes, int64(len(cut.piece)))
	cut.state.Size += int64(len(cut.piece))
	var err error
	if cut.each != nil {
		err = cut.each(name, cut.piece)
	}
	cut.piece, cut.roll = cut.piece[:0], 0
	return err
}

// end is what was written, in pieces.
func (cut *cutter) end() (FileState, error) {
	err := cut.flush()
	cut.state.Hash = hex.EncodeToString(cut.whole.Sum(nil))
	if len(cut.state.Parts) < 2 {
		cut.state.Parts, cut.state.Sizes = nil, nil
	}
	return cut.state, err
}

// seed keeps, as if they had arrived, the wanted pieces this device has in its
// own copies of the chats and in their sessions.
func (local *Local) seed(ctx context.Context, kept *record, chats []Passenger, pieces []string) error {
	wanted := map[string]bool{}
	for _, piece := range pieces {
		if isHash(piece) && !exists(filepath.Join(kept.blobs(), piece)) {
			wanted[piece] = true
		}
	}
	if len(wanted) == 0 || len(chats) == 0 {
		return nil
	}
	if err := kept.stage(); err != nil {
		return err
	}
	keep := func(hash string, piece []byte) error {
		if err := ctx.Err(); err != nil || !wanted[hash] {
			return err
		}
		delete(wanted, hash)
		_, err := storeBlob(filepath.Join(kept.blobs(), hash), hash, bytes.NewReader(piece))
		kept.touch(local.Transfers)
		return err
	}
	accounts := local.Host.Accounts()
	for _, chat := range chats {
		if len(wanted) == 0 {
			break
		}
		cut := newCutter(keep)
		if err := chat.Chat.Portable().writeWhole(cut); err != nil {
			return err
		}
		if _, err := cut.end(); err != nil {
			return err
		}
		if chat.Running {
			continue // it writes its session
		}
		_, files := agent.PackSession(chat.ID, chat.Config, accounts)
		for _, full := range files {
			if err := eachChunk(full, keep); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return ctx.Err()
}

// eachChunk reads a file in the pieces readState says.
func eachChunk(full string, each func(hash string, piece []byte) error) error {
	file, err := os.Open(full)
	if err != nil {
		return err
	}
	defer file.Close()
	buffer := make([]byte, chunk)
	for {
		n, err := io.ReadFull(file, buffer)
		if n > 0 {
			sum := sha256.Sum256(buffer[:n])
			if err := each(hex.EncodeToString(sum[:]), buffer[:n]); err != nil {
				return err
			}
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
