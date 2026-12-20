# Revproxy

A reverse proxy and round-robin load balancer written in Go. Revproxy sits in front of a pool of backend servers ("origins"). It authenticates each request, applies a rate limit, picks the next origin in rotation, forwards the request, and relays the response back to the client.

It is built almost entirely on the Go standard library, with two small dependencies: `godotenv` for `.env` loading and `golang.org/x/time/rate` for the rate limiter.

## Table of contents

- [Overview](#overview)
- [Architecture](#architecture)
- [Request lifecycle](#request-lifecycle)
- [Components](#components)
- [Response codes](#response-codes)
- [Getting started](#getting-started)
- [Configuration](#configuration)
- [Testing the behavior](#testing-the-behavior)
- [Automated tests](#automated-tests)
- [Project structure](#project-structure)
- [Design decisions](#design-decisions)
- [Limitations](#limitations)

## Overview

A reverse proxy accepts requests on behalf of other servers. Clients talk only to the proxy and never need to know how many backends exist or where they run. This gives you:

- **Load distribution**: requests are spread evenly across the origins.
- **A single entry point**: authentication, rate limiting and logging happen once, in front of every backend.
- **Backend isolation**: origins can sit on a private network and only the proxy is exposed.

### Features

| Feature | Detail |
|---|---|
| Load balancing | Round-robin across any number of origins |
| Authentication | Shared secret in the `Authorization` header, compared in constant time |
| Rate limiting | Token bucket: 10 requests/second, burst of 20 |
| Logging | Method, path, status code and duration for every request |
| Header handling | Appends `X-Forwarded-For`, strips hop-by-hop headers |
| Timeouts | 30 second limit on every upstream call |
| Redirects | Passed to the client, never followed by the proxy |
| Shutdown | Graceful: in-flight requests get 10 seconds to finish |

## Architecture

```mermaid
flowchart LR
    C([Client]) --> S

    subgraph S [Revproxy process]
        direction LR
        L[Logging] --> A[Auth] --> R[Rate limit] --> P[Proxy handler]
        P --> B["Balancer<br/><sub>atomic counter</sub>"]
    end

    B --> O1([Origin :8000])
    B --> O2([Origin :8001])
    B --> O3([Origin :8002])
```

The proxy is a chain of `http.Handler` values. Each layer wraps the next one, so a request passes through them from the outside in:

1. **Logging** (outermost): times the request and records the final status.
2. **Auth**: rejects requests without the correct token.
3. **Rate limit**: rejects requests once the bucket is empty.
4. **Proxy handler** (innermost): selects an origin and forwards the request.

Order matters. Rejecting unauthenticated or excess traffic before it reaches the proxy handler means those requests never consume an origin connection, and Logging being outermost means even rejected requests are logged with their real status.

## Request lifecycle

```mermaid
sequenceDiagram
    participant C as Client
    participant P as Revproxy
    participant B as Balancer
    participant O as Origin

    C->>P: GET /hi (Authorization: token)
    Note over P: Logging starts timer
    Note over P: Auth: token matches?
    Note over P: Rate limit: token available?
    P->>B: Next()
    B-->>P: http://127.0.0.1:8001
    Note over P: Build upstream request,<br/>clean headers, add X-Forwarded-For
    P->>O: GET /hi
    O-->>P: 200 + body
    Note over P: Copy headers, status, body
    P-->>C: 200 + body
    Note over P: Logging prints method, path, status, duration
```

Step by step:

1. The client sends a request to the proxy, for example `GET /hi` with an `Authorization` header.
2. The logging layer records the start time.
3. The auth layer compares the header with `SECRET_TOKEN`. On mismatch it replies `401` and stops.
4. The rate limiter takes one token from the bucket. If none are left it replies `429` and stops.
5. The proxy asks the balancer for the next origin.
6. The proxy builds a new request: the origin's scheme and host, combined with the client's path and query string, using the same method and body.
7. It copies the client's headers, removes hop-by-hop headers, and appends the client IP to `X-Forwarded-For`.
8. It sends the request with an HTTP client that has a 30 second timeout. If the client disconnects first, the request context cancels the upstream call.
9. It copies the origin's headers, status code and body back to the client. The body is streamed, not buffered.
10. The logging layer prints one line with the method, path, status and elapsed time.

## Components

### Configuration (`internal/config`)

`Load()` reads three environment variables and returns a validated `Config`. It returns an error instead of exiting, so the caller decides how to react.

- `SECRET_TOKEN` is required. Startup fails if it is empty.
- `PORT` defaults to `8081`.
- `ORIGIN_SERVERS` is split on commas. Every entry is trimmed and parsed as a URL, and it must contain both a scheme and a host. One bad entry fails startup, so misconfiguration is caught immediately rather than at request time.

### Balancer (`internal/balancer`)

The balancer holds the list of origins and a single `atomic.Uint64` counter. `Next()` increments the counter and returns `servers[n % len(servers)]`.

```go
n := b.counter.Add(1) - 1               // Add returns the new value, so subtract 1
return b.servers[n%uint64(len(b.servers))], nil
```

Because the counter is atomic, many goroutines can call `Next()` at the same time without a mutex, and each call gets a distinct position in the rotation. The modulo wraps the sequence `0, 1, 2, 0, 1, 2, ...`. With an empty list it returns an error.

### Proxy handler (`internal/proxy`)

The handler implements `http.Handler`, so it plugs directly into `http.Server`. Key behaviors:

- **Upstream URL**: the origin's scheme and host with the client's path, raw path and query. The origin URL is copied first so concurrent requests never modify shared state.
- **Context propagation**: the upstream request uses `r.Context()`, so a disconnected client cancels the upstream call.
- **Hop-by-hop headers**: `Connection`, `Keep-Alive`, `Proxy-Authenticate`, `Proxy-Authorization`, `Te`, `Trailer`, `Transfer-Encoding`, `Upgrade` and any header named inside `Connection` describe a single network hop. They are removed from both the forwarded request and the relayed response.
- **`X-Forwarded-For`**: the client IP is appended to any existing value, so the origin can see the full chain of proxies.
- **Redirects**: the client is configured with `CheckRedirect` returning `http.ErrUseLastResponse`. A `301` or `302` from an origin reaches the end client untouched.
- **Failures**: if the origin cannot be reached or times out, the client receives `502 Bad Gateway` and the error is logged.

### Middleware (`internal/middleware`)

- **Auth** compares the `Authorization` header to the token with `subtle.ConstantTimeCompare`. This takes the same time whether zero or all characters match, which prevents timing attacks that guess the token one character at a time.
- **RateLimit** wraps a `rate.Limiter` token bucket. The bucket holds up to 20 tokens and refills at 10 per second. A request takes one token. Short bursts succeed, and sustained traffic above 10 requests per second is rejected.
- **Logging** wraps the `ResponseWriter` in a small recorder that remembers the status code, because the standard writer does not expose it. After the inner handler returns, it logs the line.

### Entrypoint and shutdown (`cmd/revproxy`)

`main` loads `.env` (optional), builds the config, assembles the handler chain, and starts the server in a goroutine. The main goroutine blocks on a context created by `signal.NotifyContext`, which is cancelled by Ctrl+C or `SIGTERM` (the signal `docker stop` sends).

On signal, `srv.Shutdown` stops accepting new connections and waits up to 10 seconds for active requests to complete before the process exits. Clients mid-request are not cut off.

### Origin test server (`cmd/origin`)

A minimal backend that answers every path with its own port number. It exists so you can see which origin served each request.

## Response codes

| Code | When | Source |
|---|---|---|
| `200` and others | The origin's own response, passed through unchanged | Origin |
| `401 Unauthorized` | `Authorization` header missing or wrong | Auth |
| `429 Too Many Requests` | Rate limit bucket is empty | Rate limit |
| `502 Bad Gateway` | Origin unreachable, timed out, or the upstream request could not be built | Proxy |
| `503 Service Unavailable` | The balancer has no origins to choose from | Proxy |

## Getting started

### Requirements

- Go 1.26 or later

### Install

```bash
git clone https://github.com/SupriyoP09/revproxy.git
cd revproxy
go mod tidy
cp .env.example .env
```

### Run

Start three origins and the proxy, each in its own terminal:

```bash
go run ./cmd/origin -port 8000
go run ./cmd/origin -port 8001
go run ./cmd/origin -port 8002
go run ./cmd/revproxy
```

The proxy listens on `http://localhost:8081`.

## Configuration

Settings come from environment variables. If a `.env` file exists in the working directory it is loaded first.

| Variable | Required | Default | Description |
|---|---|---|---|
| `SECRET_TOKEN` | Yes | none | Value the `Authorization` header must match exactly |
| `PORT` | No | `8081` | Port the proxy listens on |
| `ORIGIN_SERVERS` | No | `http://127.0.0.1:8000,http://127.0.0.1:8001,http://127.0.0.1:8002` | Comma-separated origin URLs, each with scheme and host |

Example `.env`:

```env
SECRET_TOKEN=mysecrettoken
PORT=8081
ORIGIN_SERVERS=http://127.0.0.1:8000,http://127.0.0.1:8001,http://127.0.0.1:8002
```

`.env` holds real secrets and is excluded by `.gitignore`. Commit only `.env.example`.

## Testing the behavior

On Windows PowerShell, use `curl.exe` instead of `curl`.

**Load balancing**

```bash
for i in 1 2 3 4; do curl -s -H "Authorization: mysecrettoken" localhost:8081/hi; done
```

```
hello from origin :8000, path=/hi
hello from origin :8001, path=/hi
hello from origin :8002, path=/hi
hello from origin :8000, path=/hi
```

**Authentication**: both commands return `401 Unauthorized`.

```bash
curl -i localhost:8081/
curl -i -H "Authorization: wrong" localhost:8081/
```

**Rate limiting**: send 60 requests in parallel and count the status codes. Expect a mix of `200` and `429`. The exact split depends on how fast your machine launches the requests, because the bucket refills at 10 tokens per second.

```bash
for i in $(seq 1 60); do
  curl -s -o /dev/null -w "%{http_code}\n" -H "Authorization: mysecrettoken" localhost:8081/hi &
done | sort | uniq -c
```

**Origin failure**: stop one origin with Ctrl+C and repeat the load balancing test. The request routed to the stopped origin returns `502 Bad Gateway`, and the proxy logs the failure.

## Automated tests

```bash
go test ./...          # run all tests
go test -race ./...    # also detect data races
```

The balancer tests verify that origins are returned in strict rotation (`a, b, a, b`) and that an empty origin list returns an error.

## Project structure

```
revproxy/
├── cmd/
│   ├── revproxy/main.go          # entrypoint: wiring, server, graceful shutdown
│   └── origin/main.go            # test backend, -port flag
├── internal/
│   ├── config/config.go          # environment loading and validation
│   ├── balancer/
│   │   ├── balancer.go           # round-robin selection
│   │   └── balancer_test.go      # rotation and empty-list tests
│   ├── proxy/proxy.go            # request forwarding and response relay
│   └── middleware/middleware.go  # Auth, RateLimit, Logging
├── .env.example                  # configuration template
├── .gitignore
├── go.mod
└── go.sum
```

Code under `internal/` cannot be imported by other modules. Only `cmd/` produces executables.

## Design decisions

| Decision | Reason |
|---|---|
| Atomic counter instead of a mutex | Round-robin needs one integer incremented safely. Atomics are lock-free, so requests never wait on each other to choose an origin |
| Middleware as `http.Handler` wrappers | Each concern is isolated, testable alone, and can be reordered without touching the others |
| Constant-time token comparison | Avoids leaking token information through response timing |
| Token bucket limiter | Tolerates legitimate bursts while still capping sustained load |
| Explicit client timeout | One slow origin cannot tie up connections indefinitely |
| Redirects passed through | A proxy should be transparent. Following redirects would hide them from the client |
| Streaming with `io.Copy` | Large responses do not need to fit in memory |
| Config returns errors instead of exiting | Keeps `Load()` testable and puts the exit decision in `main` |
| Graceful shutdown | Deployments and restarts do not drop active requests |

## Limitations

- **The rate limiter is global.** One bucket is shared by all clients, so a single heavy client can exhaust it for everyone. Per-client limiting would key buckets by IP.
- **No health checking.** A dead origin stays in rotation and its share of requests fails with `502`.
- **No retries.** A failed upstream call is returned to the client rather than retried on the next origin.
- **Simple authentication.** The token is a single shared secret, compared as the raw header value with no `Bearer` prefix and no per-user identity.
- **No TLS.** Client-to-proxy traffic is plain HTTP. Terminate TLS in front of Revproxy or add it to the server.
- **No WebSocket or `Upgrade` support.** The `Upgrade` header is stripped as a hop-by-hop header.