package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunWithoutAValidCommand(t *testing.T) {
	for _, args := range [][]string{nil, {"madeup"}, {"doctor", "extra"}} {
		var stdout, stderr strings.Builder
		if code := run(args, &stdout, &stderr); code != 2 {
			t.Errorf("run(%q) = %d, want 2", args, code)
		}
		if stdout.Len() != 0 || !strings.Contains(stderr.String(), "Usage:") {
			t.Errorf("run(%q): stdout %q, stderr %q", args, stdout.String(), stderr.String())
		}
	}
}

// runWithFile runs a command with this configuration file, in temporary
// configuration and data directories.
func runWithFile(t *testing.T, command, content string) (path, stdout, stderr string, code int) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
	path = filepath.Join(dir, "burntop", "config.toml")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errs strings.Builder
	code = run([]string{command}, &out, &errs)
	return path, out.String(), errs.String(), code
}

func TestABrokenConfigurationStopsEveryCommand(t *testing.T) {
	for _, command := range []string{"collect", "status", "doctor"} {
		path, stdout, stderr, code := runWithFile(t, command, "[providers.deepseek]\nmadeup = 1\n")
		want := "burntop: " + path + ": line 2: unknown setting\n"
		if code != 1 || stdout != "" || stderr != want {
			t.Errorf("%s: code %d, stdout %q, stderr %q, want %q", command, code, stdout, stderr, want)
		}
	}
}

func TestStatusAndCollectUseTheDataDirectory(t *testing.T) {
	path, stdout, stderr, code := runWithFile(t, "status", "[providers.deepseek]\n")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "no data yet") {
		t.Errorf("status: code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	database := filepath.Join(filepath.Dir(path), "..", "data", "burntop", "usage.db")
	if _, err := os.Stat(database); err != nil {
		t.Error(err)
	}
	// An empty file turns every provider off, so nothing is requested.
	_, stdout, stderr, code = runWithFile(t, "collect", "")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "Nothing to read") {
		t.Errorf("collect: code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

func TestAnUnusableDatabaseIsAnError(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_DATA_HOME", dir)
	path := filepath.Join(dir, "burntop", "usage.db")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("this is not a database, only some text"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr strings.Builder
	if code := run([]string{"status"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), path) {
		t.Errorf("code %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
}

func TestDoctorReadsTheConfiguration(t *testing.T) {
	// An empty file turns every provider off, so nothing is requested.
	_, stdout, stderr, code := runWithFile(t, "doctor", "")
	if code != 0 || stderr != "" || strings.Count(stdout, "not turned on in the configuration") != 3 {
		t.Errorf("code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}
