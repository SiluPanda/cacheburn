package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"
)

const maxInspectBodyBytes = 16 * 1024 * 1024 // 16 MiB in-memory inspection cap.

// Config configures the local byte-exact prefix-diff reverse proxy.
type Config struct {
	ListenAddr string
	Upstream   string
	OnEvent    func(TraceEvent)
}

// TraceEvent records one proxied LLM API request and its prefix diff.
// Authorization headers, API keys, and cookies are NEVER logged or persisted.
type TraceEvent struct {
	Seq        int        `json:"seq"`
	Timestamp  time.Time  `json:"timestamp"`
	Method     string     `json:"method"`
	Path       string     `json:"path"`
	Model      string     `json:"model,omitempty"`
	StatusCode int        `json:"status_code"`
	LatencyMs  float64    `json:"latency_ms"`
	Diff       PrefixDiff `json:"diff"`
}

// Server is an in-memory, zero-disk-write transparent reverse proxy for
// Anthropic Messages API, OpenAI Chat Completions / Responses API, and local
// vLLM / llama-server endpoints.
type Server struct {
	cfg      Config
	upstream *url.URL
	srv      *http.Server
	ln       net.Listener

	mu          sync.Mutex
	seq         int
	lastByRoute map[string][]byte
}

// New constructs a Server ready to ListenAndServe or Serve on an existing listener.
func New(cfg Config) (*Server, error) {
	if strings.TrimSpace(cfg.Upstream) == "" {
		cfg.Upstream = "https://api.anthropic.com"
	}
	if strings.TrimSpace(cfg.ListenAddr) == "" {
		cfg.ListenAddr = "127.0.0.1:8787"
	}
	u, err := url.Parse(cfg.Upstream)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("invalid upstream URL %q (expected http:// or https://)", cfg.Upstream)
	}

	s := &Server{
		cfg:         cfg,
		upstream:    u,
		lastByRoute: make(map[string][]byte),
	}

	rp := httputil.NewSingleHostReverseProxy(u)
	rp.FlushInterval = -1 // Stream SSE chunks immediately without buffering.
	origDirector := rp.Director
	rp.Director = func(req *http.Request) {
		origDirector(req)
		req.Host = u.Host
	}

	s.srv = &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           s.wrapHandler(rp),
		ReadHeaderTimeout: 30 * time.Second,
	}
	return s, nil
}

// Start binds the TCP listener and begins serving in the background.
// Returns the actual bound address (useful when ListenAddr is 127.0.0.1:0).
func (s *Server) Start() (string, error) {
	ln, err := net.Listen("tcp", s.cfg.ListenAddr)
	if err != nil {
		return "", fmt.Errorf("listen on %s: %w", s.cfg.ListenAddr, err)
	}
	s.ln = ln
	go func() {
		_ = s.srv.Serve(ln)
	}()
	return ln.Addr().String(), nil
}

// Shutdown gracefully stops the proxy server.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.srv.Shutdown(ctx)
}

func (s *Server) wrapHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		var bodyBytes []byte
		shouldInspect := r.Method == http.MethodPost && isJSONRequest(r)

		if shouldInspect && r.Body != nil {
			limited := io.LimitReader(r.Body, maxInspectBodyBytes+1)
			raw, err := io.ReadAll(limited)
			_ = r.Body.Close()
			if err == nil && len(raw) <= maxInspectBodyBytes {
				bodyBytes = raw
				r.Body = io.NopCloser(bytes.NewReader(raw))
				r.ContentLength = int64(len(raw))
			} else if err == nil {
				// Exceeded inspection cap; forward full stream without diffing.
				r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(raw), r.Body))
				shouldInspect = false
			}
		}

		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)

		if !shouldInspect || len(bodyBytes) == 0 {
			return
		}

		model := extractModelField(bodyBytes)
		routeKey := r.URL.Path

		s.mu.Lock()
		s.seq++
		seq := s.seq
		prev := s.lastByRoute[routeKey]
		// Store copy in memory only; never touch disk or headers.
		currCopy := make([]byte, len(bodyBytes))
		copy(currCopy, bodyBytes)
		s.lastByRoute[routeKey] = currCopy
		s.mu.Unlock()

		diff := DiffPrefix(prev, currCopy)
		ev := TraceEvent{
			Seq:        seq,
			Timestamp:  time.Now().UTC(),
			Method:     r.Method,
			Path:       r.URL.Path,
			Model:      model,
			StatusCode: rec.status,
			LatencyMs:  float64(time.Since(start).Microseconds()) / 1000.0,
			Diff:       diff,
		}
		if s.cfg.OnEvent != nil {
			s.cfg.OnEvent(ev)
		}
	})
}

func isJSONRequest(r *http.Request) bool {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		return true
	}
	p := strings.ToLower(r.URL.Path)
	return strings.HasSuffix(p, "/messages") ||
		strings.HasSuffix(p, "/chat/completions") ||
		strings.HasSuffix(p, "/responses")
}

func extractModelField(body []byte) string {
	var head struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(body, &head) == nil {
		return head.Model
	}
	return ""
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Flush() {
	if fl, ok := r.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}
