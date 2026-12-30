# Revproxy

A reverse proxy and round-robin load balancer written in Go. Revproxy sits in front of a pool of backend servers ("origins"). It authenticates each request, applies a rate limit, picks the next **healthy** origin in rotation, forwards the request, and relays the response back to the client. A background health checker removes failing origins from rotation and restores them when they recover.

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
- **Resilience**: a crashed origin is detected and skipped automatically, so clients keep getting responses from the healthy ones.
- **A single entry point**: authentication, rate limiting and logging happen once, in front of every backend.
- **Backend isolation**: origins can sit on a private network and only the proxy is exposed.

### Features

| Feature | Detail |
|---|---|
| Load balancing | Round-robin across any number of origins |
| Health checks | Probes every origin on an interval, skips unhealthy ones, restores them on recovery |
| Authentication | Shared secret in the `Authorization` header, compared in constant time |
| Rate limiting | Token bucket: 10 requests/second, burst of 20 |
| Logging | Method, path, status code and duration for every request |
| Header handling | Appends `X-Forwarded-For`, strips hop-by-hop headers |
| Timeouts | 30 second limit on every upstream call, 2 second limit on every health probe |
| Redirects | Passed to the client, never followed by the proxy |
| Shutdown | Graceful: in-flight requests get 10 seconds to finish, the health checker stops with the server |

## Architecture

```mermaid
flowchart LR
    C([Client]) --> S

    subgraph S [Revproxy process]
        direction LR
        L[Logging] --> A[Auth] --> R[Rate limit] --> P[Proxy handler]
        P --> B["Balancer<br/><sub>skips unhealthy origins</sub>"]
        H["Health checker<br/><sub>background goroutine</sub>"] -. updates alive state .-> B
    end

    B --> O1([Origin :8000])
    B --> O2([Origin :8001])
    B --> O3([Origin :8002])
    H -. "GET /health" .-> O1
    H -. "GET /health" .-> O2
    H -. "GET /health" .-> O3
```

The proxy is a chain of `http.Handler` values. Each layer wraps the next one, so a request passes through them from the outside in:

1. **Logging** (outermost): times the request and records the final status.
2. **Auth**: rejects requests without the correct token.
3. **Rate limit**: rejects requests once the bucket is empty.
4. **Proxy handler** (innermost): selects a healthy origin and forwards the request.

Order matters. Rejecting unauthenticated or excess traffic before it reaches the proxy handler means those requests never consume an origin connection, and Logging being outermost means even rejected requests are logged with their real status.

The **health checker** runs beside this chain, not inside it. It talks to the origins directly (bypassing auth and rate limiting) and shares one balancer with the proxy handler: the checker writes each origin's alive flag and the proxy handler reads it.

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
    B-->>P: http://127.0.0.1:8001 (alive)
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
5. The proxy asks the balancer for the next origin. The balancer skips any origin currently marked unhealthy. If every origin is unhealthy, the proxy replies `503` and stops.
6. The proxy builds a new request: the origin's scheme and host, combined with the client's path and query string, using the same method and body.
7. It copies the client's headers, removes hop-by-hop headers, and appends the client IP to `X-Forwarded-For`.
8. It sends the request with an HTTP client that has a 30 second timeout. If the client disconnects first, the request context cancels the upstream call.
9. It copies the origin's headers, status code and body back to the client. The body is streamed, not buffered.
10. The logging layer prints one line with the method, path, status and elapsed time.

## Components

### Configuration (`internal/config`)

`Load()` reads the environment variables and returns a validated `Config`. It returns an error instead of exiting, so the caller decides how to react.

- `SECRET_TOKEN` is required. Startup fails if it is empty.
- `PORT` defaults to `8081`.
- `ORIGIN_SERVERS` is split on commas. Every entry is trimmed and parsed as a URL, and it must contain both a scheme and a host. One bad entry fails startup, so misconfiguration is caught immediately rather than at request time.
- `HEALTH_CHECK_PATH` defaults to `/health`.
- `HEALTH_CHECK_INTERVAL` defaults to `5s`. It is parsed as a Go duration (`500ms`, `2s`, `1m`). Invalid values and values of zero or less are rejected at startup, because a ticker cannot run with a non-positive interval.

### Balancer (`internal/balancer`)

The balancer holds the list of origins, each paired with an atomic `alive` flag, and a single `atomic.Uint64` counter. `Next()` advances the counter and returns the next origin **that is alive**.

```go
for i := 0; i < n; i++ {
    idx := (b.counter.Add(1) - 1) % uint64(n)  // Add returns the new value, so subtract 1
    if be := b.backends[idx]; be.alive.Load() {
        return be.url, nil
    }
}
return nil, errors.New("no healthy servers available")
```

- The loop runs at most once around the list, so it can never spin forever when every origin is down. In that case it returns an error, which the proxy turns into a `503`.
- Because the counter and the flags are atomic, many goroutines can call `Next()` while the health checker updates flags, without a mutex.
- All origins start as alive. The health checker corrects that on its first probe.
- `Servers()` returns the origin URLs in order, and `SetAlive(i, alive)` updates one flag and reports whether the state **changed**.

