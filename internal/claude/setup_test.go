package claude

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A made-up path: nothing runs it.
const program = "/opt/madeup/burntop"

// secret stands for what else the settings can hold.
const secret = "sk-madeup-SECRET-0123456789"

// settings isolates the test and writes the settings file of Claude Code. It
// returns its path.
func settings(t *testing.T, content string) string {
	t.Helper()
	isolate(t)
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "settings.json")
	if content != "" {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func setup(t *testing.T, answer, burntop string) (string, error) {
	t.Helper()
	var out strings.Builder
	err := Setup(strings.NewReader(answer), &out, SetupOptions{Program: burntop})
	all := out.String()
	if err != nil {
		all += err.Error()
	}
	if strings.Contains(all, secret) {
		t.Errorf("the settings are shown: %q", all)
	}
	return out.String(), err
}

func content(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// entries lists the files of the directory of path.
func entries(t *testing.T, path string) []string {
	t.Helper()
	all, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range all {
		names = append(names, e.Name())
	}
	return names
}

const ingestLine = program + " ingest claude-statusline"

func TestSetupWithoutAFile(t *testing.T) {
	path := settings(t, "")
	out, err := setup(t, "y\n", program)
	if err != nil {
		t.Fatal(err, out)
	}
	want := "{\n  \"statusLine\": {\n    \"type\": \"command\",\n    \"command\": \"" + ingestLine + "\"\n  }\n}\n"
	if got := content(t, path); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	for _, part := range []string{path, "statusLine before: not set", ingestLine, "[y/N]", "To undo: rm " + path} {
		if !strings.Contains(out, part) {
			t.Errorf("no %q in %q", part, out)
		}
	}
	if strings.Contains(out, "turned off") {
		t.Errorf("without a configuration Claude Code is on: %q", out)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", info.Mode(), err)
	}
	if got := entries(t, path); !slices.Equal(got, []string{"settings.json"}) {
		t.Errorf("files %v", got)
	}
}

func TestSetupAddsAStatusLine(t *testing.T) {
	const block = "\"statusLine\": {\n    \"type\": \"command\",\n    \"command\": \"" + ingestLine + "\"\n  }"
	const oneLine = `"statusLine": {"type": "command", "command": "` + ingestLine + `"}`
	for name, c := range map[string]struct{ before, after string }{
		"empty object":  {"{}", "{\n  " + block + "\n}"},
		"empty, spaced": {" { \n } \n", " {\n  " + block + "\n} \n"},
		"one line":      {`{"a":1.50}`, `{"a":1.50, ` + oneLine + `}`},
		"unusual format": {
			"{\n\t\"env\" :{ \"KEY\":\"" + secret + "\"},\n\n\t\"n\": 12345678901234567890, \"u\": \"\\u0041&<>\"\n}\n",
			"{\n\t\"env\" :{ \"KEY\":\"" + secret + "\"},\n\n\t\"n\": 12345678901234567890, \"u\": \"\\u0041&<>\",\n\t" +
				"\"statusLine\": {\n\t\t\"type\": \"command\",\n\t\t\"command\": \"" + ingestLine + "\"\n\t}\n}\n",
		},
		"windows lines": {
			"{\r\n  \"a\": [1]\r\n}\r\n",
			"{\r\n  \"a\": [1],\r\n  " + strings.ReplaceAll(block, "\n", "\r\n") + "\r\n}\r\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := settings(t, c.before)
			if out, err := setup(t, "yes\n", program); err != nil {
				t.Fatal(err, out)
			}
			if got := content(t, path); got != c.after {
				t.Errorf("got  %q\nwant %q", got, c.after)
			}
		})
	}
}

func TestSetupWrapsTheCommand(t *testing.T) {
	const (
		head = "{\n \"model\":\"x\",   \"env\": {\"TOKEN\": \"" + secret + "\"},\n" +
			"   \"statusLine\": {\"padding\" : 2 , \"command\":"
		old  = `"~/.claude/line.sh --name 'a b' && echo \"<x>\""`
		tail = ",\n\"type\":\"command\"},\n\n \"last\": null }"
		want = `"` + ingestLine + ` --then '~/.claude/line.sh --name '\\''a b'\\'' && echo \"<x>\"'"`
	)
	path := settings(t, head+old+tail)
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	// A copy from before must not be overwritten.
	older := filepath.Join(filepath.Dir(database()), "claude-settings-1.json")
	if err := errors.Join(os.MkdirAll(filepath.Dir(older), 0o700), os.WriteFile(older, []byte("older"), 0o600)); err != nil {
		t.Fatal(err)
	}
	out, err := setup(t, "y\n", program)
	if err != nil {
		t.Fatal(err, out)
	}
	if got := content(t, path); got != head+want+tail {
		t.Errorf("got  %s\nwant %s", got, head+want+tail)
	}
	backup := filepath.Join(filepath.Dir(older), "claude-settings-2.json")
	if got := content(t, backup); got != head+old+tail {
		t.Errorf("copy %q", got)
	}
	if got := content(t, older); got != "older" {
		t.Errorf("the older copy is now %q", got)
	}
	for name, perm := range map[string]fs.FileMode{path: 0o640, backup: 0o600} {
		if info, err := os.Stat(name); err != nil || info.Mode().Perm() != perm {
			t.Errorf("%s: %v, %v", name, info.Mode(), err)
		}
	}
	for _, part := range []string{old, want, "To undo: cp " + backup + " " + path} {
		if !strings.Contains(out, part) {
			t.Errorf("no %q in %q", part, out)
		}
	}
	if got := entries(t, path); len(got) != 1 {
		t.Errorf("files %v", got)
	}

	// Once is enough.
	out, err = setup(t, "y\n", program)
	if err != nil || !strings.Contains(out, "Already set up") || content(t, path) != head+want+tail {
		t.Errorf("%v, %q", err, out)
	}
	// If burntop has moved, only its path changes, also back from a path that
	// needs quotes.
	for _, moved := range []string{"/it's $a/burntop", program} {
		if out, err := setup(t, "y\n", moved); err != nil {
			t.Fatal(err, out)
		}
		if got, want := content(t, path), head+strings.Replace(want, program, strings.ReplaceAll(shellWord(moved), `\`, `\\`), 1)+tail; got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
}

// A command that the user wrote around burntop is left alone.
func TestSetupKeepsAnotherUseOfBurntop(t *testing.T) {
	const before = `{"statusLine":{"type":"command","command":"tee log | /old/burntop ingest claude-statusline"}}`
	path := settings(t, before)
	out, err := setup(t, "y\n", program)
	if err != nil || !strings.Contains(out, "Already set up") || content(t, path) != before {
		t.Errorf("%v, %q", err, out)
	}
}

// The new command, run as Claude Code runs it, gives burntop the old one
// unchanged.
func TestSetupQuotesForTheShell(t *testing.T) {
	for _, old := range []string{
		"", "echo plain", `a 'single' "double" $HOME $(false) ` + "`false`" + ` \ ; | & # ~ *`,
		"first line\nsecond 'line'\n\n", "'", `'\''`, "-x", "è 🔥 \t",
	} {
		dir := t.TempDir()
		// Arguments are written one after the other, each ending with a NUL.
		burntop := filepath.Join(dir, "it's $a \"dir\"", "burntop")
		if err := os.Mkdir(filepath.Dir(burntop), 0o700); err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\000' \"$a\"; done\n"
		if err := os.WriteFile(burntop, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		// The test directory is inside the real temporary one.
		t.Setenv("TMPDIR", filepath.Join(dir, "tmp"))
		shared := sharedDirs
		t.Cleanup(func() { sharedDirs = shared })
		sharedDirs = nil
		encoded, err := json.Marshal(old)
		if err != nil {
			t.Fatal(err)
		}
		path := settingsIn(t, dir, `{"statusLine":{"type":"command","command":`+string(encoded)+`}}`)
		if out, err := setup(t, "y\n", burntop); err != nil {
			t.Fatal(err, out)
		}
		var doc struct{ StatusLine struct{ Command string } }
		if err := json.Unmarshal([]byte(content(t, path)), &doc); err != nil {
			t.Fatal(err)
		}
		got, err := exec.Command("sh", "-c", doc.StatusLine.Command).Output()
		want := "ingest\x00claude-statusline\x00--then\x00" + old + "\x00"
		if err != nil || string(got) != want {
			t.Errorf("%q: got %q, %v from %q", old, got, err, doc.StatusLine.Command)
		}
	}
}

// settingsIn is like settings, for a test that already has its directory.
func settingsIn(t *testing.T, dir, content string) string {
	t.Helper()
	config, err := os.MkdirTemp(dir, "claude")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_DATA_HOME", dir)
	path := filepath.Join(config, "settings.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSetupNeedsAYes(t *testing.T) {
	const before = `{"statusLine":{"type":"command","command":"echo"}}`
	for _, answer := range []string{"n\n", "no\n", "\n", "", "Y\n", "yess\n"} {
		path := settings(t, before)
		out, err := setup(t, answer, program)
		if err != nil || !strings.Contains(out, "Nothing changed") {
			t.Errorf("%q: %v, %q", answer, err, out)
		}
		if content(t, path) != before || len(entries(t, path)) != 1 {
			t.Errorf("%q: something changed", answer)
		}
	}
}

// answerAfter changes something before it answers, as another program could.
type answerAfter struct {
	change func()
	answer io.Reader
}

func (a *answerAfter) Read(p []byte) (int, error) {
	if a.change != nil {
		a.change()
		a.change = nil
	}
	return a.answer.Read(p)
}

func TestSetupKeepsAFileChangedMeanwhile(t *testing.T) {
	for _, existed := range []bool{true, false} {
		before := ""
		if existed {
			before = "{}"
		}
		path := settings(t, before)
		const other = `{"changed": true}`
		in := &answerAfter{func() {
			if err := os.WriteFile(path, []byte(other), 0o600); err != nil {
				t.Fatal(err)
			}
		}, strings.NewReader("y\n")}
		err := Setup(in, io.Discard, SetupOptions{Program: program})
		if err == nil || !strings.Contains(err.Error(), "changed meanwhile") {
			t.Errorf("existed %v: %v", existed, err)
		}
		if content(t, path) != other || len(entries(t, path)) != 1 {
			t.Errorf("existed %v: the file was touched", existed)
		}
	}
}

func TestSetupWritesToTheTargetOfALink(t *testing.T) {
	for _, existed := range []bool{true, false} {
		path := settings(t, "")
		real := filepath.Join(t.TempDir(), "real.json")
		if existed {
			if err := os.WriteFile(real, []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		// Through a second link, with a relative target.
		middle := filepath.Join(filepath.Dir(path), "middle")
		relative, err := filepath.Rel(filepath.Dir(path), real)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(os.Symlink(relative, middle), os.Symlink("middle", path)); err != nil {
			t.Fatal(err)
		}
		out, err := setup(t, "y\n", program)
		if err != nil {
			t.Fatal(err, out)
		}
		if !strings.Contains(content(t, real), ingestLine) || !strings.Contains(out, real) {
			t.Errorf("existed %v: %q", existed, out)
		}
		for _, link := range []string{path, middle} {
			if info, err := os.Lstat(link); err != nil || info.Mode()&fs.ModeSymlink == 0 {
				t.Errorf("existed %v: %s is not a link any more", existed, link)
			}
		}
	}
}

// ".." after a link to a directory is the parent of where the link goes.
func TestSetupFollowsALinkThroughADirectory(t *testing.T) {
	path := settings(t, "")
	other := t.TempDir()
	if err := errors.Join(
		os.Mkdir(filepath.Join(other, "inner"), 0o700),
		os.WriteFile(filepath.Join(other, "real.json"), []byte("{}"), 0o600),
		os.Symlink(filepath.Join(other, "inner"), filepath.Join(filepath.Dir(path), "dir")),
		os.Symlink("dir/../real.json", path),
	); err != nil {
		t.Fatal(err)
	}
	if out, err := setup(t, "y\n", program); err != nil {
		t.Fatal(err, out)
	}
	if got := content(t, filepath.Join(other, "real.json")); !strings.Contains(got, ingestLine) {
		t.Errorf("got %q", got)
	}
	if got := entries(t, path); !slices.Equal(got, []string{"dir", "settings.json"}) {
		t.Errorf("files %v", got)
	}
}

func TestSetupRefuses(t *testing.T) {
	quoted := `"` + secret + `"`
	for name, c := range map[string]struct{ content, want string }{
		"invalid JSON":        {`{"a": ` + secret, "not a valid JSON object"},
		"a comment":           {"{ // " + secret + "\n}", "not a valid JSON object"},
		"trailing comma":      {`{"a": 1,}`, "not a valid JSON object"},
		"two documents":       {`{} {}`, "not a valid JSON object"},
		"not an object":       {`[` + quoted + `]`, "not a valid JSON object"},
		"null":                {`null`, "not a valid JSON object"},
		"only space":          {"\n", "not a valid JSON object"},
		"null status line":    {`{"statusLine": null}`, "not of type"},
		"status line string":  {`{"statusLine": ` + quoted + `}`, "not of type"},
		"other type":          {`{"statusLine": {"type": ` + quoted + `, "command": "x"}}`, "not of type"},
		"no type":             {`{"statusLine": {"command": "x"}}`, "not of type"},
		"no command":          {`{"statusLine": {"type": "command"}}`, "not of type"},
		"command is a number": {`{"statusLine": {"type": "command", "command": 1}}`, "not of type"},
		"command is null":     {`{"statusLine": {"type": "command", "command": null}}`, "not of type"},
		"NUL in command":      {`{"statusLine": {"type": "command", "command": "\u0000"}}`, "not of type"},
		"two status lines":    {`{"statusLine": {}, "statusLine": {}}`, `"statusLine" appears twice`},
		"two commands":        {`{"statusLine": {"type": "command", "command": "a", "command": "b"}}`, `"command" appears twice`},
	} {
		t.Run(name, func(t *testing.T) {
			path := settings(t, c.content)
			out, err := setup(t, "y\n", program)
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), path) {
				t.Errorf("got %v, %q", err, out)
			}
			if content(t, path) != c.content || len(entries(t, path)) != 1 {
				t.Error("something changed")
			}
		})
	}
}

func TestSetupNeedsClaudeCode(t *testing.T) {
	isolate(t)
	if _, err := setup(t, "y\n", program); err == nil || !strings.Contains(err.Error(), "Claude Code was not found") {
		t.Error(err)
	}
	if _, err := os.Stat(os.Getenv("CLAUDE_CONFIG_DIR")); !errors.Is(err, fs.ErrNotExist) {
		t.Error("the directory was made", err)
	}

	// Without the variable, the directory is in the home.
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	dir := filepath.Join(os.Getenv("HOME"), ".claude")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := setup(t, "y\n", program); err != nil {
		t.Fatal(err, out)
	}
	if !strings.Contains(content(t, filepath.Join(dir, "settings.json")), ingestLine) {
		t.Error("not set up")
	}
}

func TestSetupRefusesATemporaryProgram(t *testing.T) {
	path := settings(t, "")
	for _, burntop := range []string{
		filepath.Join(os.TempDir(), "burntop"),
		"/dev/shm/burntop",
		"/home/nobody/.cache/go-build/ab/cdef-d/burntop",
		"", // the test binary itself, which go test builds in a temporary directory
	} {
		if _, err := setup(t, "y\n", burntop); err == nil || !strings.Contains(err.Error(), "temporary program") {
			t.Errorf("%q: %v", burntop, err)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Error("a file was made", err)
	}
}

func TestSetupSaysIfClaudeIsOff(t *testing.T) {
	for content, want := range map[string]string{
		"[providers.deepseek]\n":                "[providers.claude]\nenabled = true",
		"[providers.claude]\nenabled = false\n": "[providers.claude]\nenabled = true",
		"madeup = 1\n":                          "line 1: unknown setting",
	} {
		settings(t, "{}")
		writeConfig(t, content)
		path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "burntop", "config.toml")
		// After applying, and when there is nothing to apply.
		for range 2 {
			out, err := setup(t, "y\n", program)
			if err != nil || !strings.Contains(out, want) || !strings.Contains(out, path) {
				t.Errorf("%q: %v, %q", content, err, out)
			}
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != content {
			t.Errorf("the configuration is now %q, %v", got, err)
		}
	}
}
