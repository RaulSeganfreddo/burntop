package store

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/money"
	"github.com/RaulSeganfreddo/burntop/internal/provider"
)

func open(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func newStore(t *testing.T) *Store {
	t.Helper()
	return open(t, filepath.Join(t.TempDir(), "usage.db"))
}

func mode(t *testing.T, path string) fs.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestDefaultPath(t *testing.T) {
	t.Setenv("HOME", "/home/nobody")
	for _, tc := range []struct{ xdg, want string }{
		{"/data", "/data/burntop/usage.db"},
		{"", "/home/nobody/.local/share/burntop/usage.db"},
		{"relative", ""},
	} {
		t.Setenv("XDG_DATA_HOME", tc.xdg)
		got, err := DefaultPath()
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("XDG_DATA_HOME=%q: got %q, %v", tc.xdg, got, err)
		}
	}
}

func TestPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "burntop")
	path := filepath.Join(dir, "usage.db")
	s := open(t, path)
	save(t, s, balance(t0, 5*money.Unit))

	if got := mode(t, dir); got != 0o700 {
		t.Errorf("directory: %o", got)
	}
	files := []string{path, path + "-wal", path + "-shm"}
	for _, name := range files {
		if got := mode(t, name); got != 0o600 {
			t.Errorf("%s: %o", filepath.Base(name), got)
		}
	}

	// Wider permissions are tightened, also on the files left beside it.
	for _, name := range files {
		if err := os.Chmod(name, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	open(t, path)
	for _, name := range files {
		if got := mode(t, name); got != 0o600 {
			t.Errorf("%s after reopening: %o", filepath.Base(name), got)
		}
	}
}

func TestSpecialPath(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "a ?b=1&c #d %41 %")
	path := filepath.Join(dir, "us?age#%20.db")
	s := open(t, path)
	save(t, s, balance(t0, money.Unit))
	s.Close()

	if got := mode(t, path); got != 0o600 {
		t.Errorf("mode %o", got)
	}
	// Nothing was created under another name.
	err := filepath.WalkDir(root, func(name string, _ fs.DirEntry, err error) error {
		if name != root && name != dir && !strings.HasPrefix(name, path) {
			t.Errorf("unexpected file %q", name)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if v := latest(t, open(t, path), t0); len(v.Balances) != 1 {
		t.Errorf("balances after reopening: %v", v.Balances)
	}
}

func TestRelativePath(t *testing.T) {
	t.Chdir(t.TempDir())
	open(t, "usage.db")
	if got := mode(t, "usage.db"); got != 0o600 {
		t.Errorf("mode %o", got)
	}
}

func TestNewerDatabaseIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE later (x); PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	s, err := Open(t.Context(), path)
	if err == nil {
		s.Close()
		t.Fatal("opened")
	}
	if !strings.Contains(err.Error(), "version 99") {
		t.Errorf("error: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("the database was changed")
	}
}

func TestTwoStoresAtOnce(t *testing.T) {
	// Repeated, because the moment when two of them can collide is short.
	for range 20 {
		path := filepath.Join(t.TempDir(), "usage.db")
		var wg sync.WaitGroup
		for _, id := range []string{"first", "second"} {
			wg.Go(func() {
				s, err := Open(context.Background(), path)
				if err != nil {
					t.Error(err)
					return
				}
				defer s.Close()
				for i := range 10 {
					read := balance(t0.Add(time.Duration(i)*time.Minute), money.Micros(100-i))
					if err := s.Save(context.Background(), id, read); err != nil {
						t.Error(err)
						return
					}
					if _, err := s.Latest(context.Background(), id, t0); err != nil {
						t.Error(err)
						return
					}
				}
			})
		}
		wg.Wait()

		s := open(t, path)
		for _, id := range []string{"first", "second"} {
			got, err := s.EstimatedSpend(t.Context(), id, t0, t0.Add(time.Hour))
			if err != nil || len(got) != 1 || got[0].Spent != 9 {
				t.Fatalf("%s: %v, %v", id, got, err)
			}
		}
		s.Close()
		if t.Failed() {
			return
		}
	}
}

var t0 = time.Date(2030, 1, 10, 12, 0, 0, 0, time.UTC)

func balance(at time.Time, total money.Micros) provider.Read {
	return provider.Read{
		Source:   provider.SourceBalance,
		At:       at,
		Balances: []provider.Balance{{Currency: "USD", Total: total}},
	}
}

func save(t *testing.T, s *Store, reads ...provider.Read) {
	t.Helper()
	for _, read := range reads {
		if err := s.Save(t.Context(), "test", read); err != nil {
			t.Fatal(err)
		}
	}
}

func latest(t *testing.T, s *Store, now time.Time) View {
	t.Helper()
	v, err := s.Latest(t.Context(), "test", now)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
