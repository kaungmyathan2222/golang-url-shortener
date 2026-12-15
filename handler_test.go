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

func TestRedirectSendsCallerToStoredURL(t *testing.T) {
	store := NewMemoryStore()
	if err := store.Save("ABCDEFGH", "https://example.com/target?a=1"); err != nil {
		t.Fatalf("Save: %v", err)
	}

	rec := httptest.NewRecorder()
	newMux(store).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ABCDEFGH", nil))

	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302; body: %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Location"); got != "https://example.com/target?a=1" {
		t.Errorf("Location = %q, want the stored URL", got)
	}
}

func TestRedirectUnknownCodeIs404(t *testing.T) {
	rec := httptest.NewRecorder()
	newMux(NewMemoryStore()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/NOPENOPE", nil))

	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

// The wildcard route lives at the root, so every literal route is one
// specificity rule away from being swallowed by it.
func TestLiteralRoutesSurviveTheWildcard(t *testing.T) {
	mux := newMux(NewMemoryStore())

	for _, path := range []string{"/hello", "/healthz"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200 (wildcard swallowed it?)", path, rec.Code)
		}
	}

	// "/" has no segment for {code} to match, so it must not reach the handler.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET / = %d, want 404", rec.Code)
	}

	// POST /shorten must still be reachable; the wildcard is GET-only.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/shorten",
		strings.NewReader(`{"url":"https://example.com"}`)))
	if rec.Code != http.StatusCreated {
		t.Errorf("POST /shorten = %d, want 201; body: %s", rec.Code, rec.Body)
	}
}

// Every route answers with the same {"error": ...} envelope, including the ones
// nothing matched. Before the catch-all this returned ServeMux's plain text.
func TestUnmatchedRoutesReturnJSON(t *testing.T) {
	mux := newMux(NewMemoryStore())

	cases := []struct {
		method, path string
	}{
		{http.MethodGet, "/"},          // no segment for {code} to match
		{http.MethodGet, "/a/b"},       // two segments
		{http.MethodPost, "/whatever"}, // the wildcard is GET-only
	}

	for _, tc := range cases {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))

		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404", tc.method, tc.path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Errorf("%s %s Content-Type = %q, want JSON", tc.method, tc.path, ct)
		}

		var body map[string]string
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Errorf("%s %s body is not JSON: %v", tc.method, tc.path, err)
			continue
		}
		if body["error"] == "" {
			t.Errorf("%s %s body = %v, want an 'error' key", tc.method, tc.path, body)
		}
	}
}
