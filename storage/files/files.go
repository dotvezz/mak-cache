package files

import (
	"context"
	"os"
	"sync/atomic"
	"time"

	"github.com/dotvezz/mak-cache/storage"
	"github.com/prometheus/client_golang/prometheus"
)

var now = time.Now

type Provider[T storage.Storable] struct {
	dir os.File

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

func (p *Provider[T]) Get(ctx context.Context, k string) (_ T, err error) {
	if p.setSeconds != nil {
		start := now()
		defer func() {
			p.setSeconds.Observe(now().Sub(start).Seconds())
			p.sets.Inc()
		}()
	}

}

func (p *Provider[T]) Set(ctx context.Context, k string, v T) error {

}

func (p *Provider[T]) Update(ctx context.Context, k string, v T) error {
	//TODO implement me
	panic("implement me")
}
