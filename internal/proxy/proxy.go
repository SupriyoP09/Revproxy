package proxy

import (
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/SupriyoP09/revproxy/internal/balancer"
)

type Proxy struct {
	balancer *balancer.Balancer
	client   *http.Client
}

func New(b *balancer.Balancer) *Proxy {
	return &Proxy{
		balancer: b,
		client: &http.Client{
			// setting timeout for the client to avoid hanging requests
			Timeout: 30 * time.Second,
			// setting CheckRedirect to avoid following redirects automatically
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// ServeHTTP handles incoming HTTP requests and forwards them to the selected backend server.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// selecting the next backend server using the load balancer
	target, err := p.balancer.Next()
	if err != nil {
		http.Error(w, "Service Unavailable", http.StatusServiceUnavailable)
		return
	}

	// creating a new request to forward to the selected backend server
	u := target
	u.Path = r.URL.Path
	u.RawQuery = r.URL.RawQuery
	u.RawQuery = r.URL.RawQuery

	// creating a new request with the same method, URL, and body as the original request
	out, err := http.NewRequestWithContext(r.Context(), r.Method, u.String(), r.Body)
	if err != nil {
		http.Error(w, "Bad Gateway", http.StatusBadGateway)
		return
	}
	out.ContentLength = r.ContentLength
	out.Header = r.Header.Clone()
	removeHopByHop(out.Header)

	// adding the X-Forwarded-For header to the outgoing request
	if ip, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		if prior := out.Header.Get("X-Forwarded-For"); prior != "" {
			ip = prior + ", " + ip
		}
		out.Header.Set("X-Forwarded-For", ip)
	}

	// sending the request to the backend server and getting the response
	resp, err := p.client.Do(out)
	if err != nil {
		log.Printf("upstream %s failed: %v", target, err)
		http.Error(w, "Bad Gateway", http.StatusBadGateway) // 502
		return
	}
	defer resp.Body.Close() // always close the response body to avoid resource leaks

	// copying the response headers from the backend server to the client
	for k, vv := range resp.Header {
		for _, v := range vv {
			w.Header().Add(k, v)
		}
	}

	removeHopByHop(w.Header())

	// writing the status code and response body to the client
	w.WriteHeader(resp.StatusCode)
	if _, err := io.Copy(w, resp.Body); err != nil {
		log.Printf("Error copying response body: %v", err)
	}
}

// removeHopByHop removes hop-by-hop headers from the provided HTTP header map.
// Hop-by-hop headers are headers that are meaningful only for a single transport-level connection and should not be forwarded by proxies.
func removeHopByHop(h http.Header) {
	for _, v := range h.Values("Connection") {
		for _, name := range strings.Split(v, ",") {
			h.Del(strings.TrimSpace(name))
		}
	}

	// List of hop-by-hop headers that should be removed
	for _, name := range []string{
		"Connection",
		"Proxy-Connection",
		"Keep-Alive",
		"Proxy-Authenticate",
		"Proxy-Authorization",
		"Te",
		"Trailer",
		"Transfer-Encoding",
		"Upgrade",
	} {
		h.Del(name)
	}
}
