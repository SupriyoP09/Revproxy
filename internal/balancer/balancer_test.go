package balancer

import (
	"net/url"
	"testing"
)

func TestRoundRobin(t *testing.T) {
	a, _ := url.Parse("http://a")
	b, _ := url.Parse("http://b")
	balancer := New([]*url.URL{a, b})

	// order : a,b,a,b
	want := []*url.URL{a, b, a, b}
	for i, w := range want {
		got, err := balancer.Next()
		if err != nil || got != w {
			t.Fatalf("call %d: got %v, want %v", i, got, w)
		}
	}
}
func TestEmpty(t *testing.T) {
	if _, err := New(nil).Next(); err == nil {
		t.Fatal("expected error with no servers")
	}
}

// test that dead servers are skipped
func TestSkipsDeadServer(t *testing.T) {
	a, _ := url.Parse("http://a")
	b, _ := url.Parse("http://b")
	c, _ := url.Parse("http://c")
	lb := New([]*url.URL{a, b, c})
	lb.SetAlive(1, false) // index 1=b is dead

	for i := 0; i < 6; i++ {
		got, err := lb.Next()
		if err != nil || got == b {
			t.Fatalf("call %d: got %v, dead server must be skipped", i, got)
		}
	}
}

// test that all dead servers returns error
func TestAllDead(t *testing.T) {
	a, _ := url.Parse("http://a")
	lb := New([]*url.URL{a})
	lb.SetAlive(0, false) // index 0=a is dead

	if _, err := lb.Next(); err == nil {
		t.Fatal("expected error with all servers dead")
	}
}

func TestRecovery(t *testing.T) {
	a, _ := url.Parse("http://a")
	lb := New([]*url.URL{a})
	lb.SetAlive(0, false)
	lb.SetAlive(0, true)

	if got, err := lb.Next(); err != nil || got != a {
		t.Fatal("recovered server should be used again")
	}
}
