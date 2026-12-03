package server

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	logFileMaxBytes = 10 << 20
	logFileKeep     = 3
	logHistoryLines = 200
	logHistoryBytes = 256 << 10
)

// rotatingLogFile appends log lines to a file and rotates it once it grows past
// maxBytes, keeping a few older copies beside it. It never blocks the server: a
// write error disables the sink and logs one note to stderr instead.
type rotatingLogFile struct {
	mu       sync.Mutex
	path     string
	file     *os.File
	size     int64
	maxBytes int64
	keep     int
	broken   bool
}

// openLogFile validates the path, creates the parent directory when possible and
// opens the file for appending. The path must be absolute so a different working
// directory cannot silently move the log somewhere unexpected.
func openLogFile(path string) (*rotatingLogFile, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("HARBOR_LOG_FILE must be an absolute path, got %q", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	return &rotatingLogFile{path: path, file: file, size: info.Size(), maxBytes: logFileMaxBytes, keep: logFileKeep}, nil
}

// Write implements io.Writer for the standard logger.
func (f *rotatingLogFile) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.broken {
		return len(p), nil
	}
	if f.size+int64(len(p)) > f.maxBytes {
		if err := f.rotateLocked(); err != nil {
			f.broken = true
			log.Printf("Log file disabled after rotate failed: %v", err)
			return len(p), nil
		}
	}
	written, err := f.file.Write(p)
	f.size += int64(written)
	if err != nil {
		f.broken = true
		log.Printf("Log file disabled after write failed: %v", err)
		return len(p), nil
	}
	return len(p), nil
}

func (f *rotatingLogFile) rotateLocked() error {
	if err := f.file.Close(); err != nil {
		return err
	}
	for index := f.keep - 1; index >= 1; index-- {
		from := f.path + "." + fmt.Sprint(index)
		to := f.path + "." + fmt.Sprint(index+1)
		if err := os.Rename(from, to); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := os.Rename(f.path, f.path+".1"); err != nil && !os.IsNotExist(err) {
		return err
	}
	file, err := os.OpenFile(f.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	f.file = file
	f.size = 0
	return nil
}

// Close releases the file handle; the logger must be restored by the caller.
func (f *rotatingLogFile) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file == nil {
		return nil
	}
	err := f.file.Close()
	f.file = nil
	return err
}

// tailLogFile copies the last logHistoryLines lines of an existing file into the
// in-memory buffer so the admin page shows history after a restart.
func tailLogFile(path string, logs *logBuffer) {
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return
	}
	start := info.Size() - logHistoryBytes
	if start < 0 {
		start = 0
	}
	if _, err := file.Seek(start, io.SeekStart); err != nil {
		return
	}
	data, err := io.ReadAll(io.LimitReader(file, logHistoryBytes))
	if err != nil {
		return
	}
	lines := strings.Split(string(data), "\n")
	if start > 0 && len(lines) > 0 {
		lines = lines[1:]
	}
	if len(lines) > logHistoryLines {
		lines = lines[len(lines)-logHistoryLines:]
	}
	logs.appendHistory(lines, info.ModTime())
}

// appendHistory adds lines read from disk without bumping the wall clock, so a
// hydrated entry keeps the timestamp of the file it came from.
func (b *logBuffer) appendHistory(lines []string, stamp time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	at := stamp.Unix()
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if len(line) > b.maxLine {
			line = line[:b.maxLine] + "…"
		}
		b.seq++
		b.entries = append(b.entries, logEntry{Seq: b.seq, Stamp: at, Level: logLevelOf(line), Line: line})
		b.bytes += len(line)
	}
	for len(b.entries) > b.limit || b.bytes > logBufferBytes {
		b.bytes -= len(b.entries[0].Line)
		b.entries = b.entries[1:]
	}
}
