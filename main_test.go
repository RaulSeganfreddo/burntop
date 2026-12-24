package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/collect"
	"github.com/RaulSeganfreddo/burntop/internal/config"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

func TestRunWithoutAValidCommand(t *testing.T) {
	for _, args := range [][]string{
		{"madeup"}, {"doctor", "extra"},
		{"status --json"}, {"status", "json"}, {"status", "--json", "extra"}, {"collect", "--json"},
		{"setup"}, {"setup", "madeup"}, {"setup", "claude", "extra"},
		{"ingest"}, {"ingest", "madeup"}, {"ingest", "claude-statusline", "extra"},
		{"ingest", "claude-statusline", "--then"}, {"ingest", "claude-statusline", "--then", "true", "extra"},
	} {
		var stdout, stderr strings.Builder
		if code := run(args, strings.NewReader(""), &stdout, &stderr); code != 2 {
			t.Errorf("run(%q) = %d, want 2", args, code)
		}
		if stdout.Len() != 0 || !strings.Contains(stderr.String(), "Usage:") {
			t.Errorf("run(%q): stdout %q, stderr %q", args, stdout.String(), stderr.String())
		}
	}
}

func TestTheDashboardNeedsATerminal(t *testing.T) {
	dir := isolate(t)
	file, err := os.Create(filepath.Join(dir, "output"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var stdout, stderr strings.Builder
	for _, out := range []io.Writer{&stdout, file} {
		stderr.Reset()
		code := run(nil, strings.NewReader(""), out, &stderr)
		if want := "burntop: the dashboard needs a terminal: use burntop status\n"; code != 2 || stderr.String() != want {
			t.Errorf("code %d, stderr %q", code, stderr.String())
		}
	}
	// Nothing was created.
	if _, err := os.Stat(filepath.Join(dir, "data")); stdout.Len() != 0 || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stdout %q, data directory: %v", stdout.String(), err)
	}
}

// isolate points every directory that a command could reach to a temporary one.
func isolate(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "claude"))
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
	// With this, collect never runs the real Claude Code.
	t.Setenv("CLAUDECODE", "1")
	return dir
}

