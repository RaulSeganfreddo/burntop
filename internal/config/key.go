package config

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	// Long enough to type the password of a locked keyring.
	commandTimeout = 30 * time.Second
	// How long to wait for the output after the command has ended or has been
	// killed, if something it started keeps the pipe open.
	commandWaitDelay = time.Second
	maxOutput        = 4 << 10
)

// Key says where an API key comes from. It never holds the key.
type Key struct {
	Label   string
	Env     string   // name of an environment variable
	Command []string // program and arguments that print the key
}

// Credential is a key that was asked for: the key, or why there is none.
type Credential struct {
	Label string
	Key   string
	Err   error // as returned by Key.Get
}

// Credentials gets the keys of the provider one at a time, so that a locked
// keyring asks for its password once. The keys are only kept in memory. With
// noTerminal the key commands cannot use the terminal, and when ctx is done all
// that they started is stopped.
func (p Provider) Credentials(ctx context.Context, getenv func(string) string, noTerminal bool) []Credential {
	var credentials []Credential
	for _, k := range p.Keys {
		key, err := k.Get(ctx, getenv, noTerminal)
		credentials = append(credentials, Credential{Label: k.Label, Key: key, Err: err})
	}
	return credentials
}

// ErrNotSet reports an environment variable that is not set.
var ErrNotSet = errors.New("not set")

// Get returns the key. Its errors are safe to show: they never contain the
// key, the command, its arguments or its output.
func (k Key) Get(ctx context.Context, getenv func(string) string, noTerminal bool) (string, error) {
	if len(k.Command) > 0 {
		return runKeyCommand(ctx, k.Command, noTerminal)
	}
	key := strings.TrimSpace(getenv(k.Env))
	switch {
	case key == "":
		return "", fmt.Errorf("%s is %w", k.Env, ErrNotSet)
	case !usable(key):
		return "", fmt.Errorf("%s contains characters that cannot be part of a key", k.Env)
	}
	return key, nil
}

func usable(key string) bool {
	for _, c := range []byte(key) {
		if c <= ' ' || c >= 0x7f {
			return false
		}
	}
	return true
}

var errTooMuch = errors.New("too much output")

// capture keeps the output of a command in memory, up to maxOutput bytes.
type capture struct {
	data     []byte
	overflow bool
}

func (c *capture) Write(p []byte) (int, error) {
	if len(c.data)+len(p) > maxOutput {
		c.overflow = true
		return 0, errTooMuch
	}
	c.data = append(c.data, p...)
	return len(p), nil
}

// runKeyCommand runs the command without a shell. Stdin and stderr are left
// unset, which connects them to the null device. Unless it must not, the command
// stays in our process group, so that it can still ask for a password on the
// terminal.
func runKeyCommand(ctx context.Context, command []string, noTerminal bool) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()

	var out capture
	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	cmd.Stdout = &out
	cmd.WaitDelay = commandWaitDelay
	if noTerminal {
		// A new session has no terminal, and is a process group that can be
		// stopped as a whole. GnuPG would find the terminal by its name.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "GPG_TTY=") })
	}
	err := cmd.Run()

	var exit *exec.ExitError
	switch {
	case out.overflow:
		return "", errors.New("the key command printed something that is not a key")
	case errors.Is(err, exec.ErrWaitDelay):
		// The command succeeded, but something it started kept the pipe
		// open: what it printed still counts.
	case err != nil && ctx.Err() != nil:
		return "", errors.New("the key command timed out")
	case errors.As(err, &exit) && exit.Exited():
		return "", fmt.Errorf("the key command failed: exit status %d", exit.ExitCode())
	case errors.As(err, &exit):
		return "", errors.New("the key command was stopped by a signal")
	case err != nil:
		return "", errors.New("the key command was not found or cannot be run")
	}

	key := strings.TrimSpace(string(out.data))
	switch {
	case key == "":
		return "", errors.New("the key command printed nothing")
	case !usable(key):
		return "", errors.New("the key command printed something that is not a key")
	}
	return key, nil
}
