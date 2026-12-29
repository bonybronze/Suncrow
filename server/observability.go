package server

import (
	"context"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.bytes += int64(n)
	return n, err
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func slowRequestThreshold() time.Duration {
	raw := strings.TrimSpace(os.Getenv("SUNCROW_SLOW_REQUEST_MS"))
	if raw == "" {
		return 500 * time.Millisecond
	}
	ms, err := strconv.Atoi(raw)
	if err != nil || ms <= 0 {
		return 500 * time.Millisecond
	}
	return time.Duration(ms) * time.Millisecond
}

func isStreamingRequest(r *http.Request) bool {
	if r.Header.Get("Upgrade") != "" {
		return true
	}
	if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") {
		return true
	}
	return strings.HasSuffix(r.URL.Path, "/events") || strings.HasSuffix(r.URL.Path, "/stream")
}

// withSlowRequestLog records slow API requests without buffering bodies. SSE,
// websocket and other upgrade requests are passed through untouched so their
// streaming interfaces keep working.
func (s *Server) withSlowRequestLog(next http.Handler) http.Handler {
	threshold := slowRequestThreshold()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isStreamingRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		elapsed := time.Since(start)
		if elapsed >= threshold {
			log.Printf("[slow-request] method=%s path=%s status=%d duration_ms=%d response_bytes=%d",
				r.Method, r.URL.Path, sw.status, elapsed.Milliseconds(), sw.bytes)
		}
	})
}

// runDBStatsMonitor periodically logs connection pool pressure so pool
// exhaustion can be diagnosed from the existing server logs.
func (s *Server) runDBStatsMonitor(ctx context.Context) {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if s.m == nil || s.m.pg == nil {
			continue
		}
		stats := s.m.pg.Stats()
		active := 0
		qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_ = s.m.pg.QueryRowContext(qctx, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND state='active' AND now()-query_start > interval '1 second'`).Scan(&active)
		cancel()
		log.Printf("[db-pool] open=%d in_use=%d idle=%d wait_count=%d wait_ms=%d max_open=%d long_queries=%d",
			stats.OpenConnections, stats.InUse, stats.Idle, stats.WaitCount, stats.WaitDuration.Milliseconds(),
			stats.MaxOpenConnections, active)
	}
}
