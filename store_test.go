package main

import (
	"errors"
	"sync"
	"testing"
)

func TestMemoryStoreSaveThenGet(t *testing.T) {
	s := NewMemoryStore()
	const code, url = "abc", "https://example.com"

	if err := s.Save(code, url); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := s.Get(code)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != url {
		t.Errorf("Get(%q) = %q, want %q", code, got, url)
	}
}

func TestMemoryStoreGetMissing(t *testing.T) {
	s := NewMemoryStore()

	got, err := s.Get("nope")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("Get on missing code: err = %v, want ErrNotFound", err)
	}
	if got != "" {
		t.Errorf("Get on missing code returned %q, want empty string", got)
	}
}

func TestMemoryStoreSaveRefusesDuplicate(t *testing.T) {
	s := NewMemoryStore()
	if err := s.Save("abc", "https://first.example"); err != nil {
		t.Fatalf("first Save: %v", err)
	}

	err := s.Save("abc", "https://second.example")
	if !errors.Is(err, ErrCodeTaken) {
		t.Fatalf("second Save: err = %v, want ErrCodeTaken", err)
	}

	// The original must survive: a refused save must not have changed anything.
	got, err := s.Get("abc")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != "https://first.example" {
		t.Errorf("after refused overwrite got %q, want the first URL", got)
	}
}

// Fails under -race if the RWMutex is missing or misused.
func TestMemoryStoreConcurrent(t *testing.T) {
	s := NewMemoryStore()
	var wg sync.WaitGroup

	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); _ = s.Save("abc", "https://example.com") }()
		go func() { defer wg.Done(); _, _ = s.Get("abc") }()
	}
	wg.Wait()
}

// MemoryStore must satisfy Store: this fails to compile if it ever stops doing so.
var _ Store = (*MemoryStore)(nil)

func TestNewCodeLengthAndUniqueness(t *testing.T) {
	seen := make(map[string]bool)
	for i := 0; i < 1000; i++ {
		code := newCode()
		if len(code) != codeLength {
			t.Fatalf("newCode() = %q, length %d, want %d", code, len(code), codeLength)
		}
		if seen[code] {
			t.Fatalf("newCode() returned duplicate %q within 1000 calls", code)
		}
		seen[code] = true
	}
}

func TestValidateURL(t *testing.T) {
	good := []string{
		"https://example.com",
		"http://example.com/a/b?c=d",
		"https://sub.example.co.th/path",
	}
	for _, raw := range good {
		if _, err := validateURL(raw); err != nil {
			t.Errorf("validateURL(%q) = %v, want nil", raw, err)
		}
	}

	bad := []string{
		"javascript:alert(1)",     // XSS via the redirect endpoint
		"data:text/html,<script>", // same
		"ftp://example.com",       // not a web URL
		"not a url",               // no scheme
		"https://",                // no host
		"",                        // empty
	}
	for _, raw := range bad {
		if _, err := validateURL(raw); err == nil {
			t.Errorf("validateURL(%q) = nil, want an error", raw)
		}
	}
}
