// Package server exposes the local read-only API. Page refresh has a
// separate, short-lived receiver and is never enabled on this listener.
package server

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/engine"
	"github.com/wonderstone/ai-limit/go-core/internal/model"
)

const DefaultHost = "127.0.0.1"
const DefaultPort = 17655

// Preserve the reference Handler.version_string() as a compatibility header.
const serverHeader = "ai-limit-local-api/0 Python/3.13.9"

//go:embed page_sync.html
var page string

type Handler struct{ Engine *engine.Engine }

func Flag(values url.Values, key string) bool {
	for _, s := range values[key] {
		if s == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "1", "yes", "true", "on":
			return true
		}
		return false
	}
	return false
}
func loopback(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}
func Address(host string, port int) (string, error) {
	if !loopback(host) || port < 0 || port > 65535 {
		return "", fmt.Errorf("invalid loopback address")
	}
	if strings.EqualFold(host, "localhost") {
		host = DefaultHost
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}
func New(e *engine.Engine) *http.Server {
	timeout := engine.Seconds("SOCKET_TIMEOUT_SECONDS", 15)
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &http.Server{Handler: Handler{e}, ReadTimeout: timeout, ReadHeaderTimeout: timeout, WriteTimeout: timeout, IdleTimeout: timeout, MaxHeaderBytes: 64 << 10, ErrorLog: log.New(io.Discard, "", 0)}
}
func write(w http.ResponseWriter, status int, kind string, b []byte) {
	w.Header().Set("Content-Type", kind+"; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	_, _ = w.Write(b)
}
func writeJSON(w http.ResponseWriter, status int, data any) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(data); err != nil {
		write(w, 500, "application/json", []byte(`{"error":"serialization_failed"}`))
		return
	}
	write(w, status, "application/json", bytes.TrimSuffix(b.Bytes(), []byte("\n")))
}
func (h Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Server", serverHeader)
	peer, _, _ := net.SplitHostPort(r.RemoteAddr)
	host := r.Host
	if s, _, e := net.SplitHostPort(host); e == nil {
		host = s
	}
	if !loopback(peer) || !loopback(strings.Trim(host, "[]")) {
		writeJSON(w, 403, model.Object{"error": "forbidden"})
		return
	}
	if r.Method != "GET" {
		body := fmt.Sprintf(`<!DOCTYPE HTML>
<html lang="en">
    <head>
        <meta charset="utf-8">
        <title>Error response</title>
    </head>
    <body>
        <h1>Error response</h1>
        <p>Error code: 501</p>
        <p>Message: Unsupported method ('%s').</p>
        <p>Error code explanation: 501 - Server does not support this operation.</p>
    </body>
</html>
`, strings.ReplaceAll(html.EscapeString(r.Method), "&#39;", "'"))
		w.Header().Set("Connection", "close")
		write(w, 501, "text/html", []byte(body))
		return
	}
	path := r.URL.EscapedPath()
	// urlparse strips the last segment's path parameters and leaves escapes intact.
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		last, _, _ := strings.Cut(path[i:], ";")
		path = path[:i] + last
	}
	args := r.URL.Query()
	allow := Flag(args, "allow_app_server")
	switch path {
	case "/page-sync":
		w.Header().Set("Referrer-Policy", "no-referrer")
		write(w, 200, "text/html", []byte(page))
		return
	case "/health":
		writeJSON(w, 200, h.Engine.Health())
		return
	case "/quota", "/v1/quota":
		writeJSON(w, 200, h.Engine.Quota(r.Context(), allow, Flag(args, "fresh")))
		return
	}
	for _, prefix := range []string{"/v1/quota/", "/quota/"} {
		if name, ok := strings.CutPrefix(path, prefix); ok {
			h.single(w, r, path, name, allow)
			return
		}
	}
	notFound(w, path)
}
func (h Handler) single(w http.ResponseWriter, r *http.Request, path, name string, allow bool) {
	switch name {
	case "codex", "claude", "copilot", "grok", "venice", "runninghub", "cloudflare":
	case "google-flow":
		name = "google_flow"
	default:
		notFound(w, path)
		return
	}
	writeJSON(w, 200, h.Engine.Provider(r.Context(), name, allow))
}
func notFound(w http.ResponseWriter, path string) {
	writeJSON(w, 404, model.Object{"error": "not_found", "path": path})
}
