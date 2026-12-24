package claude

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/config"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

const (
	// Claude Code shows the status line only when the command ends, so saving
	// must not hold it up for longer than this.
	saveTimeout = time.Second
	// How long the command has to end after it was asked to.
	stopTimeout = 500 * time.Millisecond
)

// Ingest reads the document that Claude Code sends to the status line, saves
// the limits and, if then is not empty, runs it as Claude Code would have, with
// the same input. It returns the exit code of then. Our own problems go to
// stderr and never change that code or the output of then.
func Ingest(stdin io.Reader, stdout, stderr io.Writer, then string) int {
	report := func(err error) {
		fmt.Fprintf(stderr, "burntop: %s\n", strings.ReplaceAll(err.Error(), "\n", " "))
	}
	data, readErr := io.ReadAll(stdin)

	ctx, cancel := context.WithTimeout(context.Background(), saveTimeout)
	defer cancel()
	saved := make(chan error, 1)
	go func() {
		saved <- guard(func() error {
			if readErr != nil {
				return fmt.Errorf("read the input: %w", readErr)
			}
			return save(ctx, data, time.Now())
		})
	}()

	code := 0
	if then != "" {
		var interrupted bool
		var err error
		code, interrupted, err = runThen(then, data, stdout, stderr)
		if interrupted {
			return code
		}
		if err != nil {
			report(err)
		}
	}

	var err error
	select {
	case err = <-saved:
	case <-ctx.Done():
		// Both can be ready: the command may have taken longer than saving.
		select {
		case err = <-saved:
		default:
			err = errors.New("saving took too long")
		}
	}
	if err != nil {
		report(fmt.Errorf("limits not saved: %w", err))
	}
	return code
}

// guard turns a panic into an error: it must not change what Claude Code gets.
// The value of the panic could hold a part of the input, so it is not shown.
func guard(f func() error) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("unexpected error")
		}
	}()
	return f()
}

// save saves the limits in data, unless Claude Code is turned off.
func save(ctx context.Context, data []byte, now time.Time) error {
	on, path, err := enabled()
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if !on {
		return nil
	}
	l, err := parse(data, now)
	// Without a session there is no telling how old the limits are.
	if err != nil || l.session == "" {
		return err
	}
	path, err = store.DefaultPath()
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, path)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	defer st.Close()
	return st.SaveSession(ctx, providerID, l.session, l.apiTime, now, l.reads)
}

// enabled tells whether the configuration turns Claude Code on. It returns the
// path of the configuration too.
func enabled() (bool, string, error) {
	path, err := config.DefaultPath()
	if err != nil {
		return false, "configuration", err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return false, path, err
	}
	return slices.ContainsFunc(cfg.Providers, func(p config.Provider) bool {
		return p.ID == providerID && p.Enabled
	}), path, nil
}

// runThen runs command with data as its input and returns its exit code. If we
// are asked to stop, it stops the command and reports it.
//
// The command stays in our process group: a signal to the whole group reaches
// it as if we were not there, also one that we cannot pass on.
func runThen(command string, data []byte, stdout, stderr io.Writer) (code int, interrupted bool, err error) {
	cmd := exec.Command("sh", "-c", command)
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	// Do not wait for ever if something it left running never reads the input.
	cmd.WaitDelay = time.Second

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer signal.Stop(signals)
	if err := cmd.Start(); err != nil {
		// As a shell does for a command it cannot run.
		return 127, false, fmt.Errorf("run the status line command: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case sig := <-signals:
		// It may have ended already, so errors do not matter.
		_ = cmd.Process.Signal(sig)
		select {
		case <-done:
		case <-time.After(stopTimeout):
			_ = cmd.Process.Kill()
		}
		return 128 + int(sig.(syscall.Signal)), true, nil
	case err = <-done:
	}
	if cmd.ProcessState == nil {
		return 127, false, fmt.Errorf("run the status line command: %w", err)
	}
	if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal()), false, nil
	}
	return cmd.ProcessState.ExitCode(), false, nil
}
