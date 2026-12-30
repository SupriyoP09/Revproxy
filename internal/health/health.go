package health

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/SupriyoP09/revproxy/internal/balancer"
)

type Checker struct {
	balancer *balancer.Balancer
	client   *http.Client
	path     string
	interval time.Duration
}

func New(b *balancer.Balancer, path string, interval time.Duration) *Checker {
	return &Checker{
		balancer: b,
		path:     path,
		interval: interval,
		client: &http.Client{
			Timeout: 2 * time.Second,
		},
	}
}

// its a blocking function, it will run until the context is canceled
func (c *Checker) Start(ctx context.Context) {
	c.checkAll(ctx)

	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.checkAll(ctx)
		}
	}
}

// checkAll checks the health of all servers in the balancer concurrently
func (c *Checker) checkAll(ctx context.Context) {
	var wg sync.WaitGroup
	for i, u := range c.balancer.Servers() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			alive := c.probe(ctx, u)

			if c.balancer.SetAlive(i, alive) {
				if alive {
					log.Printf("Server %s is alive", u)
				} else {
					log.Printf("Server %s is dead", u)
				}
			}
		}()
	}
	wg.Wait()
}

// its a blocking function, it will return true if the server is alive, false otherwise
func (c *Checker) probe(ctx context.Context, u *url.URL) bool {
	target := *u // copy, never modify the original url
	target.Path = c.path

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return false
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return false
	}

	defer resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}