### Health checker (`internal/health`)

A background goroutine probes every origin on a fixed interval with `GET <origin><HEALTH_CHECK_PATH>`. An origin is **healthy** only if it answers with a `2xx` status within 2 seconds. A refused connection, a timeout or any other status marks it **unhealthy**.

- The first probe runs immediately at startup, then once per interval.
- All origins are probed **in parallel**, so one slow origin cannot delay the checks of the others.
- The probe copies the origin URL before setting the path, so shared URLs are never modified.
- A line is logged only when an origin **changes** state, which keeps the logs readable:
  ```
  Server http://127.0.0.1:8001 is dead
  Server http://127.0.0.1:8001 is alive
  ```
- The goroutine stops when the shutdown signal arrives, so it never outlives the server.
- A recovered origin rejoins the rotation on the next successful probe, with no restart needed.

### Proxy handler (`internal/proxy`)

The handler implements `http.Handler`, so it plugs directly into `http.Server`. Key behaviors:

- **Upstream URL**: the origin's scheme and host with the client's path, raw path and query. The origin URL is copied first so concurrent requests never modify shared state.
- **Context propagation**: the upstream request uses `r.Context()`, so a disconnected client cancels the upstream call.
- **Hop-by-hop headers**: `Connection`, `Keep-Alive`, `Proxy-Authenticate`, `Proxy-Authorization`, `Te`, `Trailer`, `Transfer-Encoding`, `Upgrade` and any header named inside `Connection` describe a single network hop. They are removed from both the forwarded request and the relayed response.
- **`X-Forwarded-For`**: the client IP is appended to any existing value, so the origin can see the full chain of proxies.
- **Redirects**: the client is configured with `CheckRedirect` returning `http.ErrUseLastResponse`. A `301` or `302` from an origin reaches the end client untouched.
- **Failures**: if the chosen origin cannot be reached or times out, the client receives `502 Bad Gateway` and the error is logged. If no healthy origin exists, the client receives `503 Service Unavailable`.

### Middleware (`internal/middleware`)

- **Auth** compares the `Authorization` header to the token with `subtle.ConstantTimeCompare`. This takes the same time whether zero or all characters match, which prevents timing attacks that guess the token one character at a time.
- **RateLimit** wraps a `rate.Limiter` token bucket. The bucket holds up to 20 tokens and refills at 10 per second. A request takes one token. Short bursts succeed, and sustained traffic above 10 requests per second is rejected.
- **Logging** wraps the `ResponseWriter` in a small recorder that remembers the status code, because the standard writer does not expose it. After the inner handler returns, it logs the line.

### Entrypoint and shutdown (`cmd/revproxy`)

`main` loads `.env` (optional), builds the config, and creates a context with `signal.NotifyContext`, which is cancelled by Ctrl+C or `SIGTERM` (the signal `docker stop` sends). It then creates **one** balancer, starts the health checker in a goroutine with that context, wraps the proxy handler in the middleware chain, and starts the server in another goroutine.

On signal, the context is cancelled, which stops the health checker. `srv.Shutdown` then stops accepting new connections and waits up to 10 seconds for active requests to complete before the process exits. Clients mid-request are not cut off.

### Origin test server (`cmd/origin`)

A minimal backend with two endpoints. `/` answers with its own port number, so you can see which origin served each request. `/health` returns `200 ok` and is what the health checker calls.

## Response codes

| Code | When | Source |
|---|---|---|
| `200` and others | The origin's own response, passed through unchanged | Origin |
| `401 Unauthorized` | `Authorization` header missing or wrong | Auth |
| `429 Too Many Requests` | Rate limit bucket is empty | Rate limit |
| `502 Bad Gateway` | The chosen origin was unreachable or timed out, or the upstream request could not be built | Proxy |
| `503 Service Unavailable` | Every origin is currently marked unhealthy | Proxy |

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
| `HEALTH_CHECK_PATH` | No | `/health` | Path the health checker requests on each origin |
| `HEALTH_CHECK_INTERVAL` | No | `5s` | Time between probes. Accepts Go durations such as `500ms`, `2s`, `1m` |

Example `.env`:

```env
SECRET_TOKEN=mysecrettoken
PORT=8081
ORIGIN_SERVERS=http://127.0.0.1:8000,http://127.0.0.1:8001,http://127.0.0.1:8002
HEALTH_CHECK_PATH=/health
HEALTH_CHECK_INTERVAL=5s
```

`.env` holds real secrets and is excluded by `.gitignore`. Commit only `.env.example`.

Your own origins must answer `2xx` on the health path, or the checker will mark them unhealthy and the proxy will return `503`. Set `HEALTH_CHECK_PATH` to an endpoint your backends actually serve.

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

**Origin failure and recovery**: set `HEALTH_CHECK_INTERVAL=2s` to see results faster, then:

