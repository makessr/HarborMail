package server

import (
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// logEntry is one captured log line. Sequence numbers let the page poll for
// new lines without resending the whole buffer.
type logEntry struct {
	Seq   int64  `json:"seq"`
	Stamp int64  `json:"stamp"`
	Level string `json:"level"`
	Line  string `json:"line"`
}

// logBuffer keeps the most recent log lines in memory. Writes come from the
// standard logger, which serializes its own output, so the mutex only protects
// readers of the admin endpoint.
type logBuffer struct {
	mu      sync.Mutex
	entries []logEntry
	seq     int64
	bytes   int
	limit   int
	maxLine int
}

const (
	logBufferLines  = 2000
	logBufferBytes  = 1 << 20
	logBufferLine   = 4 << 10
	logLevelAll     = "all"
	logLevelError   = "error"
	logPageResponse = 500
)

func newLogBuffer() *logBuffer {
	return &logBuffer{limit: logBufferLines, maxLine: logBufferLine}
}

// Write implements io.Writer so the buffer can sit beside stderr.
func (b *logBuffer) Write(p []byte) (int, error) {
	stamp := time.Now().Unix()
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, raw := range strings.Split(string(p), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if len(line) > b.maxLine {
			line = line[:b.maxLine] + "…"
		}
		b.seq++
		entry := logEntry{Seq: b.seq, Stamp: stamp, Level: logLevelOf(line), Line: line}
		b.entries = append(b.entries, entry)
		b.bytes += len(line)
		for len(b.entries) > b.limit || b.bytes > logBufferBytes {
			b.bytes -= len(b.entries[0].Line)
			b.entries = b.entries[1:]
		}
	}
	return len(p), nil
}

// logLevelOf classifies a line for filtering. The server logs failures with
// words such as "failed" or "error"; everything else is informational.
func logLevelOf(line string) string {
	lower := strings.ToLower(line)
	for _, marker := range []string{"error", "failed", "fatal", "panic"} {
		if strings.Contains(lower, marker) {
			return logLevelError
		}
	}
	return "info"
}

// since returns entries after the given sequence number, newest last.
func (b *logBuffer) since(seq int64, level string) []logEntry {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]logEntry, 0, len(b.entries))
	for _, entry := range b.entries {
		if entry.Seq <= seq {
			continue
		}
		if level == logLevelError && entry.Level != logLevelError {
			continue
		}
		out = append(out, entry)
	}
	if len(out) > logPageResponse {
		out = out[len(out)-logPageResponse:]
	}
	return out
}

// installLogCapture tees the standard logger into the in-memory buffer while
// keeping the usual stderr output for systemd and Docker logs. When
// HARBOR_LOG_FILE is set the lines are also appended to that file, and whatever
// it already holds is loaded into the buffer so the page survives a restart.
func (a *app) installLogCapture() {
	if a.logs == nil {
		a.logs = newLogBuffer()
	}
	writers := []io.Writer{os.Stderr, a.logs}
	path := strings.TrimSpace(os.Getenv("HARBOR_LOG_FILE"))
	if path != "" && a.logFile == nil {
		tailLogFile(path, a.logs)
		file, err := openLogFile(path)
		if err != nil {
			log.Printf("Log file unavailable, keeping logs in memory only: %v", err)
		} else {
			a.logFile = file
		}
	}
	if a.logFile != nil {
		writers = append(writers, a.logFile)
	}
	log.SetOutput(io.MultiWriter(writers...))
}

func (a *app) adminLogs(w http.ResponseWriter, r *http.Request, _ string) {
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	level := r.URL.Query().Get("level")
	if level != logLevelError {
		level = logLevelAll
	}
	entries := a.logs.since(after, level)
	file := ""
	if a.logFile != nil {
		file = a.logFile.path
	}
	w.Header().Set("Cache-Control", "no-store")
	reply(w, http.StatusOK, map[string]any{
		"entries": entries,
		"level":   level,
		"keep":    logBufferLines,
		"file":    file,
	})
}
