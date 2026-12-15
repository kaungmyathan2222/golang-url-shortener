# golang-real-project

A URL shortener in Go, built on the standard library — no web framework, no ORM.
The one third-party package is the PostgreSQL driver (`jackc/pgx`), because Go
ships `database/sql` but no drivers.

## Run it

```sh
docker compose up --build      # app on :8080, Postgres on :55432
```

Or against your own database:

```sh
DATABASE_URL='postgres://user:pass@localhost:5432/shortener?sslmode=disable' go run .
go run .                       # no DATABASE_URL: in-memory, links die on restart
HOST=0.0.0.0 PORT=3000 go run .
```

`HOST` and `PORT` fall back to `localhost` / `8080`. `DATABASE_URL` is the
switch between the two stores: set, the service persists; unset, it warns and
keeps links in a map. The table is created at boot if it is missing.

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

### Anything else

`404 {"error":"not found"}`. A catch-all route exists only so that unmatched
paths, extra segments and wrong methods answer in the same JSON envelope as
every other route instead of `ServeMux`'s plain-text default.

## Tests

```sh
go test -race ./...            # Postgres tests skip themselves
```

The `-race` flag is the point, not decoration: `TestMemoryStoreConcurrent` runs
50 readers against 50 writers and fails loudly if the store's `RWMutex` is
removed.

Handler tests use a fake store (`alwaysTakenStore`) to drive paths a real store
can't reach on demand — e.g. proving `POST /shorten` gives up after exactly 5
code collisions and returns `500` rather than spinning.

The Postgres tests need a database and skip without one:

```sh
docker compose up -d db
TEST_DATABASE_URL='postgres://shortener:shortener@127.0.0.1:55432/shortener?sslmode=disable' \
  go test -race ./...
```

`TEST_DATABASE_URL` is deliberately not `DATABASE_URL`: `go test` must never be
able to write to the database the app is running against. The tests delete the
rows they create by code rather than truncating, so a shared database survives.

## Design

| Piece | Why |
|---|---|
| `Store` interface | Handlers take `Store`, never a concrete type. Adding Postgres changed no handler and no existing test — which is the claim this interface was built to make good on. |
| `MemoryStore` | `map` + `sync.RWMutex`. Reads are concurrent, writes serialise. Still the default, and still what the handler tests run against. |
| `PostgresStore` | The no-overwrite rule moves from a mutex to a `PRIMARY KEY`. A mutex only orders goroutines inside one process; the key holds when two servers race, which is the actual reason to leave the map. `TestPostgresStoreConcurrentSaveLetsExactlyOneWin` races 50 writers at one code and insists exactly one is told it won. |
| `ErrNotFound`, `ErrCodeTaken` | Sentinel errors, compared with `errors.Is`. Each store translates its own failure — a missing map key, `sql.ErrNoRows`, SQLSTATE `23505` — into the same two values, so the handler never learns which store it has. |
| Plain `INSERT`, not `ON CONFLICT DO NOTHING` | The collision has to reach the handler as `ErrCodeTaken` so its retry loop picks a new code. Swallowing it would hand the caller a code pointing at someone else's URL. |
| `crypto/rand`, not `math/rand` | Predictable codes would let anyone enumerate every stored link. |
| `PingContext` at startup | `sql.Open` is lazy and never contacts the server. Without the ping, a wrong DSN is a healthy-looking boot and a 500 for the first user. |
| Graceful shutdown | `signal.NotifyContext` + `srv.Shutdown` with a 10s budget, so in-flight requests finish. |
| Multi-stage Docker build | The toolchain stays in the build stage; the runtime image is alpine plus a static binary, running as a non-root user. |
| Compose `service_healthy` | Postgres restarts once during first-time init. Waiting for `started` would point the app at the short-lived instance and kill it at boot. |
| Postgres published on 55432 | A natively installed Postgres usually owns 5432. The collision surfaces as an auth failure against the wrong server, which is a confusing way to lose an hour. |

## Known limits

- **Open redirect.** Any submitted URL becomes a link on this host, which makes
  it a laundering tool for phishing. Must be addressed before this is ever
  deployed publicly.
- **No rate limiting, no auth, no expiry.**
- **`Store` has no `context`.** Each Postgres query gets a 5-second timeout of
  its own, but a client that hangs up cannot cancel the work it started.
- **The schema is one `CREATE TABLE IF NOT EXISTS` at boot**, which cannot
  express a second change. Numbered migration files the first time the schema
  has to change under a running deployment.
- **Compose credentials are in the file** and are for local development only.
