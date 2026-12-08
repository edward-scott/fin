//line docs/05-Web-Server-and-Datastar.md:83
package web

import (
	"bufio"
	"net"
	"net/http"
	"strings"

	"github.com/andybalholm/brotli"
)

type brotliResponseWriter struct {
	http.ResponseWriter
	writer      *brotli.Writer
	wroteHeader bool
}

func (b *brotliResponseWriter) WriteHeader(statusCode int) {
	if b.wroteHeader {
		return
	}
	b.wroteHeader = true
	b.Header().Del("Content-Length")
	b.ResponseWriter.WriteHeader(statusCode)
}

func (b *brotliResponseWriter) Write(p []byte) (int, error) {
	if !b.wroteHeader {
		if b.Header().Get("Content-Type") == "" {
			b.Header().Set("Content-Type", http.DetectContentType(p))
		}
		b.WriteHeader(http.StatusOK)
	}
	return b.writer.Write(p)
}

func (b *brotliResponseWriter) Flush() {
	if !b.wroteHeader {
		b.WriteHeader(http.StatusOK)
	}
	_ = b.writer.Flush()
	if f, ok := b.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (b *brotliResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := b.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}

// BrotliMiddleware compresses HTTP and Datastar SSE responses using Brotli whenever the client
// advertises "br" in Accept-Encoding, flushing per SSE event and emitting the final Brotli
// end-of-stream block when the handler returns.
func BrotliMiddleware(level int) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("Vary", "Accept-Encoding")
			if !strings.Contains(r.Header.Get("Accept-Encoding"), "br") {
				next.ServeHTTP(w, r)
				return
			}

			w.Header().Set("Content-Encoding", "br")
			bw := brotli.NewWriterLevel(w, level)
			defer bw.Close()

			next.ServeHTTP(&brotliResponseWriter{
				ResponseWriter: w,
				writer:         bw,
			}, r)
		})
	}
}
