// SPDX-License-Identifier: MPL-2.0

package projectsync

// A transfer's steps between two devices: POST /api/transfers/{id}/{step},
// each with the JSON of its arguments and of its result. The pieces go as a
// compressed archive.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sync"

	"github.com/klauspost/compress/zstd"

	"1loop/internal/agent"
	"1loop/internal/core"
)

// TransferRoute is where a step is asked for.
const TransferRoute = "POST /api/transfers/{id}/{step}"

type packArgs struct {
	Accounts []agent.TravelAccount `json:"accounts"`
	Chats    map[string]ChatState  `json:"chats"`
}

type holdArgs struct {
	Now bool `json:"now"`
}
type releaseArgs struct {
	Placed Placed `json:"placed"`
	Base   Base   `json:"base"`
}
type returnArgs struct {
	Problem string `json:"problem"`
}
type dropArgs struct {
	Forget bool `json:"forget"`
}

// problems are the errors that keep their meaning from a device to another.
var problems = map[string]error{"changed": ErrChanged, "returned": ErrReturned, "missing": ErrMissing, "unknown": errUnknown, "busy": errBusy}

// unreachable says whether the device may answer if it is asked again.
func unreachable(err error) bool {
	var answered *peerError
	if errors.As(err, &answered) {
		return answered.status == http.StatusBadGateway || answered.status == http.StatusServiceUnavailable || answered.status == http.StatusGatewayTimeout
	}
	var network *url.Error // no answer; everything else comes from this device
	return errors.As(err, &network) || errors.Is(err, errCut)
}

var errCut = errors.New("The connection was cut")

// step asks the peer for one, reply being where its result goes.
func (peer *Peer) step(ctx context.Context, id, name string, args, reply any) error {
	data, err := json.Marshal(args)
	if err != nil {
		return err
	}
	response, err := peer.request(ctx, "POST", "/api/transfers/"+url.PathEscape(id)+"/"+name, bytes.NewReader(data), "application/json")
	if err != nil {
		var answered *peerError
		if errors.As(err, &answered) && answered.status == http.StatusNotFound {
			return errors.New("update 1loop there first: its version does not know transfers")
		}
		return err
	}
	defer response.Body.Close()
	if err := json.NewDecoder(io.LimitReader(response.Body, maxListing)).Decode(reply); err != nil {
		return errors.Join(errCut, err)
	}
	return nil
}

func (peer *Peer) Open(ctx context.Context, opening Opening) (opened Opened, err error) {
	err = peer.step(ctx, opening.ID, "open", opening, &opened)
	return opened, err
}

func (peer *Peer) Hold(ctx context.Context, id string, now bool) (busy []string, err error) {
	err = peer.step(ctx, id, "hold", holdArgs{now}, &busy)
	return busy, err
}

func (peer *Peer) Pack(ctx context.Context, id string, accounts []agent.TravelAccount, there map[string]ChatState) (packed Packed, err error) {
	err = peer.step(ctx, id, "pack", packArgs{accounts, there}, &packed)
	return packed, err
}

func (peer *Peer) Release(ctx context.Context, id string, placed Placed, base Base) error {
	return peer.step(ctx, id, "release", releaseArgs{placed, base}, new(any))
}

func (peer *Peer) Return(ctx context.Context, id, problem string) error {
	return peer.step(ctx, id, "return", returnArgs{problem}, new(any))
}

func (peer *Peer) Erase(ctx context.Context, id string) (erased Erased, err error) {
	err = peer.step(ctx, id, "erase", struct{}{}, &erased)
	return erased, err
}

func (peer *Peer) Commit(ctx context.Context, id string, order Order) (placed Placed, err error) {
	err = peer.step(ctx, id, "commit", order, &placed)
	return placed, err
}

func (peer *Peer) Verify(ctx context.Context, id string, expected map[string]string) (wrong []string, err error) {
	err = peer.step(ctx, id, "verify", expected, &wrong)
	return wrong, err
}

func (peer *Peer) Start(ctx context.Context, id string) error {
	return peer.step(ctx, id, "start", struct{}{}, new(any))
}

func (peer *Peer) Drop(ctx context.Context, id string, forget bool) error {
	return peer.step(ctx, id, "drop", dropArgs{forget}, new(any))
}

func (peer *Peer) Fetch(ctx context.Context, id string, wants []Want, w io.Writer) error {
	data, err := json.Marshal(wants)
	if err != nil {
		return err
	}
	response, err := peer.request(ctx, "POST", "/api/transfers/"+url.PathEscape(id)+"/fetch", bytes.NewReader(data), "application/json")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	pieces, err := zstd.NewReader(response.Body, zstd.WithDecoderMaxMemory(64<<20))
	if err != nil {
		return err
	}
	defer pieces.Close()
	// An error of w is this device's, one of the answer is the network's.
	into := &writeFailure{Writer: w}
	if _, err := io.Copy(into, pieces); err != nil {
		if into.err != nil {
			return into.err
		}
		return errors.Join(errCut, err)
	}
	return nil
}

