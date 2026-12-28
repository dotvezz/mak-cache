package locks

import (
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLocker_LockAndRLockBasic(t *testing.T) {
	l := NewLocker()
	lockPath := filepath.Join(t.TempDir(), "item.lock")

	unlock, err := l.Lock(lockPath)
	if err != nil {
		t.Fatalf("Lock() unexpected error: %v", err)
	}
	if err := unlock(); err != nil {
		t.Fatalf("unlock() unexpected error: %v", err)
	}

	runlock, err := l.RLock(lockPath)
	if err != nil {
		t.Fatalf("RLock() unexpected error: %v", err)
	}
	if err := runlock(); err != nil {
		t.Fatalf("runlock() unexpected error: %v", err)
	}

	l.mu.Lock()
	remaining := len(l.entries)
	l.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected entries map to be empty after unlocks, got %d", remaining)
	}
}

func TestLocker_ConcurrentRLock(t *testing.T) {
	l := NewLocker()
	lockPath := filepath.Join(t.TempDir(), "shared.lock")

	const readers = 4
	entered := make(chan struct{}, readers)
	release := make(chan struct{})

	var wg sync.WaitGroup
	errs := make(chan error, readers)

	for range readers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unlock, err := l.RLock(lockPath)
			if err != nil {
				errs <- err
				return
			}
			entered <- struct{}{}
			<-release
			if err := unlock(); err != nil {
				errs <- err
			}
		}()
	}

	for range readers {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			close(release)
			t.Fatal("timed out waiting for concurrent RLock acquisitions")
		}
	}

	close(release)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent RLock error: %v", err)
	}
}

func TestLocker_ExclusiveLockBlocksOthers(t *testing.T) {
	l := NewLocker()
	lockPath := filepath.Join(t.TempDir(), "exclusive.lock")

	unlock, err := l.Lock(lockPath)
	if err != nil {
		t.Fatalf("Lock() unexpected error: %v", err)
	}

	var acquired atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		u, err := l.Lock(lockPath)
		if err != nil {
			t.Errorf("second Lock() unexpected error: %v", err)
			return
		}
		acquired.Store(true)
		_ = u()
	}()

	time.Sleep(50 * time.Millisecond)
	if acquired.Load() {
		_ = unlock()
		t.Fatal("expected second Lock() to block while first exclusive lock is held")
	}

	if err := unlock(); err != nil {
		t.Fatalf("unlock() unexpected error: %v", err)
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for second Lock() after release")
	}

	if !acquired.Load() {
		t.Fatal("expected second Lock() to acquire after first was released")
	}
}

func TestLocker_InvalidDirectoryReturnsError(t *testing.T) {
	l := NewLocker()
	badPath := filepath.Join(t.TempDir(), "nonexistent", "dir", "item.lock")

	if _, err := l.Lock(badPath); err == nil {
		t.Fatal("expected error locking file in nonexistent directory, got nil")
	}
}
