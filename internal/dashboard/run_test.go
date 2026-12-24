package dashboard

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/RaulSeganfreddo/burntop/internal/status"
)

// terminal is a fake one, for the real loop of the program.
type terminal struct {
	mu   sync.Mutex
	out  bytes.Buffer
	keys *os.File
	done chan error
}

func (f *terminal) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.out.Write(p)
}

func (f *terminal) output() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.out.String()
}

// start runs the dashboard with these functions.
func start(t *testing.T, ctx context.Context, opts Options) *terminal {
	t.Helper()
	input, keys, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { input.Close(); keys.Close() })
	f := &terminal{keys: keys, done: make(chan error, 1)}
	if opts.Load == nil {
		opts.Load = func(context.Context) ([]status.Provider, error) { return madeUp(), nil }
	}
	opts.Input, opts.Output = input, f
	opts.program = []tea.ProgramOption{tea.WithWindowSize(80, 24)}
	go func() { f.done <- Run(ctx, opts) }()
	return f
}

// waitFor waits for the program to draw the text.
func (f *terminal) waitFor(t *testing.T, text string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !strings.Contains(ansi.Strip(f.output()), text); {
		if time.Now().After(end) {
			t.Fatalf("no %q in %q", text, f.output())
		}
		time.Sleep(time.Millisecond)
	}
}

func (f *terminal) press(t *testing.T, keys string) {
	t.Helper()
	if _, err := f.keys.WriteString(keys); err != nil {
		t.Fatal(err)
	}
}

// ended waits for Run to return, and checks that the screen was left.
func (f *terminal) ended(t *testing.T) error {
	t.Helper()
	select {
	case err := <-f.done:
		out := f.output()
		if enter, leave := strings.LastIndex(out, "\x1b[?1049h"), strings.LastIndex(out, "\x1b[?1049l"); enter < 0 || leave < enter {
			t.Errorf("the screen was not restored: %q", out)
		}
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("still running")
		return nil
	}
}

// waiting is a refresh that lasts until it is stopped.
func waiting(stopped *atomic.Bool, atStop func()) func(context.Context, bool) (string, error) {
	return func(ctx context.Context, _ bool) (string, error) {
		<-ctx.Done()
		if atStop != nil {
			atStop()
		}
		stopped.Store(true)
		return "", ctx.Err()
	}
}

func TestRunWithKeys(t *testing.T) {
	var automatic atomic.Int32
	f := start(t, t.Context(), Options{Refresh: func(_ context.Context, auto bool) (string, error) {
		if auto {
			automatic.Add(1)
		}
		return "", nil
	}})
	f.waitFor(t, "DeepSeek")
	f.press(t, "j\r")
	f.waitFor(t, "esc back")
	f.press(t, "q")
	if err := f.ended(t); err != nil || automatic.Load() != 1 {
		t.Errorf("%v, %d automatic refreshes", err, automatic.Load())
	}
}

func TestQuittingDuringARefreshStopsIt(t *testing.T) {
	for _, keys := range []string{"q", "\x03"} {
		var stopped atomic.Bool
		f := start(t, t.Context(), Options{Refresh: waiting(&stopped, nil)})
		f.waitFor(t, "refreshing")
		f.press(t, keys)
		if err := f.ended(t); err != nil || !stopped.Load() {
			t.Errorf("%q: %v, refresh stopped %v", keys, err, stopped.Load())
		}
	}
}

func TestSignalsEndTheProgram(t *testing.T) {
	for _, s := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT, syscall.SIGQUIT} {
		var stopped atomic.Bool
		send := func() {
			if err := syscall.Kill(os.Getpid(), s); err != nil {
				t.Error(err)
			}
		}
		// The refresh sends it again as it stops, as running Claude Code
		// does: it must not end us.
		f := start(t, t.Context(), Options{Refresh: waiting(&stopped, send)})
		f.waitFor(t, "refreshing")
		send()
		if err := f.ended(t); err != nil || !stopped.Load() {
			t.Errorf("%v: %v, refresh stopped %v", s, err, stopped.Load())
		}
	}
}

// The terminal can disappear without a signal.
func TestClosingTheInputEndsTheProgram(t *testing.T) {
	var stopped atomic.Bool
	f := start(t, t.Context(), Options{Refresh: waiting(&stopped, nil)})
	f.waitFor(t, "refreshing")
	f.keys.Close()
	if err := f.ended(t); err != nil || !stopped.Load() {
		t.Errorf("%v, refresh stopped %v", err, stopped.Load())
	}
}

func TestAPanicRestoresTheTerminal(t *testing.T) {
	now := make(chan struct{})
	f := start(t, t.Context(), Options{Refresh: func(context.Context, bool) (string, error) {
		<-now
		panic("made-up panic")
	}})
	f.waitFor(t, "DeepSeek")
	close(now)
	if err := f.ended(t); !errors.Is(err, tea.ErrProgramPanic) {
		t.Errorf("error %v", err)
	}
}
