package main

import (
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
