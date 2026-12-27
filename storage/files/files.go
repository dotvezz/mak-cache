package files

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"time"

	"github.com/dotvezz/mak-cache/cache"
	"github.com/dotvezz/mak-cache/config"
	"github.com/dotvezz/mak-cache/storage"
	"github.com/dotvezz/mak-cache/storage/files/internal/locks"

	"github.com/prometheus/client_golang/prometheus"
)

var now = time.Now
var locker = locks.NewLocker()

type Provider[C any, T interface {
	*C
	storage.Storable
}] struct {
	dir        string
	bytesLimit uint64

	// TODO: Block-aware storage consumption counting?
	storedBytes atomic.Uint64

	hits        prometheus.Counter
	gets        prometheus.Counter
	readSeconds prometheus.Histogram
	items       prometheus.GaugeFunc
	bytes       prometheus.GaugeFunc

	sets       prometheus.Counter
	setSeconds prometheus.Histogram
}

func (p *Provider[C, T]) Get(_ context.Context, key string) (v T, err error) {
	if p.gets != nil {
		p.gets.Inc()
	}

	path := p.dir + "/" + key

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

	path := p.dir + "/" + key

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