type writeFailure struct {
	io.Writer
	err error
}

func (failure *writeFailure) Write(p []byte) (n int, err error) {
	n, failure.err = failure.Writer.Write(p)
	return n, failure.err
}

func (peer *Peer) Put(ctx context.Context, id string, r io.Reader) (stored []string, err error) {
	reader, writer := io.Pipe()
	defer reader.Close()
	source := &readFailure{Reader: r}
	go func() {
		packer, err := zstd.NewWriter(writer, zstd.WithEncoderLevel(zstd.SpeedFastest))
		if err == nil {
			_, err = io.Copy(packer, source)
			if closeErr := packer.Close(); err == nil {
				err = closeErr
			}
		}
		writer.CloseWithError(err)
	}()
	response, err := peer.request(ctx, "POST", "/api/transfers/"+url.PathEscape(id)+"/put", reader, "application/zstd")
	if err != nil {
		if cause := source.failure(); cause != nil {
			return nil, cause
		}
		return nil, err
	}
	defer response.Body.Close()
	if err := json.NewDecoder(response.Body).Decode(&stored); err != nil {
		return nil, errors.Join(errCut, err)
	}
	return stored, nil
}

// readFailure keeps why reading what is sent failed.
type readFailure struct {
	io.Reader
	mu  sync.Mutex
	err error
}

func (failure *readFailure) Read(p []byte) (int, error) {
	n, err := failure.Reader.Read(p)
	if err != nil && err != io.EOF {
		failure.mu.Lock()
		failure.err = err
		failure.mu.Unlock()
	}
	return n, err
}

func (failure *readFailure) failure() error {
	failure.mu.Lock()
	defer failure.mu.Unlock()
	return failure.err
}

// ServeTransfer answers a paired device that leads a transfer.
func (local *Local) ServeTransfer(w http.ResponseWriter, r *http.Request) {
	id, ctx := r.PathValue("id"), r.Context()
	var result any = map[string]bool{"ok": true}
	var err error
	read := func(args any) bool {
		if readListing(r, args) != nil {
			core.Fail(w, http.StatusBadRequest, "Invalid transfer request")
			return false
		}
		return true
	}
	if local.Host == nil || local.Transfers == nil {
		core.Fail(w, http.StatusNotFound, "Transfers are not available here")
		return
	}
	switch r.PathValue("step") {
	case "open":
		var args Opening
		if !read(&args) {
			return
		}
		args.ID, args.Remote = id, true
		result, err = local.Open(ctx, args)
	case "fetch":
		var args []Want
		if !read(&args) {
			return
		}
		w.Header().Set("Content-Type", "application/zstd")
		packer, packErr := zstd.NewWriter(w, zstd.WithEncoderLevel(zstd.SpeedFastest))
		if packErr != nil {
			core.Fail(w, http.StatusInternalServerError, packErr.Error())
			return
		}
		lazy := &firstWrite{Writer: packer}
		if err = local.Fetch(ctx, id, args, lazy); err == nil {
			packer.Close()
			return
		}
		if lazy.wrote { // too late to say why
			panic(http.ErrAbortHandler)
		}
	case "hold":
		var args holdArgs
		if !read(&args) {
			return
		}
		result, err = local.Hold(ctx, id, args.Now)
	case "pack":
		var args packArgs
		if !read(&args) {
			return
		}
		result, err = local.Pack(ctx, id, args.Accounts, args.Chats)
	case "release":
		var args releaseArgs
		if !read(&args) {
			return
		}
		err = local.Release(ctx, id, args.Placed, args.Base)
	case "return":
		var args returnArgs
		if !read(&args) {
			return
		}
		err = local.Return(ctx, id, args.Problem)
	case "erase":
		result, err = local.Erase(ctx, id)
	case "put":
		pieces, readErr := zstd.NewReader(r.Body, zstd.WithDecoderMaxMemory(64<<20))
		if readErr != nil {
			core.Fail(w, http.StatusBadRequest, "Invalid transfer")
			return
		}
		defer pieces.Close()
		result, err = local.Put(ctx, id, pieces)
	case "commit":
		var args Order
		if !read(&args) {
			return
		}
		// A lost connection does not stop it half way.
		result, err = local.Commit(context.WithoutCancel(ctx), id, args)
	case "verify":
		var args map[string]string
		if !read(&args) {
			return
		}
		result, err = local.Verify(ctx, id, args)
	case "start":
		err = local.Start(ctx, id)
	case "drop":
		var args dropArgs
		if !read(&args) {
			return
		}
		err = local.Drop(ctx, id, args.Forget)
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		code := ""
		for name, known := range problems {
			if errors.Is(err, known) {
				code = name
			}
		}
		core.WriteJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": code})
		return
	}
	core.WriteJSON(w, http.StatusOK, result)
}

type firstWrite struct {
	io.Writer
	wrote bool
}

func (first *firstWrite) Write(p []byte) (int, error) {
	first.wrote = true
	return first.Writer.Write(p)
}
