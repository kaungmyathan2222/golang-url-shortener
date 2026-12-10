package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

type PostURLRequest struct {
	URL  string `json:"url"`
	Code string `json:"code"`
}

type GetURLResponse struct {
	URL  string `json:"url"`
	Code string `json:"code"`
}

// ErrNotFound is returned by Store.Get when the code has never been saved.
var ErrNotFound = errors.New("code not found")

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
func main() {
	mux := http.NewServeMux()
	HOST := getEnv("HOST", "localhost")
	PORT := fmt.Sprintf(":%s", getEnv("PORT", "8080"))
	store := NewMemoryStore()
	mux.HandleFunc("GET /hello", getHello)
	mux.HandleFunc("GET /healthz", getHealthz)
	mux.HandleFunc("GET /url", getURL(store))
	mux.HandleFunc("POST /url", saveURL(store))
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

func getURL(store Store) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		code := r.URL.Query().Get("code")
		if code == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": "missing 'code' query parameter",
			})
			return
		}
		url, err := store.Get(code)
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
		writeJSON(w, http.StatusOK, GetURLResponse{
			URL:  url,
			Code: code,
		})
	}
}

func saveURL(store Store) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		defer r.Body.Close()

		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()

		var req PostURLRequest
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

		if err := dec.Decode(&struct{}{}); err != io.EOF {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "body must only contain a single JSON object"})
			return
		}
		if req.URL == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "'url' is required"})
			return
		}

		if req.Code == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "'code' is required"})
			return
		}

		if err := store.Save(req.Code, req.URL); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "something went wrong while saving"})
			return
		}

		writeJSON(w, http.StatusCreated, map[string]string{
			"url": req.URL,
		})
	}
}
