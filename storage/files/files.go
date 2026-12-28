package files

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/dotvezz/mak-cache/cache"
	"github.com/dotvezz/mak-cache/config"
	"github.com/dotvezz/mak-cache/storage"
	"github.com/dotvezz/mak-cache/storage/files/internal/locks"
	"github.com/dotvezz/mak-cache/storage/files/internal/lru"

	"github.com/prometheus/client_golang/prometheus"
)

var now = time.Now
var locker = locks.NewLocker()

type Provider[C any, T interface {
	*C
	storage.Storable
}] struct {
	dir        string
	bytesLimit int64
	lru        lru.Tracker

	// TODO: Block-aware storage consumption counting?
	storedBytes atomic.Int64

	hits        prometheus.Counter
	gets        prometheus.Counter
	readSeconds prometheus.Histogram
	items       prometheus.GaugeFunc
	bytes       prometheus.GaugeFunc

	sets       prometheus.Counter
	setSeconds prometheus.Histogram
}

func (p *Provider[C, T]) path(key string) (string, error) {
	return filepath.Abs(p.dir + "/" + key)
}

func (p *Provider[C, T]) evict(path string) error {
	unlock, err := locker.Lock(path + ".lock")
	if err != nil {
		return err
	}
	f, err := os.Open(path)
	defer func() {
		f.Close()
		unlock()
	}()
	if err != nil {
		return err
	}
	f2i, err := f.Stat()
	if err != nil {
		return err
	}

	p.storedBytes.Add(-f2i.Size())
	os.Remove(path)
	return nil
}

func (p *Provider[C, T]) Get(_ context.Context, key string) (v T, err error) {
	if p.gets != nil {
		p.gets.Inc()
	}

	path, err := p.path(key)
	if err != nil {
		return
	}

	unlock, err := locker.RLock(path + ".lock")
	if err != nil {
		return
	}
	defer unlock()

	f, err := os.Open(path)
	if err != nil {
		return v, storage.ErrNotFound
	}

	v = new(C)
	switch vt := storage.Storable(v).(type) {
	case *cache.Entry:
		bf := bufio.NewReader(f)
		err = vt.UnmarshalWithoutBody(bf)
		if err != nil {
			f.Close()
			return
		}
		f.Seek(int64(-(bf.Buffered())), io.SeekCurrent)
		vt.SetReader(f)
	default:
		v.Unmarshal(bufio.NewReader(f))
		if err != nil {
			f.Close()
			return
		}
	}

	if v.EvictAt().Before(now()) {
		f.Close()
		return v, storage.ErrNotFound
	}

	return
}

func (p *Provider[C, T]) Set(_ context.Context, key string, val T) error {
	if p.setSeconds != nil {
		start := now()
		defer func() {
			p.setSeconds.Observe(now().Sub(start).Seconds())
			p.sets.Inc()
		}()
	}

	path, err := p.path(key)
	if err != nil {
		return err
	}

	unlock, err := locker.Lock(path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()

	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	bf := bufio.NewWriter(f)
	if err = val.MarshalTo(bf); err != nil {
		return err
	}
	if err = bf.Flush(); err != nil {
		return err
	}

	fi, err := f.Stat()
	if err != nil {
		return err
	}

	p.storedBytes.Add(fi.Size())
	p.lru.Touch(path)

	for p.storedBytes.Load() > p.bytesLimit {
		path2, ok := p.lru.Pop()
		if !ok {
			break
		}

		if err = p.evict(path2); err != nil {
			return fmt.Errorf("error evicting %s for key %s, %w", path2, key, err)
		}
	}

	return nil
}

func (p *Provider[C, T]) Update(ctx context.Context, key string, val T) error {
	return p.Set(ctx, key, val)
}
func NewProvider[C any, T interface {
	*C
	storage.Storable
}](cfg config.FilesConfig) (*Provider[C, T], error) {
	if !isDirWritable(cfg.Directory) {
		return nil, fmt.Errorf("directory %s is not writable", cfg.Directory)
	}

	return &Provider[C, T]{
		dir:        cfg.Directory,
		bytesLimit: cfg.StorageLimit,
	}, nil
}

func isDirWritable(path string) bool {
	f, err := os.CreateTemp(path, ".write-test-*")
	if err != nil {
		return false
	}
	name := f.Name()
	if f.Close() != nil {
		return false
	}
	if os.Remove(name) != nil {
		return false
	}

	return true
}
