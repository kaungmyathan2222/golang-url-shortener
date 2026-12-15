# Build stage: the toolchain never ships. The final image below carries the
# binary and nothing else, so a compiler is not sitting in production.
FROM golang:1.25-alpine AS build

WORKDIR /src

# Copied before the source so this layer is cached until the dependencies
# themselves change — editing main.go must not re-download the module cache.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

# CGO_ENABLED=0 makes a static binary, which is what lets the runtime image be
# alpine without a matching libc. -trimpath keeps local build paths out of it.
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/shortener .

FROM alpine:3.21

# pgx speaks TLS to Postgres whenever sslmode asks for it, which needs roots.
RUN apk add --no-cache ca-certificates

# Unprivileged: a redirect service has no reason to run as root.
RUN adduser -D -u 10001 app
USER app

COPY --from=build /out/shortener /usr/local/bin/shortener

EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/shortener"]
