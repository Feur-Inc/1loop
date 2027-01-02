// SPDX-License-Identifier: MPL-2.0

package remoteapi

import (
	"compress/gzip"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
)

// The page of a chat a phone opens is a few hundred kilobytes of JSON,
// mostly what its tools printed: about a quarter of that compressed, so the
// chat opens sooner over a slow network. Every client already asks for gzip
// and reads it (Android's HttpURLConnection, Go's, browsers).

// compressFrom is the size from which a reply is worth compressing. The short
// ones, a pairing's token among them, are sent as they are.
const compressFrom = 4 << 10

var compressors = sync.Pool{New: func() any {
	writer, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	return writer
}}

// compressed is next with its large JSON replies compressed, for a client on
// another machine that takes them so.
func compressed(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") || r.Header.Get("Upgrade") != "" ||
			!strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") || fromHere(r) {
			next.ServeHTTP(w, r)
			return
		}
		reply := &compressedReply{ResponseWriter: w}
		defer reply.close()
		next.ServeHTTP(reply, r)
	})
}

// fromHere tells whether the client is on this machine (the phone app and its
// own 1loop), where compressing only costs time.
func fromHere(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback() && r.Header.Get("X-Forwarded-For") == ""
}

// compressedReply compresses a reply when its first write is a large piece of
// JSON: they are written whole. Streams and files go through untouched.
type compressedReply struct {
	http.ResponseWriter
	status  int // given to WriteHeader, not sent yet
	started bool
	zip     *gzip.Writer
}

func (reply *compressedReply) WriteHeader(status int) {
	if status < 200 {
		reply.ResponseWriter.WriteHeader(status)
	} else if reply.status == 0 {
		reply.status = status
	}
}

func (reply *compressedReply) start(size int) {
	if reply.started {
		return
	}
	reply.started = true
	header := reply.Header()
	if size >= compressFrom && (reply.status == 0 || reply.status == http.StatusOK) && header.Get("Content-Encoding") == "" &&
		strings.HasPrefix(header.Get("Content-Type"), "application/json") {
		header.Set("Content-Encoding", "gzip")
		header.Add("Vary", "Accept-Encoding")
		header.Del("Content-Length")
		reply.zip = compressors.Get().(*gzip.Writer)
		reply.zip.Reset(reply.ResponseWriter)
	}
	if reply.status != 0 {
		reply.ResponseWriter.WriteHeader(reply.status)
	}
}

func (reply *compressedReply) Write(data []byte) (int, error) {
	reply.start(len(data))
	if reply.zip != nil {
		return reply.zip.Write(data)
	}
	return reply.ResponseWriter.Write(data)
}

// Flush sends what was written, for the event streams.
func (reply *compressedReply) Flush() {
	reply.start(0)
	if reply.zip != nil {
		reply.zip.Flush()
	}
	if flusher, ok := reply.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Unwrap is for http.ResponseController (deadlines).
func (reply *compressedReply) Unwrap() http.ResponseWriter { return reply.ResponseWriter }

func (reply *compressedReply) close() {
	reply.start(0)
	if reply.zip != nil {
		reply.zip.Close()
		reply.zip.Reset(io.Discard)
		compressors.Put(reply.zip)
		reply.zip = nil
	}
}
