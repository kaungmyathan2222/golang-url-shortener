package main

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
)

// PostgresStore must satisfy Store: this fails to compile if it ever stops doing so.
var _ Store = (*PostgresStore)(nil)

// newTestPostgresStore skips the test unless TEST_DATABASE_URL points at a
// throwaway database. Deliberately a separate variable from DATABASE_URL: `go
// test` must never be able to write to the database the app is running against.
//
// Rows are removed by code in Cleanup rather than by truncating the table, so
// pointing this at a database that holds anything else is survivable.
func newTestPostgresStore(t *testing.T) *PostgresStore {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping Postgres tests (docker compose up -d db)")
	}

	store, err := NewPostgresStore(context.Background(), dsn)
	if err != nil {
		t.Fatalf("NewPostgresStore: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

// saveForTest saves a freshly generated code and removes it when the test ends.
func saveForTest(t *testing.T, store *PostgresStore, url string) string {
	t.Helper()

	code := newCode()
	t.Cleanup(func() {
		if _, err := store.db.Exec(`DELETE FROM links WHERE code = $1`, code); err != nil {
			t.Errorf("cleanup delete %q: %v", code, err)
		}
	})
	if err := store.Save(code, url); err != nil {
		t.Fatalf("Save: %v", err)
	}
	return code
}

func TestPostgresStoreSaveThenGet(t *testing.T) {
	store := newTestPostgresStore(t)
	const url = "https://example.com/postgres"

	code := saveForTest(t, store, url)

	got, err := store.Get(code)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != url {
		t.Errorf("Get(%q) = %q, want %q", code, got, url)
	}
}

func TestPostgresStoreGetMissing(t *testing.T) {
	store := newTestPostgresStore(t)

	got, err := store.Get(newCode())
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("Get on missing code: err = %v, want ErrNotFound", err)
	}
	if got != "" {
		t.Errorf("Get on missing code returned %q, want empty string", got)
	}
}

func TestPostgresStoreSaveRefusesDuplicate(t *testing.T) {
	store := newTestPostgresStore(t)
	code := saveForTest(t, store, "https://first.example")

	err := store.Save(code, "https://second.example")
	if !errors.Is(err, ErrCodeTaken) {
		t.Fatalf("second Save: err = %v, want ErrCodeTaken", err)
	}

	// The unique violation must not have changed the stored row.
	got, err := store.Get(code)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != "https://first.example" {
		t.Errorf("after refused overwrite got %q, want the first URL", got)
	}
}

// The point of moving to Postgres: the primary key, not a mutex, decides the
// winner. A mutex only orders goroutines inside one process — this has to hold
// when two servers race, so the test races 50 writers at a single code and
// insists that exactly one of them is told it succeeded.
func TestPostgresStoreConcurrentSaveLetsExactlyOneWin(t *testing.T) {
	store := newTestPostgresStore(t)

	code := newCode()
	t.Cleanup(func() {
		if _, err := store.db.Exec(`DELETE FROM links WHERE code = $1`, code); err != nil {
			t.Errorf("cleanup delete %q: %v", code, err)
		}
	})

	const writers = 50
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		wins    int
		refused int
	)

	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := store.Save(code, "https://example.com/contested")

			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				wins++
			case errors.Is(err, ErrCodeTaken):
				refused++
			default:
				t.Errorf("Save: unexpected error %v", err)
			}
		}()
	}
	wg.Wait()

	if wins != 1 {
		t.Errorf("%d writers succeeded, want exactly 1", wins)
	}
	if refused != writers-1 {
		t.Errorf("%d writers got ErrCodeTaken, want %d", refused, writers-1)
	}
}
