package balancer

import (
	"errors"
	"net/url"
	"sync/atomic"
)

type Balancer struct {
	// servers is a slice of URLs representing the backend servers that the balancer will distribute requests to.
	// It is a slice of pointers to url.URL, allowing for efficient storage and manipulation of the server URLs.
	servers []*url.URL
	counter atomic.Uint64
}

func New(servers []*url.URL) *Balancer {
	return &Balancer{
		servers: servers,
	}
}

// it return the next server in rotation
func (b *Balancer) Next() (*url.URL, error) {
	if len(b.servers) == 0 {
		return nil, errors.New("no servers available")
	}
	n := b.counter.Add(1) - 1 // it return the new value, so we subtract 1 to get the previous value
	return b.servers[n%uint64(len(b.servers))], nil // Return the next server in a round-robin fashion
}
