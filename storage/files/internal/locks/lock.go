package locks

import (
	"os"
	"path/filepath"
	"sync"
)

type rwEntry struct {
	mu   sync.RWMutex
	refs int
}

type Locker struct {
	mu      sync.Mutex
	entries map[string]*rwEntry
}

func NewLocker() *Locker {
	return &Locker{entries: make(map[string]*rwEntry)}
}

func (m *Locker) acquire(key string) *rwEntry {
	m.mu.Lock()
	e, ok := m.entries[key]
	if !ok {
		e = &rwEntry{}
		m.entries[key] = e
	}
	e.refs++
	m.mu.Unlock()
	return e
}

func (m *Locker) release(key string, e *rwEntry) {
	m.mu.Lock()
	e.refs--
	if e.refs == 0 {
		delete(m.entries, key)
	}
	m.mu.Unlock()
}

// Lock is an exclusive lock; it blocks both read and write.
func (m *Locker) Lock(path string) (func() error, error) {
	return m.lock(path, true)
}

// RLock is a shared lock; it blocks only write.
func (m *Locker) RLock(path string) (func() error, error) {
	return m.lock(path, false)
}

func (m *Locker) lock(path string, exclusive bool) (unlock func() error, err error) {
	path, err = filepath.Abs(path)
	if err != nil {
		return nil, err
	}

	e := m.acquire(path)
	if exclusive {
		e.mu.Lock()
	} else {
		e.mu.RLock()
	}

	cleanup := func() {
		if exclusive {
			e.mu.Unlock()
		} else {
			e.mu.RUnlock()
		}
		m.release(path, e)
	}

	var f *os.File
	f, err = flock(path, exclusive)
	if err != nil {
		cleanup()
		return nil, err
	}

	return func() error {
		err = f.Close()
		cleanup()
		return err
	}, nil
}
