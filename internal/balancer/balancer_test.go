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