// runWithFile runs a command with this configuration file, in temporary
// configuration and data directories.
func runWithFile(t *testing.T, command, content string) (path, stdout, stderr string, code int) {
	t.Helper()
	dir := isolate(t)
	path = filepath.Join(dir, "burntop", "config.toml")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errs strings.Builder
	code = run([]string{command}, strings.NewReader(""), &out, &errs)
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
	dir := isolate(t)
	t.Setenv("XDG_DATA_HOME", dir)
	path := filepath.Join(dir, "burntop", "usage.db")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("this is not a database, only some text"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr strings.Builder
	if code := run([]string{"status"}, strings.NewReader(""), &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), path) {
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

func TestIngestThenStatus(t *testing.T) {
	isolate(t)
	// The reset is far in the future, so that the window is not over.
	const document = `{"session_id":"made-up","rate_limits":{"five_hour":{"used_percentage":23.5,"resets_at":4000000000}}}`

	var stdout, stderr strings.Builder
	code := run([]string{"ingest", "claude-statusline", "--then", "cat"}, strings.NewReader(document), &stdout, &stderr)
	if code != 0 || stdout.String() != document || stderr.Len() != 0 {
		t.Errorf("ingest: code %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	code = run([]string{"status"}, strings.NewReader(""), &stdout, &stderr)
	for _, want := range []string{"Claude Code", "5h", "24%", "just now"} {
		if code != 0 || !strings.Contains(stdout.String(), want) {
			t.Errorf("status: code %d, no %q in %q, stderr %q", code, want, stdout.String(), stderr.String())
		}
	}
	stdout.Reset()
	code = run([]string{"status", "--json"}, strings.NewReader(""), &stdout, &stderr)
	if text := stdout.String(); code != 0 || !json.Valid([]byte(text)) || !strings.Contains(text, `"used_percent": 23.5`) {
		t.Errorf("status --json: code %d, %q, stderr %q", code, text, stderr.String())
	}
}

func TestClaudeAloneHasNothingToCollect(t *testing.T) {
	_, stdout, stderr, code := runWithFile(t, "collect", "[providers.claude]\nplan = \"made-up\"\nusage_command = false\n")
	if code != 0 || stderr != "" || stdout != "Nothing to read: no provider with an API key is turned on, or no key is set.\n" {
		t.Errorf("code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	_, stdout, stderr, code = runWithFile(t, "doctor", "[providers.claude]\n")
	if code != 0 || stderr != "" || strings.Contains(strings.ToLower(stdout), "claude") {
		t.Errorf("doctor: code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	_, stdout, stderr, code = runWithFile(t, "status", "[providers.claude]\nplan = \"made-up\"\n")
	want := "Claude Code  made-up\n  no data yet: run burntop setup claude, then use Claude Code\n"
	if code != 0 || stderr != "" || stdout != want {
		t.Errorf("status: code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

func TestOnlyCollectRunsClaude(t *testing.T) {
	dir := isolate(t)
	t.Setenv("CLAUDECODE", "")
	// A fake claude, the only one that can be found. The shell is needed too.
	bin, ran := t.TempDir(), filepath.Join(dir, "ran")
	reset := time.Now().UTC().Add(time.Hour).Format("Jan 2, 3:04pm")
	script := "#!/bin/sh\necho >> '" + ran + "'\nprintf '%s' '" +
		`{"is_error":false,"total_cost_usd":0,"result":"Current session: 12% used · 40m of 5h · resets ` + reset + ` (UTC)"}` + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/bin/sh", filepath.Join(bin, "sh")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	config := filepath.Join(dir, "burntop", "config.toml")
	if err := os.Mkdir(filepath.Dir(config), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte("[providers.claude]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	command := func(input string, args ...string) string {
		var stdout, stderr strings.Builder
		if code := run(args, strings.NewReader(input), &stdout, &stderr); code != 0 || stderr.Len() != 0 {
			t.Errorf("%v: code %d, stderr %q", args, code, stderr.String())
		}
		return stdout.String()
	}
	command("", "status")
	command("", "doctor")
	command(`{"session_id":"made-up"}`, "ingest", "claude-statusline", "--then", ":")
	if _, err := os.Stat(ran); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("claude ran", err)
	}
	if got := command("", "collect"); got != "Claude Code: ok\n" {
		t.Errorf("collect: %q", got)
	}
	if got := command("", "collect"); got != "Claude Code: not asked: the limits were saved less than 5 minutes ago\n" {
		t.Errorf("collect again: %q", got)
	}
	if data, err := os.ReadFile(ran); err != nil || string(data) != "\n" {
		t.Errorf("claude ran %d times, %v", len(data), err)
	}
	if got := command("", "status"); !strings.Contains(got, "12%") || strings.Contains(got, "!") {
		t.Errorf("status: %q", got)
	}
}

func TestTheRefreshOfTheDashboardTellsWhyClaudeWasNotAsked(t *testing.T) {
	// isolate sets CLAUDECODE, so Claude Code is never run.
	dir := isolate(t)
	st, err := store.Open(t.Context(), filepath.Join(dir, "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := config.Config{Providers: []config.Provider{{ID: "claude", Name: "Claude Code", Enabled: true}}}
	got, err := refresh(t.Context(), cfg, st, collect.Options{})
	if err != nil || !strings.HasPrefix(got, "Claude Code: not asked: ") {
		t.Errorf("asked for: %q, %v", got, err)
	}
	if got, err := refresh(t.Context(), cfg, st, collect.Options{Auto: true}); err != nil || got != "" {
		t.Errorf("automatic: %q, %v", got, err)
	}
}