1. Stop one origin with Ctrl+C. Within one interval the proxy logs `Server http://127.0.0.1:8001 is dead`.
2. Repeat the load balancing test. Requests now rotate only through the remaining origins, with no `502`.
3. Restart the origin. The proxy logs `Server http://127.0.0.1:8001 is alive` and the origin rejoins the rotation.

**All origins down**: stop every origin and wait one interval. Every request now returns `503 Service Unavailable`. Restart the origins and the proxy recovers on its own.

```bash
curl -i -H "Authorization: mysecrettoken" localhost:8081/hi
```

## Automated tests

```bash
go test ./...          # run all tests
go test -race ./...    # also detect data races
```

| Package | Test | What it verifies |
|---|---|---|
| `balancer` | `TestRoundRobin` | Origins are returned in strict rotation (`a, b, a, b`) |
| `balancer` | `TestEmpty` | An empty origin list returns an error |
| `balancer` | `TestSkipsDeadServer` | An origin marked dead is never returned while others are alive |
| `balancer` | `TestAllDead` | When every origin is dead, `Next()` returns an error |
| `balancer` | `TestRecovery` | An origin marked alive again rejoins the rotation |
| `health` | `TestCheckerDetectsFailureAndRecovery` | A fake origin that starts failing is removed, and restored once it recovers |
| `health` | `TestCheckerMarksUnreachableOriginDown` | An origin that refuses connections is marked dead |

## Project structure

```
revproxy/
├── cmd/
│   ├── revproxy/main.go          # entrypoint: wiring, server, graceful shutdown
│   └── origin/main.go            # test backend: / and /health, -port flag
├── internal/
│   ├── config/config.go          # environment loading and validation
│   ├── balancer/
│   │   ├── balancer.go           # round-robin selection, per-origin alive flag
│   │   └── balancer_test.go      # rotation, dead-server and recovery tests
│   ├── health/
│   │   ├── health.go             # periodic probes, updates balancer state
│   │   └── health_test.go        # failure, recovery and unreachable tests
│   ├── proxy/proxy.go            # request forwarding and response relay
│   └── middleware/middleware.go  # Auth, RateLimit, Logging
├── .env.example                  # configuration template
├── .gitignore
├── LICENSE
├── go.mod
└── go.sum
```

Code under `internal/` cannot be imported by other modules. Only `cmd/` produces executables.

## Design decisions

| Decision | Reason |
|---|---|
| Atomic counter and atomic alive flags instead of a mutex | Request handlers and the health checker touch the same balancer concurrently. Atomics are lock-free, so requests never wait on each other or on the checker |
| One balancer shared by the proxy and the checker | The checker writes health state and the proxy reads it. Two separate balancers would never see each other's updates |
| Bounded retry loop in `Next()` | Skipping dead origins can never loop forever, and total failure becomes a clear error instead of a hang |
| Active probes in parallel with a 2s timeout | A hanging origin is detected quickly, and one slow origin cannot delay checking the rest |
| Log only on state change | A probe every few seconds would flood the logs. Transitions are the useful signal |
| Health checker bound to the shutdown context | The background goroutine stops with the server instead of leaking |
| Probe interval validated at startup | A zero or negative interval would panic the ticker. Failing fast gives a clear error |
| Middleware as `http.Handler` wrappers | Each concern is isolated, testable alone, and can be reordered without touching the others |
| Constant-time token comparison | Avoids leaking token information through response timing |
| Token bucket limiter | Tolerates legitimate bursts while still capping sustained load |
| Explicit client timeout | One slow origin cannot tie up connections indefinitely |
| Redirects passed through | A proxy should be transparent. Following redirects would hide them from the client |
| Streaming with `io.Copy` | Large responses do not need to fit in memory |
| Config returns errors instead of exiting | Keeps `Load()` testable and puts the exit decision in `main` |
| Graceful shutdown | Deployments and restarts do not drop active requests |

## Limitations

- **Failures are detected on a schedule.** A crash is noticed on the next probe, so requests in that window (up to one interval plus the probe timeout) can still return `502`. Recovery is detected the same way.
- **No retries.** A failed upstream call is returned to the client rather than retried on the next healthy origin.
- **Health is judged only by probes.** A failed proxied request does not mark an origin unhealthy immediately.
- **Origins must expose a health endpoint.** The checker needs a `2xx` answer on `HEALTH_CHECK_PATH`. The path is the same for every origin, and the checker sends no authentication.
- **The rate limiter is global.** One bucket is shared by all clients, so a single heavy client can exhaust it for everyone. Per-client limiting would key buckets by IP.
- **Simple authentication.** The token is a single shared secret, compared as the raw header value with no `Bearer` prefix and no per-user identity.
- **No TLS.** Client-to-proxy traffic is plain HTTP. Terminate TLS in front of Revproxy or add it to the server.
- **No WebSocket or `Upgrade` support.** The `Upgrade` header is stripped as a hop-by-hop header.