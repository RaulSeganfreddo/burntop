package config

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// secret stands for a key, or anything else an error must not repeat.
const secret = "test-SECRET-key"

func noEnv(string) string { return "" }

func shell(script string) Key { return Key{Command: []string{"/bin/sh", "-c", script}} }

func TestGetFromTheEnvironment(t *testing.T) {
	env := map[string]string{
		"GOOD":  " " + secret + "\n",
		"BLANK": " \n",
		"LINES": secret + "\nsecond",
		"SPACE": secret + " second",
	}
	getenv := func(name string) string { return env[name] }

	if got, err := (Key{Env: "GOOD"}).Get(t.Context(), getenv); err != nil || got != secret {
		t.Errorf("got %q, %v", got, err)
	}
	for _, name := range []string{"BLANK", "MISSING"} {
		_, err := Key{Env: name}.Get(t.Context(), getenv)
		if !errors.Is(err, ErrNotSet) || err.Error() != name+" is not set" {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, name := range []string{"LINES", "SPACE"} {
		got, err := Key{Env: name}.Get(t.Context(), getenv)
		want := name + " contains characters that cannot be part of a key"
		if got != "" || err == nil || err.Error() != want || errors.Is(err, ErrNotSet) {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
	}
}

func TestGetFromACommand(t *testing.T) {
	// A name without a slash is looked up in PATH. No shell is involved, so
	// the argument is passed as it is.
	got, err := Key{Command: []string{"echo", "$HOME;madeup"}}.Get(t.Context(), noEnv)
	if err != nil || got != "$HOME;madeup" {
		t.Errorf("got %q, %v", got, err)
	}

	t.Setenv("BURNTOP_TEST_INHERITED", secret)
	for _, script := range []string{
		`printf '%s\n' "$BURNTOP_TEST_INHERITED"`,
		// Standard input is empty, and standard error is not part of the key.
		`cat; echo noise >&2; echo ` + secret,
	} {
		if got, err := shell(script).Get(t.Context(), noEnv); err != nil || got != secret {
			t.Errorf("%s: got %q, %v", script, got, err)
		}
	}
}

func TestKeyCommandErrors(t *testing.T) {
	const notAKey = "the key command printed something that is not a key"
	tests := []struct {
		name string
		key  Key
		want string
	}{
		{"not in PATH", Key{Command: []string{secret}}, "the key command was not found or cannot be run"},
		{"no such file", Key{Command: []string{"/nonexistent/" + secret}}, "the key command was not found or cannot be run"},
		{"not executable", Key{Command: []string{"/dev/null", secret}}, "the key command was not found or cannot be run"},
		{"fails after printing", shell("echo " + secret + "; exit 3"), "the key command failed: exit status 3"},
		{"prints the key on stderr and fails", shell("echo " + secret + " >&2; exit 1"), "the key command failed: exit status 1"},
		{"killed", shell("echo " + secret + "; kill -9 $$"), "the key command was stopped by a signal"},
		{"prints nothing", shell("true"), "the key command printed nothing"},
		{"prints blank lines", shell("echo; echo"), "the key command printed nothing"},
		{"prints two lines", shell("echo " + secret + "; echo second"), notAKey},
		{"prints a sentence", shell("echo the key is " + secret), notAKey},
		{"prints too much", shell("head -c 5000 /dev/zero | tr '\\0' a"), notAKey},
		{"prints without end", shell("exec yes " + secret), notAKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.key.Get(t.Context(), noEnv)
			if got != "" || err == nil || err.Error() != tt.want {
				t.Errorf("got %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}

func TestKeyCommandTimeout(t *testing.T) {
	for name, script := range map[string]string{
		"slow command": "echo " + secret + "; exec sleep 5",
		// The shell is killed, but its child keeps standard output open.
		"grandchild holding stdout": "echo " + secret + "; sleep 5; true",
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			start := time.Now()
			got, err := shell(script).Get(ctx, noEnv)
			if got != "" || err == nil || err.Error() != "the key command timed out" {
				t.Errorf("got %q, %v", got, err)
			}
			if took := time.Since(start); took > 4*time.Second {
				t.Errorf("took %v", took)
			}
		})
	}
}

func TestKeyCommandThatLeavesStdoutOpen(t *testing.T) {
	start := time.Now()
	got, err := shell("echo "+secret+"; sleep 5 &").Get(t.Context(), noEnv)
	if err != nil || got != secret {
		t.Errorf("got %q, %v", got, err)
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("took %v", took)
	}
}

func TestKeyCommandOutputLimit(t *testing.T) {
	got, err := shell("head -c 4096 /dev/zero | tr '\\0' a").Get(t.Context(), noEnv)
	if err != nil || got != strings.Repeat("a", 4096) {
		t.Errorf("got %d bytes, %v", len(got), err)
	}
}

func TestCredentials(t *testing.T) {
	p := Provider{Keys: []Key{{Label: "chat", Env: "GOOD"}, {Label: "coding", Env: "MISSING"}}}
	got := p.Credentials(t.Context(), func(name string) string { return map[string]string{"GOOD": secret}[name] })
	if len(got) != 2 || got[0] != (Credential{Label: "chat", Key: secret}) {
		t.Fatalf("got %d credentials, the first one wrong or missing", len(got))
	}
	if got[1].Label != "coding" || got[1].Key != "" || !errors.Is(got[1].Err, ErrNotSet) {
		t.Errorf("second credential: %q, %v", got[1].Label, got[1].Err)
	}
}
