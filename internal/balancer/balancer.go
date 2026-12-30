package balancer

import (
	"errors"
	"net/url"
	"sync/atomic"
)

type backend struct {
	url   *url.URL
	alive atomic.Bool
}

type Balancer struct {
	backends []*backend
	counter  atomic.Uint64
}

func New(servers []*url.URL) *Balancer {
	b := &Balancer{}
	for _, u := range servers {
		be := &backend{url: u}
		be.alive.Store(true)
		b.backends = append(b.backends, be)
	}
	return b
}

// Next returns the next available backend server URL in a round-robin fashion.
func (b *Balancer) Next() (*url.URL, error) {
	n := len(b.backends)
	if n == 0 {
		return nil, errors.New("no servers available")
	}
	for i := 0; i < n; i++ {
		idx := (b.counter.Add(1) - 1) % uint64(n)
		if be := b.backends[idx]; be.alive.Load() {
			return be.url, nil
		}
	}
	return nil, errors.New("no healthy servers available")
}

// Servers returns a slice of all backend server URLs managed by the balancer.
func (b *Balancer) Servers() []*url.URL {
	out := make([]*url.URL, len(b.backends))
	for i, be := range b.backends {
		out[i] = be.url
	}
	return out
}

func (b *Balancer) SetAlive(i int, alive bool) bool {
	return b.backends[i].alive.Swap(alive) != alive
}
