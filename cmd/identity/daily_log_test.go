package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDailyFileWriter_RollsOverAtUTCMidnight(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	current := time.Date(2026, 12, 13, 23, 59, 50, 0, time.UTC)

	w, err := newDailyFileWriterWithClock(dir, "identity", func() time.Time { return current })
	if err != nil {
		t.Fatalf("newDailyFileWriterWithClock: %v", err)
	}
	defer func() {
		if err := w.Close(); err != nil {
			t.Errorf("close writer: %v", err)
		}
	}()

	if _, err := w.Write([]byte("{\"msg\":\"day1-a\"}\n")); err != nil {
		t.Fatalf("write day1-a: %v", err)
	}
	if _, err := w.Write([]byte("{\"msg\":\"day1-b\"}\n")); err != nil {
		t.Fatalf("write day1-b: %v", err)
	}

	// Advance past UTC midnight.
	current = time.Date(2026, 12, 14, 0, 0, 5, 0, time.UTC)
	if _, err := w.Write([]byte("{\"msg\":\"day2-a\"}\n")); err != nil {
		t.Fatalf("write day2-a: %v", err)
	}

	day1, err := os.ReadFile(filepath.Join(dir, "identity-2026-12-13.log"))
	if err != nil {
		t.Fatalf("read day1 log: %v", err)
	}
	wantDay1 := "{\"msg\":\"day1-a\"}\n{\"msg\":\"day1-b\"}\n"
	if string(day1) != wantDay1 {
		t.Fatalf("day1 content mismatch: got %q, want %q", string(day1), wantDay1)
	}

	day2, err := os.ReadFile(filepath.Join(dir, "identity-2026-12-14.log"))
	if err != nil {
		t.Fatalf("read day2 log: %v", err)
	}
	wantDay2 := "{\"msg\":\"day2-a\"}\n"
	if string(day2) != wantDay2 {
		t.Fatalf("day2 content mismatch: got %q, want %q", string(day2), wantDay2)
	}
}

func TestDailyFileWriter_DefaultClockReopenCloseAndErrors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	w, err := newDailyFileWriter(dir, "identity")
	if err != nil {
		t.Fatalf("newDailyFileWriter: %v", err)
	}
	if _, err := w.Write([]byte("line1\n")); err != nil {
		t.Fatalf("write line1: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("first close: %v", err)
	}
	// Second close on nil file is a no-op
	if err := w.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	// Write after close reopens transparently
	if _, err := w.Write([]byte("line2\n")); err != nil {
		t.Fatalf("write after close: %v", err)
	}
	_ = w.Close()

	// Invalid dir (file path used as directory) fails fast
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newDailyFileWriter(blocker, "identity"); err == nil {
		t.Fatal("expected error when log dir is a regular file")
	}
}
