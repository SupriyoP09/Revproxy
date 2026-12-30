package health

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SupriyoP09/revproxy/internal/balancer"
)

func TestCheckerDetectsFailureAndRecovery(t *testing.T) {
	var healthy atomic.Bool
	healthy.Store(true)

	// fake origin whose health we control from the test
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if healthy.Load() {
			w.WriteHeader(http.StatusOK)
		} else {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	lb := balancer.New([]*url.URL{u})

	// to avoid waiting for the ticker, we call checkAll directly
	c := New(lb, "/health", time.Hour)

	// initially the origin is healthy
	c.checkAll(context.Background())
	if _, err := lb.Next(); err != nil {
		t.Fatal("healthy origin should be in rotation")
	}

	// mark the origin as unhealthy and check again
	healthy.Store(false)
	c.checkAll(context.Background())
	if _, err := lb.Next(); err == nil {
		t.Fatal("unhealthy origin should be removed from rotation")
	}

	// mark the origin as healthy again and check
	healthy.Store(true)
	c.checkAll(context.Background())
	if _, err := lb.Next(); err != nil {
		t.Fatal("recovered origin should be back in rotation")
	}
}

// closed server refuses connections, which must count as down
func TestCheckerMarksUnreachableOriginDown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	u, _ := url.Parse(srv.URL)
	srv.Close() // nothing s listening on this address anymore

	lb := balancer.New([]*url.URL{u})
	c := New(lb, "/health", time.Hour)

	c.checkAll(context.Background())
	if _, err := lb.Next(); err == nil {
		t.Fatal("unreachable origin should be marked down")
	}
}
