package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// alwaysTakenStore reports every code as already in use. Only possible because
// the handlers accept the Store interface rather than *MemoryStore.
type alwaysTakenStore struct{ saves int }

func (s *alwaysTakenStore) Save(code, url string) error { s.saves++; return ErrCodeTaken }
func (s *alwaysTakenStore) Get(code string) (string, error) {
	return "", ErrNotFound
}

func TestShortenGivesUpAfterRepeatedCollisions(t *testing.T) {
	store := &alwaysTakenStore{}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/shorten",
		strings.NewReader(`{"url":"https://example.com"}`))

	shortenURL(store)(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
	if store.saves != 5 {
		t.Errorf("Save called %d times, want 5 attempts then give up", store.saves)
	}
}

func TestShortenHappyPath(t *testing.T) {
	store := NewMemoryStore()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/shorten",
		strings.NewReader(`{"url":"https://example.com/path"}`))

	shortenURL(store)(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body: %s", rec.Code, rec.Body)
	}

	var got ShortenResponse
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(got.Code) != codeLength {
		t.Errorf("code = %q, want %d characters", got.Code, codeLength)
	}
	if got.URL != "https://example.com/path" {
		t.Errorf("url = %q, want the submitted URL", got.URL)
	}

	// The code the caller was given must actually resolve.
	stored, err := store.Get(got.Code)
	if err != nil {
		t.Fatalf("Get(%q): %v", got.Code, err)
	}
	if stored != got.URL {
		t.Errorf("stored %q, want %q", stored, got.URL)
	}
}
