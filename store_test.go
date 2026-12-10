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

func TestMemoryStoreOverwrite(t *testing.T) {
	s := NewMemoryStore()
	if err := s.Save("abc", "https://first.example"); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := s.Save("abc", "https://second.example"); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := s.Get("abc")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != "https://second.example" {
		t.Errorf("after overwrite got %q, want the second URL", got)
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
