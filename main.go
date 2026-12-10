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
	"syscall"
	"time"
)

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

	mux.HandleFunc("GET /hello", getHello)
	mux.HandleFunc("GET /healthz", getHealthz)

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
