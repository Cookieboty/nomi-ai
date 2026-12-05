package utils

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Cancel after Flush has already taken the pending produce must not recreate the file.
func TestFileWriterCancelDuringFlushDoesNotRecreate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "messages.json")
	if err := os.WriteFile(path, []byte(`[{"id":"m1"}]`), 0o666); err != nil {
		t.Fatal(err)
	}

	var (
		started sync.WaitGroup
		release sync.WaitGroup
	)
	started.Add(1)
	release.Add(1)

	w := NewFileWriter(1, func(string, error) {})
	defer w.Dispose()

	w.Schedule(path, func() (string, error) {
		started.Done()
		release.Wait()
		// Mimic a late persist after the tab's in-memory messages were dropped:
		// rewriting "[]" would recreate a deleted transcript file.
		return "[]", nil
	})

	// Flush runs produce on the caller goroutine; keep it off the test goroutine.
	doneCh := make(chan (<-chan struct{}), 1)
	go func() { doneCh <- w.Flush() }()
	started.Wait()
	w.Cancel(path)
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	release.Done()
	var done <-chan struct{}
	select {
	case done = <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("flush did not return")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("flush write goroutine did not finish")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("cancelled flush recreated %s: %v", path, err)
	}
}

func TestFileWriterSkipErrorDoesNotWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gone.json")
	w := NewFileWriter(1, func(string, error) {
		t.Fatal("ErrWriteSkipped must not call onError")
	})
	defer w.Dispose()
	w.Schedule(path, func() (string, error) {
		return "[]", ErrWriteSkipped
	})
	<-w.Flush()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("skipped write created %s: %v", path, err)
	}
}
