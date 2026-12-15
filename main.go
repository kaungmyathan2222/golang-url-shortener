package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

type ShortenRequest struct {
	URL string `json:"url"`
}

type ShortenResponse struct {
	Code string `json:"code"`
	URL  string `json:"url"`
}

// ErrNotFound is returned by Store.Get when the code has never been saved.
var ErrNotFound = errors.New("code not found")

// ErrCodeTaken is returned by Store.Save when the code is already in use.
// Save never overwrites: a collision must not silently steal someone else's link.
var ErrCodeTaken = errors.New("code already in use")

type Store interface {
	Save(code, url string) error
	Get(code string) (string, error)
}

type MemoryStore struct {
	mu   sync.RWMutex
	data map[string]string
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		data: make(map[string]string),
	}
}

func (store *MemoryStore) Get(code string) (string, error) {

	store.mu.RLock()
	defer store.mu.RUnlock()

	result, ok := store.data[code]

	if !ok {
		return "", ErrNotFound
	}

	return result, nil
}

func (store *MemoryStore) Save(code, url string) error {
	store.mu.Lock()
	defer store.mu.Unlock()

	// Must be inside the lock: check-then-save from the caller is a race.
	if _, taken := store.data[code]; taken {
		return ErrCodeTaken
	}

	store.data[code] = url
	return nil
}

func getEnv(key, fallback string) string {
	if val, ok := os.LookupEnv(key); ok {
		return val
	}
	return fallback
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)

	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Error("failed to encode json response", "error", err)
	}
}

// newMux exists so tests can exercise routing, not just handlers: "GET /{code}"
// sits at the root and must not swallow the literal routes above it.
func newMux(store Store) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /hello", getHello)
	mux.HandleFunc("GET /healthz", getHealthz)
	mux.HandleFunc("POST /shorten", shortenURL(store))
	mux.HandleFunc("GET /{code}", redirect(store))
	// Least specific of all, so it only sees what no route above claimed.
	mux.HandleFunc("/", notFound)
	return mux
}

// notFound answers everything no other route matched — "/" itself, a path with
// two segments, a wrong method — in the same JSON shape as the rest of the API.
// Without it ServeMux replies with its plain-text default, so a client parsing
// our error envelope gets a surprise exactly when something has gone wrong.
func notFound(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
}

// newStore picks the backing store from the environment: Postgres when
// DATABASE_URL is set, otherwise the in-memory map. Losing every link on
// restart is a thing you opt into by leaving the variable unset.
func newStore(ctx context.Context) (Store, error) {
	dsn := getEnv("DATABASE_URL", "")
	if dsn == "" {
		slog.Warn("DATABASE_URL not set, using in-memory store; links are lost on restart")
		return NewMemoryStore(), nil
	}
	slog.Info("connecting to postgres")
	return NewPostgresStore(ctx, dsn)
}

func main() {
	HOST := getEnv("HOST", "localhost")
	PORT := fmt.Sprintf(":%s", getEnv("PORT", "8080"))

	store, err := newStore(context.Background())
	if err != nil {
		slog.Error("store unavailable", "error", err)
		os.Exit(1)
	}
	// Not every Store owns a connection — only close the ones that do.
	if closer, ok := store.(io.Closer); ok {
		defer closer.Close()
	}

	mux := newMux(store)
	slog.Info(
		"server starting",
		"url", fmt.Sprintf("http://%s%s", HOST, PORT),
		"host", HOST,
		"port", strings.TrimPrefix(PORT, ":"),
	)
	srv := &http.Server{Addr: PORT, Handler: mux}

	// Cancels ctx when Ctrl-C or SIGTERM arrives. stop() releases the handler.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// ListenAndServe blocks forever, so it can't live on the main goroutine —
	// main has to be free to wait for the signal.
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server failed", "error", err)
		}
	}()

	<-ctx.Done() // parks here until the signal arrives
	slog.Info("server shutting down")

	// Stop accepting new connections, let in-flight ones finish — but not forever.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("shutdown failed", "error", err)
	}
}

func getHello(w http.ResponseWriter, r *http.Request) {
	slog.Info("got /hello request\n")
	io.WriteString(w, "Hello, HTTP!\n")
}

type HealthzPayload struct {
	Message string `json:"message"`
}

func getHealthz(w http.ResponseWriter, r *http.Request) {
	slog.Info("getHealthz")
	writeJSON(w, 200, HealthzPayload{Message: "up"})
}

// redirect resolves a short code and sends the caller on. 302 and not 301:
// browsers cache a 301 indefinitely, so a wrong target would be permanent for
// anyone who had already followed the link once.
func redirect(store Store) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		code := r.PathValue("code")
		target, err := store.Get(code)
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{
				"error": "short code not found",
			})
			return
		}
		if err != nil {
			// A store failure is ours, not the caller's: log the detail, return none.
			slog.Error("store get failed", "error", err, "code", code)
			writeJSON(w, http.StatusInternalServerError, map[string]string{
				"error": "internal error",
			})
			return
		}
		http.Redirect(w, r, target, http.StatusFound)
	}
}

// codeLength is 8 base32 characters: 40 bits, enough that collisions are rare
// and the retry loop below effectively never runs twice.
const codeLength = 8

// newCode returns a cryptographically random short code. crypto/rand, not
// math/rand: predictable codes would let anyone enumerate every stored link.
func newCode() string {
	return rand.Text()[:codeLength]
}

// validateURL accepts only absolute http(s) URLs. Without this check a stored
// "javascript:..." URL turns the redirect endpoint into an XSS vector.
func validateURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("'url' is not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("'url' must start with http:// or https://")
	}
	if u.Host == "" {
		return "", errors.New("'url' must include a host")
	}
	return u.String(), nil
}

func shortenURL(store Store) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		defer r.Body.Close()

		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()

		var req ShortenRequest
		if err := dec.Decode(&req); err != nil {
			var maxBytesErr *http.MaxBytesError
			switch {
			case errors.Is(err, io.EOF):
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "request body must not be empty"})
			case errors.As(err, &maxBytesErr):
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body too large"})
			default:
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
			}
			return
		}

		if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "body must only contain a single JSON object"})
			return
		}

		if req.URL == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "'url' is required"})
			return
		}

		target, err := validateURL(req.URL)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}

		// Retry only on collision; any other store error is a real failure.
		var code string
		for attempt := 0; attempt < 5; attempt++ {
			code = newCode()
			err = store.Save(code, target)
			if !errors.Is(err, ErrCodeTaken) {
				break
			}
			slog.Warn("short code collision, retrying", "code", code, "attempt", attempt+1)
		}
		if err != nil {
			slog.Error("store save failed", "error", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
			return
		}

		writeJSON(w, http.StatusCreated, ShortenResponse{Code: code, URL: target})
	}
}
