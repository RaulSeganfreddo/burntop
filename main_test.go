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

// doctorWithFile runs doctor with this configuration file, in a temporary
// configuration directory.
func doctorWithFile(t *testing.T, content string) (path, stdout, stderr string, code int) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	path = filepath.Join(dir, "burntop", "config.toml")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errs strings.Builder
	code = run([]string{"doctor"}, &out, &errs)
	return path, out.String(), errs.String(), code
}

func TestDoctorWithABrokenConfiguration(t *testing.T) {
	path, stdout, stderr, code := doctorWithFile(t, "[providers.deepseek]\nmadeup = 1\n")
	want := "burntop: " + path + ": line 2: unknown setting\n"
	if code != 1 || stdout != "" || stderr != want {
		t.Errorf("code %d, stdout %q, stderr %q, want %q", code, stdout, stderr, want)
	}
}

func TestDoctorReadsTheConfiguration(t *testing.T) {
	// An empty file turns every provider off, so nothing is requested.
	_, stdout, stderr, code := doctorWithFile(t, "")
	if code != 0 || stderr != "" || strings.Count(stdout, "not turned on in the configuration") != 3 {
		t.Errorf("code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}
