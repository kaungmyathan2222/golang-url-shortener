# golang-real-project

A URL shortener in Go, built with the standard library only — no web framework,
no ORM, no third-party dependencies.

## Run it

```sh
go run .                      # listens on localhost:8080
HOST=0.0.0.0 PORT=3000 go run .
```

Both variables are optional and fall back to `localhost` / `8080`.

## API

### `POST /shorten`

```sh
curl -X POST localhost:8080/shorten -d '{"url":"https://go.dev/doc/"}'
```

```json
{ "code": "FFUPG6LS", "url": "https://go.dev/doc/" }
```

`201 Created`. Only absolute `http`/`https` URLs are accepted; anything else
(`javascript:`, `data:`, a bare hostname) is a `400` with the reason in
`{"error": "..."}`. Unknown JSON fields, an empty body and bodies over 1 MiB are
also rejected. Each call returns a **new** code, even for a URL already stored.

### `GET /{code}`

```sh
curl -i localhost:8080/FFUPG6LS
# HTTP/1.1 302 Found
# Location: https://go.dev/doc/
```

`302`, not `301`: browsers cache a permanent redirect indefinitely, which would
make a wrong target unfixable for anyone who had followed the link once. An
unknown code is a `404`.

This route is a wildcard at the root, so it matches `/anything`. The literal
routes below still win — Go's `ServeMux` resolves by specificity, not
registration order — and `TestLiteralRoutesSurviveTheWildcard` guards that.

### `GET /healthz`

`200 {"message":"up"}`.

### `GET /hello`

`200 Hello, HTTP!` — the first thing this project ever did. Kept as a smoke test.

## Tests

```sh
go test -race ./...
```

The `-race` flag is the point, not decoration: `TestMemoryStoreConcurrent` runs
50 readers against 50 writers and fails loudly if the store's `RWMutex` is
removed.

Handler tests use a fake store (`alwaysTakenStore`) to drive paths a real store
can't reach on demand — e.g. proving `POST /shorten` gives up after exactly 5
code collisions and returns `500` rather than spinning.

## Design

| Piece | Why |
|---|---|
| `Store` interface | Handlers take `Store`, never `*MemoryStore`. Swapping in Postgres must not change a single test. |
| `MemoryStore` | `map` + `sync.RWMutex`. Reads are concurrent, writes serialise. |
| `ErrNotFound`, `ErrCodeTaken` | Sentinel errors, compared with `errors.Is`. The store says *what* happened; the handler decides the status code. |
| `Save` refuses to overwrite | A code collision must not silently steal someone else's link. The check lives inside the lock — check-then-save from the caller is a race. |
| `crypto/rand`, not `math/rand` | Predictable codes would let anyone enumerate every stored link. |
| Graceful shutdown | `signal.NotifyContext` + `srv.Shutdown` with a 10s budget, so in-flight requests finish. |

## Known limits

- **Open redirect.** Any submitted URL becomes a link on this host, which makes
  it a laundering tool for phishing. Must be addressed before this is ever
  deployed publicly.
- **Nothing is persisted.** A restart loses every link.
- **No rate limiting, no auth, no expiry.**
- `GET /` returns Go's plain-text `404 page not found` instead of the JSON error
  shape every other route uses.
