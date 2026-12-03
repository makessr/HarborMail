package server

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenLogFileRejectsRelativePath(t *testing.T) {
	if _, err := openLogFile(filepath.Join("logs", "harbor.log")); err == nil {
		t.Fatal("relative log paths must be rejected")
	}
}

func TestRotatingLogFileRotatesAtTheLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "harbor.log")
	file, err := openLogFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })
	file.maxBytes = 200
	file.keep = 2

	line := strings.Repeat("x", 99) + "\n"
	for i := 0; i < 7; i++ {
		if _, err := file.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}

	current, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(current) == 0 || len(current) > 200 {
		t.Fatalf("current log file should stay under the limit, got %d bytes", len(current))
	}
	first, err := os.Stat(path + ".1")
	if err != nil {
		t.Fatalf("rotation should leave a .1 file: %v", err)
	}
	if first.Size() == 0 {
		t.Fatal("rotated file is empty")
	}
	second, err := os.Stat(path + ".2")
	if err != nil {
		t.Fatalf("rotation should shift older files: %v", err)
	}
	if second.Size() == 0 {
		t.Fatal("second rotated file is empty")
	}
}

func TestInstallLogCaptureHydratesHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "harbor.log")
	if err := os.WriteFile(path, []byte(
		"2026/12/03 09:00:00 startup ok\n2026/12/03 09:00:01 login failed for owner@example.test\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HARBOR_LOG_FILE", path)

	previous := log.Writer()
	a := &app{}
	a.installLogCapture()
	t.Cleanup(func() {
		log.SetOutput(previous)
		file := a.logFile
		a.logFile = nil
		file.Close()
	})

	entries := a.logs.since(0, logLevelAll)
	if len(entries) != 2 {
		t.Fatalf("expected the existing lines to be loaded, got %d", len(entries))
	}
	if entries[1].Level != logLevelError {
		t.Fatalf("failed login should classify as error, got %q", entries[1].Level)
	}

	log.Print("queue drained")
	entries = a.logs.since(0, logLevelAll)
	if len(entries) != 3 || !strings.Contains(entries[2].Line, "queue drained") {
		t.Fatalf("live log line missing from the buffer: %+v", entries)
	}
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(onDisk), "queue drained") {
		t.Fatalf("live log line missing from the file: %q", string(onDisk))
	}
}
